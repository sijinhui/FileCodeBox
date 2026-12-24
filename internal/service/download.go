package service

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filecodebox/internal/model"
	"filecodebox/internal/storage"
)

// OpenDownload 统一解析文本、NAS 引用与存储对象，并在消费次数前打开载荷。
func OpenDownload(ctx context.Context, driver storage.Driver, fc *model.FileCode, localRoot string) (*storage.StoredDownload, error) {
	filename := fc.Prefix + fc.Suffix
	if filename == "" {
		filename = filepath.Base(fc.UUIDFileName)
	}
	if fc.Text != nil {
		return &storage.StoredDownload{Filename: filename, MediaType: "text/plain; charset=utf-8",
			Stream: io.NopCloser(strings.NewReader(*fc.Text)), ContentSize: int64(len(*fc.Text))}, nil
	}
	if fc.FilePath == LocalRefMarker {
		file, err := OpenLocalFile(localRoot, fc.UUIDFileName)
		if err != nil {
			return nil, err
		}
		stat, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, err
		}
		return &storage.StoredDownload{Filename: filename, MediaType: "application/octet-stream",
			Stream: file, ContentSize: stat.Size(), ModTime: stat.ModTime()}, nil
	}
	if driver == nil {
		return nil, errors.New("存储驱动未初始化")
	}
	download, err := driver.GetFileResponse(ctx, storage.StoredFile{
		StorageID: fc.StorageID,
		FilePath:  fc.FilePath, UUIDFileName: fc.UUIDFileName, Code: fc.Code, Prefix: fc.Prefix, Suffix: fc.Suffix,
	})
	if err != nil {
		return nil, err
	}
	if download.LocalPath != "" && download.Stream == nil {
		file, err := os.Open(download.LocalPath)
		if err != nil {
			return nil, err
		}
		stat, err := file.Stat()
		if err != nil || !stat.Mode().IsRegular() {
			file.Close()
			return nil, ErrFileNotFound
		}
		download.Stream, download.ContentSize, download.ModTime = file, stat.Size(), stat.ModTime()
	}
	if download.Stream == nil {
		return nil, errors.New("缺少可用的下载载荷")
	}
	download.Filename = filename
	return download, nil
}
