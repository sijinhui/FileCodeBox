// Package mcp implements FileCodeBox's stateless Streamable HTTP upload tools.
package mcp

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"filecodebox/internal/api/handler/common"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/api/middleware"
	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/memory"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/token"
	"filecodebox/pkg/validator"
	"gorm.io/gorm"
)

const protocol = "2025-03-26"

//go:embed tools.json
var tools json.RawMessage

type request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type arguments struct {
	Text        *string `json:"text"`
	Filename    string  `json:"filename"`
	Content     *string `json:"content_base64"`
	ContentType string  `json:"content_type"`
	ExpireValue int     `json:"expire_value"`
	ExpireStyle string  `json:"expire_style"`
}

func sameOrigin(r *http.Request) bool {
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	raw := r.Header.Get("Origin")
	if raw == "" {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && strings.EqualFold(r.Host, u.Host) && u.User == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

func Handler(db *gorm.DB, manager *config.ConfigManager, driver storage.Driver) httpx.HandlerFunc {
	// Large or unknown-length requests can each create one temporary file.
	largeRequests := make(chan struct{}, 2)
	return func(c *httpx.Context) {
		c.Header("Cache-Control", "no-store")
		if !sameOrigin(c.Request) {
			c.JSON(403, httpx.H{"detail": "跨站请求已拒绝"})
			return
		}
		if c.ContentType() != "application/json" {
			c.JSON(415, httpx.H{"detail": "MCP 请求必须使用 application/json"})
			return
		}
		cfg := manager.Get()
		limit := min(int64(64<<20), max(int64(1<<20), min(cfg.UploadSize, 64<<20)*4/3+(256<<10)))
		if c.Request.ContentLength > limit {
			c.JSON(413, httpx.H{"detail": "MCP 请求体过大"})
			return
		}
		body := http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		var data []byte
		var err error
		var file attachment
		defer file.close()
		if c.Request.ContentLength >= 0 && c.Request.ContentLength <= 256<<10 {
			data, err = io.ReadAll(io.LimitReader(body, (256<<10)+1))
			if len(data) > 256<<10 {
				err = errEnvelopeTooLarge
			}
		} else {
			if memory.Constrained() {
				select {
				case largeRequests <- struct{}{}:
					defer func() { <-largeRequests }()
				case <-c.Request.Context().Done():
					return
				}
			}
			data, err = readEnvelope(body, &file)
		}
		var req request
		fail := func(status, code int, message string) {
			c.JSON(status, httpx.H{"jsonrpc": "2.0", "id": req.ID, "error": httpx.H{"code": code, "message": message}})
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			switch {
			case errors.As(err, &tooBig), errors.Is(err, errEnvelopeTooLarge):
				c.JSON(413, httpx.H{"detail": "MCP 请求体过大"})
			case errors.Is(err, errBadJSON), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
				fail(400, -32700, "Parse error")
			default:
				fail(500, -32603, "无法读取 MCP 请求")
			}
			return
		}
		if !json.Valid(data) {
			fail(400, -32700, "Parse error")
			return
		}
		if json.Unmarshal(data, &req) != nil || req.Version != "2.0" || req.Method == "" {
			fail(400, -32600, "Invalid Request")
			return
		}
		if (len(req.ID) == 0 || string(req.ID) == "null") && strings.HasPrefix(req.Method, "notifications/") {
			c.Status(202)
			return
		}
		result := httpx.H{}
		switch req.Method {
		case "initialize":
			result = httpx.H{"protocolVersion": protocol, "capabilities": httpx.H{"tools": httpx.H{"listChanged": false}}, "serverInfo": httpx.H{"name": "filecodebox", "version": common.AppVersion}}
		case "ping":
		case "tools/list":
			result["tools"] = tools
		case "tools/call":
			var params struct {
				Name      string
				Arguments json.RawMessage
			}
			if json.Unmarshal(req.Params, &params) != nil || (params.Name != "share_text" && params.Name != "share_file") {
				fail(200, -32602, "Invalid params")
				return
			}
			cfg = manager.Get()
			if cfg.MCPRequireToken != 0 || cfg.OpenUpload != 1 {
				raw, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
				claims, err := token.VerifyAdminToken(strings.TrimSpace(raw), cfg.JWTSecret, cfg.AdminToken)
				if !ok || err != nil || !claims.IsAdmin {
					fail(401, -32001, "未授权或授权校验失败")
					return
				}
			}
			ip := middleware.GetClientIP(c)
			if !middleware.GetLimiter().CheckIP("upload", ip, cfg.UploadCount, cfg.UploadMinute) {
				fail(429, -32003, "上传频率过高")
				return
			}
			args := arguments{ExpireValue: 1, ExpireStyle: "day", ContentType: "application/octet-stream"}
			if len(params.Arguments) != 0 && (params.Arguments[0] != '{' || json.Unmarshal(params.Arguments, &args) != nil) {
				fail(200, -32602, "Invalid params")
				return
			}
			value, err := create(c, db, cfg, driver, params.Name, args, &file)
			if err != nil {
				result["isError"] = true
				result["content"] = []httpx.H{{"type": "text", "text": err.Error()}}
			} else {
				middleware.RecordIPAction("upload", ip)
				encoded, _ := json.Marshal(value)
				result["structuredContent"] = value
				result["content"] = []httpx.H{{"type": "text", "text": string(encoded)}}
			}
		default:
			fail(200, -32601, "Method not found")
			return
		}
		c.Header("MCP-Protocol-Version", protocol)
		c.JSON(200, httpx.H{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}

func create(c *httpx.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, tool string, args arguments, staged *attachment) (httpx.H, error) {
	if args.ExpireValue < 1 || !validator.ValidateExpireStyle(args.ExpireStyle, cfg.ExpireStyle) {
		return nil, service.ErrUploadExpiryPolicy
	}
	var code, name string
	var err error
	ctx := c.Request.Context()
	if tool == "share_text" {
		if args.Text == nil || strings.TrimSpace(*args.Text) == "" {
			return nil, errors.New("text 不能为空")
		}
		name = "Text"
		code, err = service.CreateTextShare(ctx, db, cfg, *args.Text, args.ExpireValue, args.ExpireStyle)
	} else {
		if strings.TrimSpace(args.Filename) == "" || args.Content == nil {
			return nil, errors.New("缺少 filename 或 content_base64")
		}
		var source io.Reader
		var size int64
		if staged.file != nil && *args.Content == staged.marker {
			if staged.invalid {
				return nil, errBadBase64
			}
			source, size = staged.file, staged.size
		} else {
			if strings.ContainsAny(*args.Content, "\r\n") {
				return nil, errBadBase64
			}
			content, decodeErr := base64.StdEncoding.Strict().DecodeString(*args.Content)
			if decodeErr != nil {
				return nil, errBadBase64
			}
			source, size = bytes.NewReader(content), int64(len(content))
		}
		file := path.Base(strings.ReplaceAll(args.Filename, "\\", "/"))
		code, name, err = service.CreateFileShare(ctx, db, cfg, driver, file, source, size, args.ContentType, args.ExpireValue, args.ExpireStyle)
	}
	if err != nil {
		for _, public := range []error{service.ErrTextTooLarge, service.ErrUploadSizePolicy, service.ErrStorageQuotaExceeded, service.ErrMaxSaveExceed, validator.ErrDisallowedType, validator.ErrExtensionMismatch, validator.ErrMimeMismatch} {
			if errors.Is(err, public) {
				return nil, public
			}
		}
		return nil, errors.New("分享失败，请检查文件大小、格式或存储配置")
	}
	origin := cfg.SiteURL
	if origin == "" {
		scheme := "http"
		if c.Request.TLS != nil || c.GetString("trusted_https") == "true" {
			scheme = "https"
		}
		origin = scheme + "://" + c.Request.Host
	}
	link := origin + urls.BasePath(c) + "#/?code=" + url.QueryEscape(code)
	label := strings.NewReplacer("[", `\[`, "]", `\]`).Replace(html.EscapeString(name))
	return httpx.H{"code": code, "name": name, "url": link, "markdown": "[" + label + "](" + link + ")"}, nil
}
