package middleware

import (
	"io"
	"log"
	"net/http"
	"runtime/debug"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/pkg/response"
)

// AccessLogger records the matched route, never query strings or request
// headers. Download capabilities deliberately travel in browser URLs.
func AccessLogger(output io.Writer) httpx.HandlerFunc {
	logger := log.New(output, "", log.LstdFlags)
	return func(c *httpx.Context) {
		started := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "[unmatched]"
		}
		logger.Printf("[HTTP] status=%d method=%q route=%q elapsed=%s", c.Writer.Status(), c.Request.Method, route, time.Since(started))
	}
}

// Recovery keeps panic diagnostics without Gin's request-header dump, which
// would expose X-Claim-Token and X-Upload-Token. Panic values can contain user
// input too, so log their type and stack rather than their raw text.
func Recovery(output io.Writer) httpx.HandlerFunc {
	logger := log.New(output, "", log.LstdFlags)
	return func(c *httpx.Context) {
		defer func() {
			if failure := recover(); failure != nil {
				if failure == http.ErrAbortHandler {
					panic(failure)
				}
				logger.Printf("[PANIC] type=%T method=%q route=%q\n%s", failure, c.Request.Method, c.FullPath(), debug.Stack())
				if c.Writer.Written() {
					c.Abort()
					panic(http.ErrAbortHandler)
				}
				for _, name := range []string{"Content-Length", "Content-Range", "Content-Disposition", "ETag", "Last-Modified"} {
					c.Header(name, "")
				}
				c.Header("Cache-Control", "no-store")
				c.AbortWithStatusJSON(500, response.Error(500, "服务器暂时不可用，请稍后重试"))
			}
		}()
		c.Next()
	}
}
