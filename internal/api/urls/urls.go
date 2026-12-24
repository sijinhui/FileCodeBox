// Package urls keeps deployment paths scoped to each application instance.
package urls

import (
	"net/http"
	"strings"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/pkg/response"
)

const basePathKey = "filecodebox.deployment.base_path"

func BasePath(c *httpx.Context) string {
	if value := c.GetString(basePathKey); value != "" {
		return value
	}
	return "/"
}

func AppPath(c *httpx.Context, path string) string {
	return config.AppPath(BasePath(c), path)
}

func RelativePath(c *httpx.Context) string {
	return "/" + strings.TrimPrefix(c.Request.URL.Path, BasePath(c))
}

// Middleware rejects aliases outside the configured prefix before setup or
// SPA handlers run. All application URLs are built from configuration, never
// from untrusted forwarded headers or a caller-supplied Host.
func Middleware(basePath string) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		c.Set(basePathKey, basePath)
		path := c.Request.URL.Path
		escaped := strings.ToLower(c.Request.URL.EscapedPath())
		ambiguous := strings.Contains(escaped, "%2f") || strings.Contains(escaped, "%5c") || strings.Contains(path, "\\") || strings.Contains(path, "//")
		for _, part := range strings.Split(path, "/") {
			ambiguous = ambiguous || part == "." || part == ".."
		}
		if ambiguous {
			c.AbortWithStatusJSON(400, response.Error(400, "请求路径不明确"))
			return
		}
		if basePath != "/" && path == strings.TrimSuffix(basePath, "/") {
			target := basePath
			if c.Request.URL.RawQuery != "" {
				target += "?" + c.Request.URL.RawQuery
			}
			c.Redirect(http.StatusPermanentRedirect, target)
			c.Abort()
			return
		}
		if path != "/health" && !strings.HasPrefix(path, basePath) {
			c.AbortWithStatusJSON(404, response.Error(404, "资源不存在"))
			return
		}
		c.Next()
	}
}
