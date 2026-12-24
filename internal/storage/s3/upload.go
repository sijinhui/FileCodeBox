package s3

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/minio/minio-go/v7"
)

const (
	// Preserve the SDK's 5 TiB unknown-length upload capacity without allocating
	// a 528 MiB Go slice. Only one part is spooled to TMPDIR at a time; small
	// files occupy their actual size. The HTTP request reads the seekable file.
	s3SpoolPartSize = int64(528 * 1024 * 1024)
	s3MaxObjectSize = int64(5 * 1024 * 1024 * 1024 * 1024)
	s3CopyBuffer    = 64 * 1024
)

type uploadReader struct {
	ctx context.Context
	r   io.Reader
}

func (d *Driver) saveBytes(ctx context.Context, name string, data []byte, opts minio.PutObjectOptions) error {
	md5sum, sha := md5.Sum(data), sha256.Sum256(data)
	_, err := (minio.Core{Client: d.client}).PutObject(ctx, d.bucketName, name, bytes.NewReader(data), int64(len(data)),
		base64.StdEncoding.EncodeToString(md5sum[:]), hex.EncodeToString(sha[:]), opts)
	return err
}

func (r uploadReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// saveStream bounds heap usage independently of object size. A seekable part
// also lets the SDK retry requests without retaining the payload in memory.
func (d *Driver) saveStream(ctx context.Context, source io.Reader, name, contentType string, partSize, maxSize int64) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if partSize <= 0 || maxSize < 0 {
		return errors.New("invalid S3 upload limits")
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	file, err := os.CreateTemp("", "filecodebox-s3-part-*")
	if err != nil {
		return fmt.Errorf("create S3 part spool: %w", err)
	}
	defer func() {
		err = errors.Join(err, file.Close(), os.Remove(file.Name()))
	}()
	core := minio.Core{Client: d.client}
	opts := minio.PutObjectOptions{ContentType: contentType}
	reader := bufio.NewReader(uploadReader{ctx: ctx, r: source})
	buffer := make([]byte, s3CopyBuffer)
	var total int64
	var uploadID string
	var parts []minio.CompletePart
	committed := false
	defer func() {
		if uploadID != "" && !committed {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			if abortErr := core.AbortMultipartUpload(cleanup, d.bucketName, name, uploadID); abortErr != nil {
				err = errors.Join(err, fmt.Errorf("abort S3 multipart upload: %w", abortErr))
			}
		}
	}()
	for number := 1; number <= 10000; number++ {
		if err := file.Truncate(0); err != nil {
			return err
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		md5sum, sha := md5.New(), sha256.New()
		count, err := io.CopyBuffer(io.MultiWriter(file, md5sum, sha), io.LimitReader(reader, min(partSize, maxSize-total)), buffer)
		if err != nil {
			return err
		}
		total += count
		_, nextErr := reader.Peek(1)
		last := nextErr == io.EOF
		if nextErr != nil && !last {
			return nextErr
		}
		if !last && (total >= maxSize || number == 10000) {
			return fmt.Errorf("S3 object exceeds the supported size or part count")
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		md5Base64, shaHex := base64.StdEncoding.EncodeToString(md5sum.Sum(nil)), hex.EncodeToString(sha.Sum(nil))
		// The SDK closes readers that implement io.Closer after each request.
		// A section reader preserves our file for subsequent parts and cleanup.
		body := io.NewSectionReader(file, 0, count)
		if number == 1 && last {
			// Known length, including zero: Core.PutObject streams the file and
			// does not enter the SDK's unknown-length multipart allocator.
			_, err = core.PutObject(ctx, d.bucketName, name, body, count, md5Base64, shaHex, opts)
			return err
		}
		if uploadID == "" {
			uploadID, err = core.NewMultipartUpload(ctx, d.bucketName, name, opts)
			if err != nil {
				return err
			}
		}
		part, err := core.PutObjectPart(ctx, d.bucketName, name, uploadID, number, body, count,
			minio.PutObjectPartOptions{Md5Base64: md5Base64, Sha256Hex: shaHex})
		if err != nil {
			return err
		}
		parts = append(parts, minio.CompletePart{PartNumber: number, ETag: part.ETag})
		if last {
			_, err = core.CompleteMultipartUpload(ctx, d.bucketName, name, uploadID, parts, opts)
			committed = err == nil
			return err
		}
	}
	return errors.New("S3 multipart upload exceeded 10000 parts")
}
