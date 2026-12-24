package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const (
	s3MinMultipartCopySize = 5 * 1024 * 1024
	s3MaxMultipartParts    = 10000
)

type Driver struct {
	client     *minio.Client
	bucketName string
	proxy      bool
}

// NewDriver 创建 S3 兼容对象存储驱动
func NewDriver(cfg *config.DynamicConfig) (*Driver, error) {
	endpoint := cfg.S3EndpointURL
	if endpoint == "" {
		endpoint = cfg.S3Hostname
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid S3 endpoint")
	}
	if cfg.S3BucketName == "" {
		return nil, fmt.Errorf("S3 bucket is required")
	}
	credential := credentials.NewStaticV4(cfg.S3AccessKeyID, cfg.S3SecretAccessKey, cfg.AwsSessionToken)
	switch strings.ToLower(cfg.S3SignatureVersion) {
	case "", "s3v4", "v4":
	case "s3", "s3v2", "v2":
		credential = credentials.NewStaticV2(cfg.S3AccessKeyID, cfg.S3SecretAccessKey, cfg.AwsSessionToken)
	default:
		return nil, fmt.Errorf("unsupported S3 signature version")
	}
	lookup := minio.BucketLookupAuto
	switch strings.ToLower(cfg.S3AddressingStyle) {
	case "", "auto":
	case "path":
		lookup = minio.BucketLookupPath
	case "virtual":
		lookup = minio.BucketLookupDNS
	default:
		return nil, fmt.Errorf("unsupported S3 addressing style")
	}
	opts := &minio.Options{Creds: credential, Secure: parsed.Scheme == "https", Region: cfg.S3RegionName, BucketLookup: lookup}
	endpoint = parsed.Host

	client, err := minio.New(endpoint, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to init S3 client: %w", err)
	}

	return &Driver{
		client:     client,
		bucketName: cfg.S3BucketName,
		proxy:      cfg.S3Proxy == 1,
	}, nil
}

func (d *Driver) SaveFile(ctx context.Context, r io.Reader, savePath string, contentType string) error {
	if err := storage.ValidatePath(savePath); err != nil {
		return err
	}
	return d.saveStream(ctx, r, savePath, contentType, s3SpoolPartSize, s3MaxObjectSize)
}

func (d *Driver) DeleteFile(ctx context.Context, file storage.StoredFile) error {
	relPath := file.GetRelativePath()
	if err := storage.ValidatePath(relPath); err != nil {
		return err
	}
	return d.client.RemoveObject(ctx, d.bucketName, relPath, minio.RemoveObjectOptions{})
}

func (d *Driver) GetFileURL(ctx context.Context, file storage.StoredFile) (string, error) {
	relPath := file.GetRelativePath()
	if err := storage.ValidatePath(relPath); err != nil {
		return "", err
	}
	if d.proxy {
		return "", nil // 返回空表示强制走服务器中转下载 (/share/download)
	}

	u, err := d.client.PresignedGetObject(ctx, d.bucketName, relPath, 3600*time.Second, nil)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (d *Driver) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	relPath := file.GetRelativePath()
	if err := storage.ValidatePath(relPath); err != nil {
		return nil, err
	}
	// Client.GetObject 延迟到第一次 Read 才发请求；Core.GetObject 在返回前验证 GET 状态，
	// 防止 HEAD 成功但 GET 被拒绝时提前消耗分享次数并发送 200。
	obj, objInfo, _, err := (minio.Core{Client: d.client}).GetObject(ctx, d.bucketName, relPath, minio.GetObjectOptions{})
	if err != nil {
		if response := minio.ToErrorResponse(err); response.StatusCode == 404 {
			return nil, fmt.Errorf("S3 object: %w", fs.ErrNotExist)
		}
		return nil, err
	}

	filename := file.Prefix + file.Suffix
	if filename == "" {
		filename = file.UUIDFileName
	}

	encodedFilename := url.PathEscape(filename)
	headers := map[string]string{
		"Content-Disposition": fmt.Sprintf("attachment; filename*=UTF-8''%s", encodedFilename),
		"Content-Length":      fmt.Sprintf("%d", objInfo.Size),
		"ETag":                objInfo.ETag,
	}

	return &storage.StoredDownload{
		Filename:    filename,
		Headers:     headers,
		MediaType:   objInfo.ContentType,
		Stream:      obj,
		ContentSize: objInfo.Size,
		ModTime:     objInfo.LastModified,
	}, nil
}

func (d *Driver) SaveChunk(ctx context.Context, uploadID string, chunkIndex int, chunkData []byte, chunkHash string, savePath string) error {
	if err := storage.ValidateUploadID(uploadID); err != nil {
		return err
	}
	if err := storage.ValidatePath(savePath); err != nil {
		return err
	}
	if chunkIndex < 0 {
		return fmt.Errorf("invalid chunk index")
	}
	chunkKey := path.Join(path.Dir(savePath), "chunks", uploadID, fmt.Sprintf("%d.part", chunkIndex))

	return d.saveBytes(ctx, chunkKey, chunkData, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
		UserMetadata: map[string]string{
			"chunk-hash":  chunkHash,
			"chunk-index": fmt.Sprintf("%d", chunkIndex),
		},
	})
}

