// Package opendal adapts the Apache OpenDAL Go binding to FileCodeBox.
package opendal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"filecodebox/internal/storage"
	od "github.com/apache/opendal/bindings/go"
)

type Driver struct{ op *od.Operator }

func NewDriver(fields map[string]json.RawMessage) (*Driver, error) {
	scheme := "s3"
	if raw, ok := fields["opendal_scheme"]; ok {
		if json.Unmarshal(raw, &scheme) != nil || scheme == "" {
			return nil, errors.New("无效的 OpenDAL 服务类型")
		}
	}
	opts := od.OperatorOptions{}
	prefix := "opendal_" + scheme + "_"
	for key, raw := range fields {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		var value any
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		switch value.(type) {
		case string, json.Number, bool:
			opts[strings.TrimPrefix(key, prefix)] = fmt.Sprint(value)
		default:
			return nil, fmt.Errorf("无效的 OpenDAL 参数 %s", key)
		}
	}
	if scheme == "fs" && opts["root"] == "" {
		return nil, errors.New("OpenDAL fs 需要明确指定 root")
	}
	op, err := od.NewOperator(scheme, opts)
	if err != nil {
		return nil, fmt.Errorf("OpenDAL 初始化失败，请检查 %s 服务及配置", scheme)
	}
	return &Driver{op: op}, nil
}
func (d *Driver) Close() error { d.op.Close(); return nil }

func (d *Driver) SaveFile(ctx context.Context, r io.Reader, key, _ string) error {
	if err := storage.ValidatePath(key); err != nil {
		return err
	}
	w, err := d.op.Writer(ctx, key)
	if err != nil {
		return err
	}
	if _, err = io.Copy(w, r); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		return errors.Join(err, w.Abort(cleanup))
	}
	_, err = w.Close(ctx)
	return err
}
func (d *Driver) DeleteFile(ctx context.Context, f storage.StoredFile) error {
	key := f.GetRelativePath()
	if err := storage.ValidatePath(key); err != nil {
		return err
	}
	return d.op.Delete(ctx, key)
}
func (d *Driver) GetFileURL(context.Context, storage.StoredFile) (string, error) { return "", nil }
func (d *Driver) GeneratePresignedUploadURL(context.Context, string, time.Duration) (string, error) {
	return "", nil
}
func (d *Driver) FileExists(ctx context.Context, key string) (bool, error) {
	if err := storage.ValidatePath(key); err != nil {
		return false, err
	}
	return d.op.IsExist(ctx, key)
}
func (d *Driver) GetFileResponse(ctx context.Context, f storage.StoredFile) (*storage.StoredDownload, error) {
	key := f.GetRelativePath()
	if err := storage.ValidatePath(key); err != nil {
		return nil, err
	}
	meta, err := d.op.Stat(ctx, key)
	if err != nil {
		var e *od.Error
		if errors.As(err, &e) && e.Code() == od.CodeNotFound {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	r, err := d.op.Reader(ctx, key)
	if err != nil {
		return nil, err
	}
	media, _ := meta.ContentType()
	return &storage.StoredDownload{Filename: f.Prefix + f.Suffix, MediaType: media, Stream: r, ContentSize: int64(meta.ContentLength()), ModTime: meta.LastModified()}, nil
}

func parts(id, key string) (string, error) {
	if err := storage.ValidateUploadID(id); err != nil {
		return "", err
	}
	if err := storage.ValidatePath(key); err != nil {
		return "", err
	}
	return path.Join(path.Dir(key), "chunks", id) + "/", nil
}
func (d *Driver) SaveChunk(ctx context.Context, id string, index int, data []byte, _ string, key string) error {
	dir, err := parts(id, key)
	if err != nil {
		return err
	}
	if index < 0 {
		return errors.New("无效的分片索引")
	}
	_, err = d.op.Write(ctx, fmt.Sprintf("%s%d.part", dir, index), data)
	return err
}
func (d *Driver) MergeChunks(ctx context.Context, id string, total, size int, key string, records map[int]string) (string, string, error) {
	dir, err := parts(id, key)
	if err != nil {
		return "", "", err
	}
	sum, err := storage.MergeStream(ctx, total, size, records, func(index int) (io.ReadCloser, error) {
		return d.op.Reader(ctx, fmt.Sprintf("%s%d.part", dir, index))
	}, func(r io.Reader) error { return d.SaveFile(ctx, r, key, "") })
	if err != nil {
		return "", "", err
	}
	return key, sum, nil
}
func (d *Driver) CleanChunks(ctx context.Context, id, key string) error {
	dir, err := parts(id, key)
	if err != nil {
		return err
	}
	list, err := d.op.List(ctx, dir)
	if err != nil {
		return err
	}
	defer list.Close()
	for list.Next(ctx) {
		name := list.Entry().Path()
		if !strings.HasPrefix(name, dir) || !strings.HasSuffix(name, ".part") {
			continue
		}
		if err := storage.ValidatePath(name); err != nil {
			return err
		}
		if err := d.op.Delete(ctx, name); err != nil {
			return err
		}
	}
	if err := list.Error(); err != nil {
		return err
	}
	return d.op.Delete(ctx, dir)
}
