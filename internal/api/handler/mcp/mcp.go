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
		data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
		if err != nil {
			c.JSON(413, httpx.H{"detail": "MCP 请求体过大"})
			return
		}
		var req request
		fail := func(status, code int, message string) {
			c.JSON(status, httpx.H{"jsonrpc": "2.0", "id": req.ID, "error": httpx.H{"code": code, "message": message}})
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
			value, err := create(c, db, cfg, driver, params.Name, args)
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

func create(c *httpx.Context, db *gorm.DB, cfg config.DynamicConfig, driver storage.Driver, tool string, args arguments) (httpx.H, error) {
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
		if strings.ContainsAny(*args.Content, "\r\n") {
			return nil, errors.New("无效的 Base64")
		}
		content, decodeErr := base64.StdEncoding.Strict().DecodeString(*args.Content)
		if decodeErr != nil {
			return nil, errors.New("无效的 Base64")
		}
		file := path.Base(strings.ReplaceAll(args.Filename, "\\", "/"))
		code, name, err = service.CreateFileShare(ctx, db, cfg, driver, file, bytes.NewReader(content), int64(len(content)), args.ContentType, args.ExpireValue, args.ExpireStyle)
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