func (d *Driver) mergeChunksServerSideCopy(ctx context.Context, directory string, totalChunks, chunkSize int, savePath string, chunkRecords map[int]string) (wholeHash string, err error) {
	core := minio.Core{Client: d.client}
	whole := sha256.New()
	buffer := make([]byte, s3CopyBuffer)
	etags := make([]string, totalChunks)

	for index := 0; index < totalChunks; index++ {
		expected, ok := chunkRecords[index]
		if !ok || expected == "" {
			return "", fmt.Errorf("missing hash for chunk %d", index)
		}
		partKey := fmt.Sprintf("%s/%d.part", directory, index)
		obj, info, _, getErr := core.GetObject(ctx, d.bucketName, partKey, minio.GetObjectOptions{})
		if getErr != nil {
			return "", getErr
		}
		partHash := sha256.New()
		count, readErr := io.CopyBuffer(io.MultiWriter(partHash, whole), uploadReader{ctx: ctx, r: io.LimitReader(obj, int64(chunkSize)+1)}, buffer)
		closeErr := obj.Close()
		if joinErr := errors.Join(readErr, closeErr); joinErr != nil {
			return "", joinErr
		}
		if count > int64(chunkSize) || count <= 0 || (index < totalChunks-1 && count != int64(chunkSize)) {
			return "", fmt.Errorf("chunk %d size mismatch", index)
		}
		if hex.EncodeToString(partHash.Sum(nil)) != expected {
			return "", fmt.Errorf("chunk %d hash mismatch", index)
		}
		etags[index] = info.ETag
	}

	opts := minio.PutObjectOptions{ContentType: "application/octet-stream"}
	mpUploadID, err := core.NewMultipartUpload(ctx, d.bucketName, savePath, opts)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if mpUploadID != "" && !committed {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if abortErr := core.AbortMultipartUpload(cleanup, d.bucketName, savePath, mpUploadID); abortErr != nil {
				err = errors.Join(err, fmt.Errorf("abort S3 server-side merge: %w", abortErr))
			}
		}
	}()

	parts := make([]minio.CompletePart, 0, totalChunks)
	for index := 0; index < totalChunks; index++ {
		partKey := fmt.Sprintf("%s/%d.part", directory, index)
		var copyMeta map[string]string
		if etags[index] != "" {
			copyMeta = map[string]string{"x-amz-copy-source-if-match": etags[index]}
		}
		part, copyErr := core.CopyObjectPart(ctx, d.bucketName, partKey, d.bucketName, savePath, mpUploadID, index+1, 0, -1, copyMeta)
		if copyErr != nil {
			return "", copyErr
		}
		parts = append(parts, part)
	}
	if _, err := core.CompleteMultipartUpload(ctx, d.bucketName, savePath, mpUploadID, parts, opts); err != nil {
		return "", err
	}
	committed = true
	return hex.EncodeToString(whole.Sum(nil)), nil
}

func (d *Driver) MergeChunks(ctx context.Context, uploadID string, totalChunks int, chunkSize int, savePath string, chunkRecords map[int]string) (string, string, error) {
	if err := storage.ValidateUploadID(uploadID); err != nil {
		return "", "", err
	}
	if err := storage.ValidatePath(savePath); err != nil {
		return "", "", err
	}
	if totalChunks <= 0 || chunkSize <= 0 {
		return "", "", errors.New("invalid chunk layout")
	}
	directory := path.Join(path.Dir(savePath), "chunks", uploadID)
	// S3 UploadPartCopy 要求非末片 >= 5 MiB；满足条件时单遍读校验 + 服务端合并，零本地暂存落盘且免除出站重传与重复 MD5/SHA256。
	if totalChunks >= 2 && totalChunks <= s3MaxMultipartParts && chunkSize >= s3MinMultipartCopySize {
		hash, err := d.mergeChunksServerSideCopy(ctx, directory, totalChunks, chunkSize, savePath, chunkRecords)
		if err != nil {
			return "", "", err
		}
		return savePath, hash, nil
	}
	hash, err := storage.MergeStream(ctx, totalChunks, chunkSize, chunkRecords, func(index int) (io.ReadCloser, error) {
		return d.client.GetObject(ctx, d.bucketName, fmt.Sprintf("%s/%d.part", directory, index), minio.GetObjectOptions{})
	}, func(reader io.Reader) error { return d.SaveFile(ctx, reader, savePath, "application/octet-stream") })
	if err != nil {
		return "", "", err
	}
	return savePath, hash, nil
}

func (d *Driver) GeneratePresignedUploadURL(ctx context.Context, savePath string, expiresIn time.Duration) (string, error) {
	if err := storage.ValidatePath(savePath); err != nil {
		return "", err
	}
	u, err := d.client.PresignedPutObject(ctx, d.bucketName, savePath, expiresIn)
	if err != nil {
		return "", err
	}
	return u.String(), nil
}

func (d *Driver) FileExists(ctx context.Context, savePath string) (bool, error) {
	if err := storage.ValidatePath(savePath); err != nil {
		return false, err
	}
	_, err := d.client.StatObject(ctx, d.bucketName, savePath, minio.StatObjectOptions{})
	if err == nil {
		return true, nil
	}
	errResp := minio.ToErrorResponse(err)
	if errResp.Code == "NoSuchKey" || errResp.Code == "NotFound" {
		return false, nil
	}
	return false, err
}

func (d *Driver) CleanChunks(ctx context.Context, uploadID string, savePath string) error {
	if err := storage.ValidateUploadID(uploadID); err != nil {
		return err
	}
	if err := storage.ValidatePath(savePath); err != nil {
		return err
	}
	prefix := path.Join(path.Dir(savePath), "chunks", uploadID) + "/"
	for object := range d.client.ListObjects(ctx, d.bucketName, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if object.Err != nil {
			return object.Err
		}
		if err := d.client.RemoveObject(ctx, d.bucketName, object.Key, minio.RemoveObjectOptions{}); err != nil {
			return err
		}
	}
	return ctx.Err()
}
