package storage

import (
	"fmt"
	"io/fs"
)

// HTTPError 区分远端协议错误与成功的文件响应，避免把错误页交给下载者。
type HTTPError struct {
	Backend, Operation string
	StatusCode         int
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("%s %s returned HTTP %d", e.Backend, e.Operation, e.StatusCode)
}

func (e *HTTPError) Retryable() bool { return e.StatusCode == 429 || e.StatusCode >= 500 }

func (e *HTTPError) Is(target error) bool { return e.StatusCode == 404 && target == fs.ErrNotExist }
