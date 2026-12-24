package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// MergeStream 以固定缓冲合并、验证分片。只有全部分片通过验证才向接收端发送 EOF。
func MergeStream(ctx context.Context, total, chunkSize int, records map[int]string, open func(int) (io.ReadCloser, error), save func(io.Reader) error) (string, error) {
	if total <= 0 || chunkSize <= 0 {
		return "", errors.New("invalid chunk layout")
	}
	reader, writer := io.Pipe()
	type result struct {
		hash string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		whole := sha256.New()
		buffer := make([]byte, 64*1024)
		merge := func() error {
			for index := 0; index < total; index++ {
				expected, ok := records[index]
				if !ok || expected == "" {
					return fmt.Errorf("missing hash for chunk %d", index)
				}
				chunk, err := open(index)
				if err != nil {
					return err
				}
				hash := sha256.New()
				count, readErr := io.CopyBuffer(io.MultiWriter(writer, hash, whole), contextReader{ctx, io.LimitReader(chunk, int64(chunkSize)+1)}, buffer)
				closeErr := chunk.Close()
				if err := errors.Join(readErr, closeErr); err != nil {
					return err
				}
				if count > int64(chunkSize) || count <= 0 || (index < total-1 && count != int64(chunkSize)) {
					return fmt.Errorf("chunk %d size mismatch", index)
				}
				if hex.EncodeToString(hash.Sum(nil)) != expected {
					return fmt.Errorf("chunk %d hash mismatch", index)
				}
			}
			return nil
		}
		err := merge()
		writer.CloseWithError(err)
		done <- result{hex.EncodeToString(whole.Sum(nil)), err}
	}()
	saveErr := save(reader)
	// 接收端提前退出时释放写端，避免生产 goroutine 永久等待。
	reader.CloseWithError(saveErr)
	merged := <-done
	if err := errors.Join(saveErr, merged.err); err != nil {
		return "", err
	}
	return merged.hash, nil
}
