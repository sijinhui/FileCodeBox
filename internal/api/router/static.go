package router

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"filecodebox"
	"filecodebox/internal/api/handler/common"
	"filecodebox/internal/config"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

var hashedAsset = regexp.MustCompile(`-[A-Za-z0-9_-]{8,}\.[^.]+$`)
var themeFiles fs.FS = assets.Themes

func ifNoneMatchMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		candidate := strings.TrimSpace(part)
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == "*" || candidate == etag {
			return true
		}
	}
	return false
}

// RegisterStaticAndSPA 注册前端静态资源、安装向导路由与 SPA 单页应用回退
func RegisterStaticAndSPA(engine *httpx.Engine, db *gorm.DB, cfgMgr *config.ConfigManager, basePaths ...string) {
	basePath := "/"
	if len(basePaths) > 0 {
		basePath = basePaths[0]
	}
	routes := engine.Group(strings.TrimSuffix(basePath, "/"))
	indexes := make(map[string]string)
	var etags sync.Map
	for _, theme := range config.Themes() {
		if b, err := fs.ReadFile(themeFiles, theme.Key+"/index.html"); err == nil {
			indexes[theme.Key] = string(b)
		}
	}

	setupHandler := common.NewSetupHandler(db, cfgMgr)

	// 1. 系统初始化安装向导路由
	routes.GET("/setup", setupHandler.GetSetupPage)
	routes.GET("/setup/", setupHandler.GetSetupPage)
	routes.POST("/setup", setupHandler.PostSetupSubmit)
	routes.POST("/setup/", setupHandler.PostSetupSubmit)

	// 2. 首页渲染逻辑 (注入站点配置与 SEO 元数据)
	renderIndex := func(c *httpx.Context) {
		cfg := cfgMgr.Get()
		theme := cfg.ThemesSelect
		if cfg.Passkeys != nil && theme == "themes/2023" && c.Query("admin_ui") == "1" {
			theme = config.DefaultTheme
		}
		indexHTML := indexes[theme]
		if len(indexHTML) == 0 {
			c.String(http.StatusServiceUnavailable, "当前主题未构建。请先执行 make frontend，再重新编译后端。")
			return
		}

		background, _ := config.NormalizeBackgroundURL(cfg.Background)
		rendered := strings.NewReplacer(
			"{{title}}", html.EscapeString(cfg.Name),
			"{{description}}", html.EscapeString(cfg.Description),
			"{{keywords}}", html.EscapeString(cfg.Keywords),
			"{{background}}", html.EscapeString(background),
			"{{opacity}}", strconv.FormatFloat(cfg.Opacity, 'f', -1, 64),
			`"/assets/`, `"`+basePath+"assets/",
		).Replace(indexHTML)
		// Relative Vite assets need their base before the browser encounters
		// any resource. JSON encoding escapes HTML metacharacters in values.
		settings := map[string]string{"base_path": basePath, "site_url": cfg.SiteURL}
		if cfg.Passkeys != nil {
			settings["passkey_origin"] = cfg.Passkeys.Origin
			c.Header("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
			c.Header("Referrer-Policy", "no-referrer")
		}
		runtime, _ := json.Marshal(settings)
		head := `<head><base href="` + html.EscapeString(basePath) + `"><script>window.__FILECODEBOX__=` + string(runtime) + `;</script>`
		if cfg.Passkeys != nil {
			head += `<script>try{localStorage.removeItem("adminPassword")}catch{}</script>`
			// The legacy theme has no WebAuthn UI. Serve its guest routes
			// unchanged and switch only the administrator routes to 2024.
			if cfg.ThemesSelect == "themes/2023" {
				head += `<script>(()=>{function sync(){
     const admin=/^#\/(admin|login)([/?]|$)/.test(location.hash)
     const url=new URL(location.href)
     if(admin===` + strconv.FormatBool(theme == config.DefaultTheme) + `)return
     if(admin)url.searchParams.set("admin_ui","1");else url.searchParams.delete("admin_ui")
     if(url.href===location.href)location.reload();else location.replace(url.href)
    }addEventListener("hashchange",sync)
    for(const name of ["pushState","replaceState"]){
     const original=history[name]
     history[name]=function(...args){original.apply(this,args);sync()}
    }sync()})()</script>`
			}
		}
		rendered = strings.Replace(rendered, "<head>", head, 1)
		c.Header("Cache-Control", "no-cache")
		sendStatic(c, "text/html; charset=utf-8", []byte(rendered))
	}

	routes.GET("/", renderIndex)
	routes.HEAD("/", renderIndex)

	// 3. SPA 与静态文件回退处理器 (NoRoute)
	engine.NoRoute(func(c *httpx.Context) {
		if !strings.HasPrefix(c.Request.URL.Path, basePath) {
			c.JSON(http.StatusNotFound, response.Error(404, "资源不存在"))
			return
		}
		rawPath := strings.TrimPrefix(c.Request.URL.Path, basePath)
		if rawPath == "" || rawPath == "index.html" {
			renderIndex(c)
			return
		}

		// 尝试从嵌入文件系统中直接读取静态文件
		if fs.ValidPath(rawPath) && strings.HasPrefix(rawPath, "assets/") && (c.Request.Method == "GET" || c.Request.Method == "HEAD") {
			theme := cfgMgr.Get().ThemesSelect
			f, err := themeFiles.Open(theme + "/" + rawPath)
			// An already open tab may still request a lazy module from the
			// previous theme. Only content-addressed assets can be shared.
			if err != nil && hashedAsset.MatchString(rawPath) {
				for _, candidate := range config.Themes() {
					if candidate.Key == theme {
						continue
					}
					if f, err = themeFiles.Open(candidate.Key + "/" + rawPath); err == nil {
						theme = candidate.Key
						break
					}
				}
			}
			if err == nil {
				defer f.Close()
				stat, err := f.Stat()
				if err == nil && !stat.IsDir() {
					ctype := mime.TypeByExtension(filepath.Ext(rawPath))
					if ctype == "" {
						ctype = "application/octet-stream"
					}
					if hashedAsset.MatchString(rawPath) {
						c.Header("Cache-Control", "public, max-age=31536000, immutable")
					} else {
						c.Header("Cache-Control", "public, max-age=86400")
					}
					key := theme + "/" + rawPath
					etag, _ := etags.Load(key)
					if etag == nil {
						digest := sha256.New()
						if _, err := io.Copy(digest, f); err != nil {
							c.Status(500)
							return
						}
						f, err = themeFiles.Open(key)
						if err != nil {
							c.Status(404)
							return
						}
						defer f.Close()
						etag = fmt.Sprintf(`"%x"`, digest.Sum(nil))
						etags.Store(key, etag)
					}
					c.Header("ETag", etag.(string))
					if ifNoneMatchMatches(c.GetHeader("If-None-Match"), etag.(string)) {
						c.Status(http.StatusNotModified)
						return
					}
					c.Header("Content-Type", ctype)
					c.Header("Content-Length", strconv.FormatInt(stat.Size(), 10))
					if c.Request.Method == http.MethodHead {
						c.Status(http.StatusOK)
						return
					}
					c.Status(http.StatusOK)
					_, _ = io.Copy(c.Writer, f)
					return
				}
			}
		}

		// 若为 GET/HEAD 且请求接受 HTML，回退到前端 SPA index.html
		accept := c.GetHeader("Accept")
		first, _, _ := strings.Cut(rawPath, "/")
		reserved := false
		switch first {
		case "api", "share", "chunk", "presign", "admin", "setup", "health", "ping", "assets":
			reserved = true
		}
		if (c.Request.Method == "GET" || c.Request.Method == "HEAD") &&
			!reserved && filepath.Ext(rawPath) == "" && (strings.Contains(accept, "text/html") || strings.Contains(accept, "*/*")) {
			renderIndex(c)
			return
		}

		// API 请求返回 404 JSON
		c.JSON(http.StatusNotFound, response.Error(404, "资源不存在"))
	})
}

func sendStatic(c *httpx.Context, contentType string, content []byte) {
	c.Header("Content-Type", contentType)
	c.Header("Content-Length", strconv.Itoa(len(content)))
	if c.Request.Method == http.MethodHead {
		c.Status(http.StatusOK)
		return
	}
	c.Data(http.StatusOK, contentType, content)
}
