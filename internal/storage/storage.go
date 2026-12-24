package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

// StoredFile 对存储驱动暴露的标准文件描述（解耦 ORM）
type StoredFile struct {
	StorageID    string
	FilePath     string
	UUIDFileName string
	Code         string
	Prefix       string
	Suffix       string
	Text         string
}

// Resolve 固定一次操作使用的后端。服务先读取配置或会话快照，再解析相应 ID。
func Resolve(driver Driver, id string) (Driver, error) {
	if driver == nil {
		return nil, errors.New("存储驱动未初始化")
	}
	if resolver, ok := driver.(interface{ Resolve(string) (Driver, error) }); ok {
		return resolver.Resolve(id)
	}
	return driver, nil
}

// GetRelativePath 获取在存储后端的物理相对保存路径
func (s StoredFile) GetRelativePath() string {
	if s.FilePath == "" {
		return s.UUIDFileName
	}
	return s.FilePath + "/" + s.UUIDFileName
}

// StoredDownload 下载响应描述
type StoredDownload struct {
	Filename    string
	Headers     map[string]string
	MediaType   string
	LocalPath   string        // 本地物理路径，便于利用 http.ServeFile 优化 Range 断点续传
	Stream      io.ReadCloser // 远端流式管道 (如 S3/WebDAV)
	ContentSize int64
	ModTime     time.Time
}

func (s *StoredDownload) Close() error {
	if s != nil && s.Stream != nil {
		return s.Stream.Close()
	}
	return nil
}

// Driver 统一文件存储驱动接口，Local、S3、WebDAV、OneDrive 均须实现。
type Driver interface {
	// SaveFile 保存普通流式文件
	SaveFile(ctx context.Context, r io.Reader, savePath string, contentType string) error

	// DeleteFile 删除物理文件
	DeleteFile(ctx context.Context, file StoredFile) error

	// GetFileURL 获取直接访问或中转访问的下载 URL
	GetFileURL(ctx context.Context, file StoredFile) (string, error)

	// GetFileResponse 获取用于 HTTP 下载的响应描述
	GetFileResponse(ctx context.Context, file StoredFile) (*StoredDownload, error)

	// SaveChunk 保存单个切片数据
	SaveChunk(ctx context.Context, uploadID string, chunkIndex int, chunkData []byte, chunkHash string, savePath string) error

	// MergeChunks 合并已上传的所有切片，校验每片哈希并流式装配
	MergeChunks(ctx context.Context, uploadID string, totalChunks int, chunkSize int, savePath string, chunkRecords map[int]string) (filePath string, wholeHash string, err error)

	// GeneratePresignedUploadURL 生成预签名直接上传 URL (若驱动不支持直传返回空字符串)
	GeneratePresignedUploadURL(ctx context.Context, savePath string, expiresIn time.Duration) (string, error)

	// FileExists 检查存储中对象是否存在
	FileExists(ctx context.Context, savePath string) (bool, error)

	// CleanChunks 清理未完成的分片临时文件与目录
	CleanChunks(ctx context.Context, uploadID string, savePath string) error
}

// ChunkStager lets a driver keep a pending part outside the Go heap. The caller
// always calls Close, even after Commit, to release handles and discard retries.
type ChunkStager interface {
	StageChunk(ctx context.Context, id string, index int, source io.Reader, savePath string) (PendingChunk, error)
}

type PendingChunk interface {
	Commit() error
	Close()
}
