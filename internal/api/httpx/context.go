package httpx

import (
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"strings"
)

const abortIndex int8 = math.MaxInt8 >> 1

// H is a shorthand map for JSON object responses.
type H map[string]any

// Param represents a single URL path parameter extracted from a route pattern.
type Param struct {
	Key   string
	Value string
}

// Params is an ordered list of URL path parameters.
type Params []Param

func (ps Params) Get(name string) (string, bool) {
	for _, entry := range ps {
		if entry.Key == name {
			return entry.Value, true
		}
	}
	return "", false
}

func (ps Params) ByName(name string) string {
	val, _ := ps.Get(name)
	return val
}

// HandlerFunc defines a request handler or middleware function.
type HandlerFunc func(*Context)

// Context carries per-request state, middleware execution control, and helpers
// over standard net/http primitives.
type Context struct {
	Writer   ResponseWriter
	Request  *http.Request
	Params   Params
	handlers []HandlerFunc
	index    int8
	fullPath string
	keys     map[string]any
}

// CreateTestContext constructs a standalone Context for unit tests.
func CreateTestContext(w http.ResponseWriter) (*Context, *Engine) {
	engine := New()
	c := &Context{
		Writer: newResponseWriter(w),
		index:  -1,
	}
	return c, engine
}

func (c *Context) Next() {
	c.index++
	for int(c.index) < len(c.handlers) {
		c.handlers[c.index](c)
		c.index++
	}
}

func (c *Context) IsAborted() bool {
	return c.index >= abortIndex
}

func (c *Context) Abort() {
	c.index = abortIndex
}

func (c *Context) AbortWithStatus(code int) {
	c.Status(code)
	c.Writer.WriteHeaderNow()
	c.Abort()
}

func (c *Context) AbortWithStatusJSON(code int, obj any) {
	c.Abort()
	c.JSON(code, obj)
}

func (c *Context) FullPath() string {
	return c.fullPath
}

func (c *Context) Param(key string) string {
	return c.Params.ByName(key)
}

func (c *Context) Set(key string, value any) {
	if c.keys == nil {
		c.keys = make(map[string]any)
	}
	c.keys[key] = value
}

func (c *Context) Get(key string) (any, bool) {
	if c.keys == nil {
		return nil, false
	}
	v, ok := c.keys[key]
	return v, ok
}

func (c *Context) GetString(key string) string {
	if v, ok := c.Get(key); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func (c *Context) MustGet(key string) any {
	if v, ok := c.Get(key); ok {
		return v
	}
	panic("key \"" + key + "\" does not exist")
}

func (c *Context) Header(key, value string) {
	if value == "" {
		c.Writer.Header().Del(key)
		return
	}
	c.Writer.Header().Set(key, value)
}

func (c *Context) GetHeader(key string) string {
	if c.Request == nil {
		return ""
	}
	return c.Request.Header.Get(key)
}

func (c *Context) ContentType() string {
	raw := c.GetHeader("Content-Type")
	if raw == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		if idx := strings.IndexByte(raw, ';'); idx >= 0 {
			return strings.TrimSpace(strings.ToLower(raw[:idx]))
		}
		return strings.TrimSpace(strings.ToLower(raw))
	}
	return mediaType
}

func (c *Context) Query(key string) string {
	v, _ := c.GetQuery(key)
	return v
}

func (c *Context) DefaultQuery(key, defaultValue string) string {
	if v, ok := c.GetQuery(key); ok {
		return v
	}
	return defaultValue
}

func (c *Context) GetQuery(key string) (string, bool) {
	if c.Request == nil || c.Request.URL == nil {
		return "", false
	}
	values := c.Request.URL.Query()
	if vals, ok := values[key]; ok && len(vals) > 0 {
		return vals[0], true
	}
	return "", false
}

func (c *Context) PostForm(key string) string {
	v, _ := c.getPostForm(key)
	return v
}

func (c *Context) DefaultPostForm(key, defaultValue string) string {
	if v, ok := c.getPostForm(key); ok {
		return v
	}
	return defaultValue
}

func (c *Context) getPostForm(key string) (string, bool) {
	if c.Request == nil {
		return "", false
	}
	if c.Request.PostForm == nil && c.Request.MultipartForm == nil {
		if strings.HasPrefix(c.ContentType(), "multipart/") {
			_ = c.Request.ParseMultipartForm(32 << 20)
		} else {
			_ = c.Request.ParseForm()
		}
	}
	if c.Request.PostForm != nil {
		if vals, ok := c.Request.PostForm[key]; ok && len(vals) > 0 {
			return vals[0], true
		}
	}
	if c.Request.MultipartForm != nil {
		if vals, ok := c.Request.MultipartForm.Value[key]; ok && len(vals) > 0 {
			return vals[0], true
		}
	}
	return "", false
}

func (c *Context) FormFile(name string) (*multipart.FileHeader, error) {
	if c.Request == nil {
		return nil, http.ErrMissingFile
	}
	if c.Request.MultipartForm == nil {
		if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
			return nil, err
		}
	}
	f, fh, err := c.Request.FormFile(name)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	return fh, nil
}

func (c *Context) ClientIP() string {
	if c.Request == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(c.Request.RemoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(c.Request.RemoteAddr)
}

func (c *Context) Status(code int) {
	c.Writer.WriteHeader(code)
}

func (c *Context) Data(code int, contentType string, data []byte) {
	if contentType != "" {
		c.Writer.Header().Set("Content-Type", contentType)
	}
	c.Writer.WriteHeader(code)
	_, _ = c.Writer.Write(data)
}

func (c *Context) String(code int, format string, values ...any) {
	c.Writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	c.Writer.WriteHeader(code)
	if len(values) > 0 {
		_, _ = fmt.Fprintf(c.Writer, format, values...)
		return
	}
	_, _ = c.Writer.WriteString(format)
}

func (c *Context) JSON(code int, obj any) {
	payload, err := json.Marshal(obj)
	if err != nil {
		c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		c.Writer.WriteHeader(http.StatusInternalServerError)
		_, _ = c.Writer.WriteString(`{"code":500,"message":"internal serialization error"}`)
		return
	}
	c.Writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	c.Writer.WriteHeader(code)
	_, _ = c.Writer.Write(payload)
}

func (c *Context) Redirect(code int, location string) {
	http.Redirect(c.Writer, c.Request, location, code)
}
