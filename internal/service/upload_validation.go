package service

import (
	"bufio"
	"errors"
	"io"

	"filecodebox/internal/config"
	"filecodebox/pkg/validator"
)

var ErrUploadSizeMismatch = errors.New("文件大小与声明不符")

// validatedUpload 限制实际读取字节数，并在写入驱动前验证文件头。
type validatedUpload struct {
	reader *bufio.Reader
	size   int64
	read   int64
	head   []byte
}

func prepareUpload(cfg config.DynamicConfig, name, contentType string, source io.Reader, size int64) (*validatedUpload, error) {
	if size < 0 {
		return nil, ErrUploadSizeMismatch
	}
	if size > cfg.UploadSize {
		return nil, ErrUploadSizePolicy
	}
	if !validator.IsDeclaredTypeAllowed(name, cfg.AllowedFileTypes) {
		return nil, validator.ErrDisallowedType
	}
	reader := bufio.NewReaderSize(source, 512)
	head, err := reader.Peek(64)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if int64(len(head)) > size {
		return nil, ErrUploadSizeMismatch
	}
	if err := validator.ValidateFileMagic(name, contentType, head, cfg.AllowedFileTypes); err != nil {
		return nil, err
	}
	return &validatedUpload{reader: reader, size: size, head: append([]byte(nil), head...)}, nil
}

func (r *validatedUpload) Read(buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, nil
	}
	remaining := r.size - r.read
	if remaining == 0 {
		_, err := r.reader.ReadByte()
		if err == io.EOF {
			return 0, io.EOF
		}
		if err != nil {
			return 0, err
		}
		return 0, ErrUploadSizeMismatch
	}
	if int64(len(buffer)) > remaining {
		buffer = buffer[:remaining]
	}
	n, err := r.reader.Read(buffer)
	r.read += int64(n)
	if err == io.EOF && r.read != r.size {
		return n, ErrUploadSizeMismatch
	}
	return n, err
}

func (r *validatedUpload) finish() error {
	if r.read != r.size {
		return ErrUploadSizeMismatch
	}
	var end [1]byte
	if _, err := r.Read(end[:]); err != io.EOF {
		if err != nil {
			return err
		}
		return ErrUploadSizeMismatch
	}
	return nil
}
