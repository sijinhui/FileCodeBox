package middleware

import (
	"net/http"
	"strings"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/api/urls"
)

// Browser clients authenticate using bearer tokens. MCP enforces same-origin.
func CORS(c *httpx.Context) {
	if c.GetHeader("Origin") == "" || urls.RelativePath(c) == "/mcp" || strings.HasPrefix(urls.RelativePath(c), "/admin/passkeys") {
		return
	}
	c.Header("Access-Control-Allow-Origin", "*")
	c.Header("Access-Control-Expose-Headers", "Content-Disposition, Content-Range, ETag")
	if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
		c.Header("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", c.GetHeader("Access-Control-Request-Headers"))
		c.Header("Access-Control-Max-Age", "600")
		c.AbortWithStatus(http.StatusNoContent)
	}
}
