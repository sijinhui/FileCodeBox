package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"filecodebox/internal/storage"
	"github.com/google/uuid"
)

type Driver struct {
	rootPath, tempPath string
	pythonChunks       bool
}

// NewLegacyDriver 保留 Python 数据根与同目录 chunks/<id>/<index>.part 的布局。
func NewLegacyDriver(rootPath, tempPath string) (*Driver, error) {
	driver, err := NewDriver(rootPath, tempPath)
	if err == nil {
		driver.pythonChunks = true
	}
	return driver, err
}

func NewDriver(rootPath, tempPath string) (*Driver, error) {
	if rootPath == "" {
		rootPath = "./data/uploads"
	}
	if tempPath == "" {
		tempPath = "./data/temp"
	}
	var err error
	rootPath, err = filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	tempPath, err = filepath.Abs(tempPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(rootPath, 0755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(tempPath, 0755); err != nil {
		return nil, err
	}
	return &Driver{rootPath: rootPath, tempPath: tempPath}, nil
}

func (d *Driver) getFullPath(name string) string { return filepath.Join(d.rootPath, name) }
func (d *Driver) getChunkDir(id string) string   { return filepath.Join(d.tempPath, id) }

// Stage in the target directory. A short body, policy change or conflicting
// retry must never replace a previously confirmed chunk.
type pendingWrite struct {
	root            *os.Root
	temporary, name string
}

func (w *pendingWrite) Close() {
	if w.temporary != "" {
		_ = w.root.Remove(w.temporary)
	}
	_ = w.root.Close()
}

func (w *pendingWrite) Commit() error {
	if err := w.root.Rename(w.temporary, w.name); err != nil {
		return err
	}
	w.temporary = ""
	return nil
}

func stageWrite(ctx context.Context, base, name string, source io.Reader) (*pendingWrite, error) {
	if err := storage.ValidatePath(name); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
		root.Close()
		return nil, err
	}
	temporary := filepath.Join(filepath.Dir(name), ".upload-"+uuid.NewString())
	target, err := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		root.Close()
		return nil, err
	}
	staged := &pendingWrite{root: root, temporary: temporary, name: name}
	_, copyErr := io.Copy(target, source)
	if err := errors.Join(copyErr, target.Close(), ctx.Err()); err != nil {
		staged.Close()
		return nil, err
	}
	return staged, nil
}

func writeAtomic(ctx context.Context, base, name string, source io.Reader) error {
	staged, err := stageWrite(ctx, base, name, source)
	if err != nil {
		return err
	}
	defer staged.Close()
	return staged.Commit()
}

func (d *Driver) SaveFile(ctx context.Context, r io.Reader, name, contentType string) error {
	return writeAtomic(ctx, d.rootPath, name, r)
}

func (d *Driver) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := file.GetRelativePath()
	if err := storage.ValidatePath(name); err != nil {
		return err
	}
	root, err := os.OpenRoot(d.rootPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Remove(name); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (d *Driver) GetFileURL(context.Context, storage.StoredFile) (string, error) { return "", nil }

func (d *Driver) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := file.GetRelativePath()
	if err := storage.ValidatePath(name); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(d.rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	opened, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := opened.Stat()
	if err != nil || !info.Mode().IsRegular() {
		opened.Close()
		return nil, fmt.Errorf("not a regular stored file")
	}
	filename := file.Prefix + file.Suffix
	if filename == "" {
		filename = filepath.Base(file.UUIDFileName)
	}
	return &storage.StoredDownload{Filename: filename, MediaType: "application/octet-stream",
		Stream: opened, LocalPath: d.getFullPath(name), ContentSize: info.Size(), ModTime: info.ModTime()}, nil
}

func (d *Driver) SaveChunk(ctx context.Context, id string, index int, data []byte, hash, savePath string) error {
	part, err := d.StageChunk(ctx, id, index, bytes.NewReader(data), savePath)
	if err != nil {
		return err
	}
	defer part.Close()
	return part.Commit()
}

func (d *Driver) StageChunk(ctx context.Context, id string, index int, source io.Reader, savePath string) (storage.PendingChunk, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return nil, err
	}
	if index < 0 {
		return nil, fmt.Errorf("invalid chunk index")
	}
	base, directory, err := d.chunkLocation(id, savePath)
	if err != nil {
		return nil, err
	}
	part, err := stageWrite(ctx, base, filepath.Join(directory, d.chunkName(index)), source)
	if err != nil {
		return nil, err
	}
	return part, nil
}

func (d *Driver) chunkLocation(id, savePath string) (string, string, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return "", "", err
	}
	if d.pythonChunks {
		if err := storage.ValidatePath(savePath); err != nil {
			return "", "", err
		}
		return d.rootPath, filepath.Join(filepath.Dir(savePath), "chunks", id), nil
	}
	return d.tempPath, id, nil
}

func (d *Driver) chunkName(index int) string {
	if d.pythonChunks {
		return fmt.Sprintf("%d.part", index)
	}
	return fmt.Sprintf("chunk_%d", index)
}

func (d *Driver) MergeChunks(ctx context.Context, id string, total, size int, savePath string, records map[int]string) (string, string, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return "", "", err
	}
	base, directory, err := d.chunkLocation(id, savePath)
	if err != nil {
		return "", "", err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", "", err
	}
	defer root.Close()
	hash, err := storage.MergeStream(ctx, total, size, records, func(index int) (io.ReadCloser, error) {
		return root.Open(filepath.Join(directory, d.chunkName(index)))
	}, func(reader io.Reader) error { return d.SaveFile(ctx, reader, savePath, "application/octet-stream") })
	if err != nil {
		return "", "", err
	}
	// 会话提交后由服务层清理分片，保证失败可重试。
	return d.getFullPath(savePath), hash, nil
}

func (d *Driver) GeneratePresignedUploadURL(context.Context, string, time.Duration) (string, error) {
	return "", nil
}

func (d *Driver) FileExists(ctx context.Context, name string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := storage.ValidatePath(name); err != nil {
		return false, err
	}
	root, err := os.OpenRoot(d.rootPath)
	if err != nil {
		return false, err
	}
	defer root.Close()
	info, err := root.Stat(name)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

func (d *Driver) CleanChunks(ctx context.Context, id, savePath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := storage.ValidateUploadID(id); err != nil {
		return err
	}
	base, directory, err := d.chunkLocation(id, savePath)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(directory)
}
