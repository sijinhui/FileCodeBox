package common

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"filecodebox/internal/api/urls"
	"filecodebox/internal/config"
	"filecodebox/internal/repository"
	"filecodebox/pkg/hash"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"

	"filecodebox/internal/api/httpx"
	"gorm.io/gorm"
)

var fileSizeUnits = map[string]int64{
	"KB": 1024,
	"MB": 1024 * 1024,
	"GB": 1024 * 1024 * 1024,
}

var saveTimeUnits = map[string]int{
	"second": 1,
	"minute": 60,
	"hour":   3600,
	"day":    86400,
}

var expireStyleOptions = []struct {
	Key   string
	Label string
}{
	{"day", "按天"},
	{"hour", "按小时"},
	{"minute", "按分钟"},
	{"forever", "永久"},
	{"count", "按取件次数"},
}

type SetupHandler struct {
	db     *gorm.DB
	cfgMgr *config.ConfigManager
	mu     sync.Mutex
}

func NewSetupHandler(db *gorm.DB, cfgMgr *config.ConfigManager) *SetupHandler {
	return &SetupHandler{
		db:     db,
		cfgMgr: cfgMgr,
	}
}

// SetupGuardMiddleware 全局初装检查中间件：未初始化时拦截请求
func SetupGuardMiddleware(cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		cfg := cfgMgr.Get()
		if cfg.IsInitialized() || c.Request.URL.Path == "/health" {
			c.Next()
			return
		}

		path := urls.RelativePath(c)
		if path == "/setup" || path == "/setup/" ||
			strings.HasPrefix(path, "/assets/") ||
			path == "/robots.txt" || path == "/favicon.ico" ||
			strings.HasSuffix(path, ".css") || strings.HasSuffix(path, ".js") ||
			strings.HasSuffix(path, ".ttf") || strings.HasSuffix(path, ".woff2") ||
			strings.HasSuffix(path, ".png") || strings.HasSuffix(path, ".svg") {
			c.Next()
			return
		}

		accept := c.GetHeader("Accept")
		if (c.Request.Method == "GET" || c.Request.Method == "HEAD") && (accept == "" || strings.Contains(accept, "text/html") || strings.Contains(accept, "*/*")) {
			c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(buildSetupPage("", nil, cfg, urls.BasePath(c))))
			c.Abort()
			return
		}

		c.AbortWithStatusJSON(http.StatusPreconditionRequired, httpx.H{
			"code":    428,
			"message": "系统未初始化，请先完成初始化",
			"msg":     "系统未初始化，请先完成初始化",
			"detail":  httpx.H{"setup": urls.AppPath(c, "/setup")},
		})
	}
}

// GetSetupPage 处理 GET /setup
func (h *SetupHandler) GetSetupPage(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	if cfg.IsInitialized() {
		c.Redirect(http.StatusSeeOther, urls.BasePath(c))
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(buildSetupPage("", nil, cfg, urls.BasePath(c))))
}

// PostSetupSubmit 处理 POST /setup
func (h *SetupHandler) PostSetupSubmit(c *httpx.Context) {
	cfg := h.cfgMgr.Get()
	if cfg.IsInitialized() {
		c.Redirect(http.StatusSeeOther, urls.BasePath(c))
		return
	}

	const maxSetupBodyBytes = 64 << 10
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxSetupBodyBytes)

	formData := make(map[string][]string)
	contentType := c.GetHeader("Content-Type")

	renderErr := func(msg string) {
		if strings.Contains(c.GetHeader("Accept"), "application/json") {
			c.JSON(http.StatusBadRequest, response.Error(400, msg))
		} else {
			c.Data(http.StatusBadRequest, "text/html; charset=utf-8", []byte(buildSetupPage(msg, formData, cfg, urls.BasePath(c))))
		}
	}

	if strings.Contains(contentType, "application/json") {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			renderErr("初始化请求体过大或读取失败")
			return
		}
		var jsonMap map[string]interface{}
		if err := json.Unmarshal(body, &jsonMap); err == nil {
			for k, v := range jsonMap {
				switch val := v.(type) {
				case []interface{}:
					var strSlice []string
					for _, item := range val {
						strSlice = append(strSlice, fmt.Sprint(item))
					}
					formData[k] = strSlice
				default:
					formData[k] = []string{fmt.Sprint(val)}
				}
			}
		}
	} else {
		if strings.Contains(contentType, "multipart/form-data") {
			if err := c.Request.ParseMultipartForm(maxSetupBodyBytes); err != nil {
				renderErr("初始化表单过大或格式错误")
				return
			}
		} else if err := c.Request.ParseForm(); err != nil {
			renderErr("初始化表单过大或格式错误")
			return
		}
		formData = c.Request.PostForm
	}

	getVal := func(k, def string) string {
		if vals, ok := formData[k]; ok && len(vals) > 0 {
			res := strings.TrimSpace(vals[len(vals)-1])
			if res != "" {
				return res
			}
		}
		return def
	}

	adminPassword := getVal("admin_password", "")
	confirmPassword := getVal("confirm_password", "")
	siteName := getVal("site_name", cfg.Name)

	if adminPassword == "FileCodeBox2023" {
		renderErr("请更换默认密码")
		return
	}
	if len(adminPassword) < 8 || len(adminPassword) > 256 {
		renderErr("管理员密码长度需在 8 到 256 位之间")
		return
	}
	if adminPassword != confirmPassword {
		renderErr("两次输入的管理员密码不一致")
		return
	}

	// 串行化初始化提交与 scrypt 计算，防止未初始化阶段并发耗尽 256 MiB 容器内存
	h.mu.Lock()
	defer h.mu.Unlock()
	currentCfg := h.cfgMgr.Get()
	if currentCfg.IsInitialized() {
		c.Redirect(http.StatusSeeOther, urls.BasePath(c))
		return
	}

	// 解析配置字段（防整数乘法溢出）
	uploadSizeUnit := strings.ToUpper(getVal("upload_size_unit", "MB"))
	multiplier, ok := fileSizeUnits[uploadSizeUnit]
	if !ok {
		multiplier = 1024 * 1024
	}
	uploadSizeVal, err := strconv.ParseInt(getVal("upload_size_value", "10"), 10, 64)
	if err != nil || uploadSizeVal < 1 {
		uploadSizeVal = 10
	}
	if uploadSizeVal > math.MaxInt64/multiplier {
		renderErr("单文件上传大小超出支持上限")
		return
	}
	uploadSize := uploadSizeVal * multiplier

	saveTimeUnit := getVal("save_time_unit", "day")
	secMultiplier, ok := saveTimeUnits[saveTimeUnit]
	if !ok {
		secMultiplier = 86400
	}
	saveTimeVal, err := strconv.Atoi(getVal("save_time_value", "0"))
	if err != nil || saveTimeVal < 0 {
		saveTimeVal = 0
	}
	const maxAllowedSaveSeconds = 36500 * 86400
	if saveTimeVal > maxAllowedSaveSeconds/secMultiplier {
		renderErr("最长保存时间超出支持上限")
		return
	}
	maxSaveSeconds := saveTimeVal * secMultiplier

	hashedPassword, err := hash.HashPassword(adminPassword)
	if err != nil {
		renderErr("密码加密失败: " + err.Error())
		return
	}

	selectedStyles := formData["expire_style"]
	if len(selectedStyles) == 0 {
		selectedStyles = []string{"day", "hour", "minute", "forever", "count"}
	}

	allowedTypesRaw := getVal("allowed_file_types", "*")
	var allowedTypes []string
	for _, t := range strings.Split(allowedTypesRaw, ",") {
		trimmed := strings.TrimSpace(t)
		if trimmed != "" {
			allowedTypes = append(allowedTypes, trimmed)
		}
	}
	if len(allowedTypes) == 0 {
		allowedTypes = []string{"*"}
	}

	openUpload := 0
	if getVal("open_upload", "1") == "1" {
		openUpload = 1
	}

	enableChunk := 0
	if getVal("enable_chunk", "0") == "1" {
		enableChunk = 1
	}

	codeGenType := getVal("code_generate_type", cfg.CodeGenerateType)
	if codeGenType != "number" && codeGenType != "secret" {
		codeGenType = "secret"
	}

	parseIntField := func(k string, def int) int {
		val, err := strconv.Atoi(getVal(k, strconv.Itoa(def)))
		if err != nil || val <= 0 {
			return def
		}
		return val
	}

	uploadMinute := parseIntField("upload_minute", cfg.UploadMinute)
	uploadCount := parseIntField("upload_count", cfg.UploadCount)
	errorMinute := parseIntField("error_minute", cfg.ErrorMinute)
	errorCount := parseIntField("error_count", cfg.ErrorCount)
	loginMinute := parseIntField("login_minute", cfg.LoginMinute)
	loginCount := parseIntField("login_count", cfg.LoginCount)

	// 更新系统配置
	patch := map[string]interface{}{
		"admin_token":        hashedPassword,
		"jwt_secret":         token.GenerateJWTSecret(),
		"name":               siteName,
		"upload_size":        uploadSize,
		"max_save_seconds":   maxSaveSeconds,
		"expire_style":       selectedStyles,
		"allowed_file_types": allowedTypes,
		"open_upload":        openUpload,
		"enable_chunk":       enableChunk,
		"code_generate_type": codeGenType,
		"upload_minute":      uploadMinute,
		"upload_count":       uploadCount,
		"error_minute":       errorMinute,
		"error_count":        errorCount,
		"login_minute":       loginMinute,
		"login_count":        loginCount,
	}

	_, err = h.cfgMgr.UpdatePersisted(patch, func(previous, candidate *config.DynamicConfig) error {
		if previous.IsInitialized() {
			return fmt.Errorf("系统已初始化")
		}
		return repository.SaveDynamicConfig(h.db, candidate)
	})
	if err != nil {
		renderErr("更新系统配置失败: " + err.Error())
		return
	}

	if strings.Contains(c.GetHeader("Accept"), "application/json") {
		c.JSON(http.StatusOK, response.Success(httpx.H{
			"ok":    true,
			"admin": urls.AppPath(c, "/#/admin"),
		}))
		return
	}

	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(buildSetupSuccessPage(urls.BasePath(c))))
}

func buildSetupPage(errMsg string, form map[string][]string, currentCfg config.DynamicConfig, basePaths ...string) string {
	getFormVal := func(key, def string) string {
		if form != nil {
			if vals, ok := form[key]; ok && len(vals) > 0 {
				return vals[len(vals)-1]
			}
		}
		return def
	}

	escapedError := html.EscapeString(errMsg)
	escapedSiteName := html.EscapeString(getFormVal("site_name", currentCfg.Name))
	escapedAllowedTypes := html.EscapeString(getFormVal("allowed_file_types", strings.Join(currentCfg.AllowedFileTypes, ",")))
	uploadSizeVal := html.EscapeString(getFormVal("upload_size_value", "10"))
	uploadSizeUnit := strings.ToUpper(getFormVal("upload_size_unit", "MB"))
	saveTimeVal := html.EscapeString(getFormVal("save_time_value", "0"))
	saveTimeUnit := getFormVal("save_time_unit", "day")
	uploadMinute := html.EscapeString(getFormVal("upload_minute", strconv.Itoa(currentCfg.UploadMinute)))
	uploadCount := html.EscapeString(getFormVal("upload_count", strconv.Itoa(currentCfg.UploadCount)))
	errorMinute := html.EscapeString(getFormVal("error_minute", strconv.Itoa(currentCfg.ErrorMinute)))
	errorCount := html.EscapeString(getFormVal("error_count", strconv.Itoa(currentCfg.ErrorCount)))
	loginMinute := html.EscapeString(getFormVal("login_minute", strconv.Itoa(currentCfg.LoginMinute)))
	loginCount := html.EscapeString(getFormVal("login_count", strconv.Itoa(currentCfg.LoginCount)))

	openUploadChecked := ""
	if getFormVal("open_upload", "1") == "1" {
		openUploadChecked = " checked"
	}
	chunkChecked := ""
	if getFormVal("enable_chunk", "0") == "1" {
		chunkChecked = " checked"
	}
	codeGenType := getFormVal("code_generate_type", currentCfg.CodeGenerateType)

	var selectedStyles []string
	if form != nil && len(form["expire_style"]) > 0 {
		selectedStyles = form["expire_style"]
	} else {
		selectedStyles = currentCfg.ExpireStyle
	}
	selectedStyleMap := make(map[string]bool)
	for _, s := range selectedStyles {
		selectedStyleMap[s] = true
	}

	var expireStyleInputs []string
	for _, opt := range expireStyleOptions {
		checked := ""
		if selectedStyleMap[opt.Key] {
			checked = " checked"
		}
		expireStyleInputs = append(expireStyleInputs, fmt.Sprintf(`<label class="check"><input type="checkbox" name="expire_style" value="%s"%s> %s</label>`, opt.Key, checked, opt.Label))
	}

	errorBlock := ""
	if escapedError != "" {
		errorBlock = fmt.Sprintf(`<div class="alert" role="alert">%s</div>`, escapedError)
	}

	tpl := `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>初始化 FileCodeBox</title>
  <style>
    :root {
      color-scheme: light;
      --bg: #f5f5f7;
      --panel: rgba(255, 255, 255, .86);
      --panel-strong: rgba(255, 255, 255, .96);
      --text: #18181b;
      --muted: #71717a;
      --line: rgba(228, 228, 231, .9);
      --line-strong: rgba(212, 212, 216, .95);
      --primary: #18181b;
      --primary-soft: #f4f4f5;
      --danger-bg: #fef2f2;
      --danger: #b91c1c;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 14px;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: var(--bg);
      color: var(--text);
    }
    main {
      width: min(100%, 1040px);
      padding: 14px;
      border: 1px solid rgba(255, 255, 255, .8);
      border-radius: 20px;
      background: rgba(255, 255, 255, .62);
      box-shadow: 0 22px 70px -34px rgba(24, 24, 27, .32);
      backdrop-filter: blur(22px);
    }
    .setup-header {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 16px;
      padding: 10px 10px 12px;
    }
    .brand-mark {
      flex: 0 0 auto;
      width: 40px;
      height: 40px;
      display: grid;
      place-items: center;
      border-radius: 14px;
      background: #18181b;
      color: #fff;
      font-weight: 800;
      letter-spacing: 0;
      box-shadow: 0 16px 34px -14px rgba(24, 24, 27, .42);
    }
    .title-wrap {
      min-width: 0;
      display: flex;
      align-items: center;
      gap: 12px;
    }
    h1 {
      margin: 0;
      font-size: 21px;
      line-height: 1.25;
      letter-spacing: 0;
      font-weight: 750;
    }
    p {
      margin: 2px 0 0;
      color: var(--muted);
      line-height: 1.35;
      font-size: 13px;
    }
    form {
      margin: 0;
      padding: 12px;
      border: 1px solid var(--line);
      border-radius: 16px;
      background: var(--panel);
    }
    .panel-grid {
      display: grid;
      grid-template-columns: 1.05fr 1fr 1fr;
      gap: 10px;
    }
    .panel {
      min-width: 0;
      padding: 10px;
      border: 1px solid var(--line);
      border-radius: 14px;
      background: rgba(255, 255, 255, .68);
    }
    .panel-wide {
      grid-column: 1 / -1;
      display: grid;
      grid-template-columns: minmax(0, 1.3fr) minmax(0, .9fr);
      gap: 12px;
      align-items: end;
    }
    .panel-title {
      margin: 0 0 2px;
      color: #18181b;
      font-size: 13px;
      font-weight: 760;
    }
    label {
      display: block;
      margin: 8px 0 5px;
      font-weight: 650;
      font-size: 12px;
      color: #3f3f46;
    }
    input, select {
      width: 100%;
      height: 34px;
      border: 1px solid var(--line);
      border-radius: 10px;
      padding: 0 10px;
      font: inherit;
      color: var(--text);
      outline: none;
      background: rgba(255, 255, 255, .84);
      transition: border-color .2s ease, box-shadow .2s ease, background-color .2s ease;
    }
    input:focus, select:focus {
      border-color: #a1a1aa;
      background: #fff;
      box-shadow: 0 10px 22px -12px rgba(24, 24, 27, .2), 0 0 0 3px rgba(24, 24, 27, .06);
    }
    .row {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 88px;
      gap: 8px;
    }
    .checks {
      display: flex;
      flex-wrap: wrap;
      gap: 8px;
      margin-top: 5px;
    }
    .check {
      display: flex;
      align-items: center;
      gap: 8px;
      min-height: 36px;
      margin: 0;
      padding: 0 9px;
      border: 1px solid var(--line);
      border-radius: 10px;
      font-weight: 550;
      font-size: 13px;
      color: var(--text);
      white-space: nowrap;
      background: rgba(255, 255, 255, .72);
      transition: border-color .2s ease, background-color .2s ease, box-shadow .2s ease;
    }
    .check:hover {
      border-color: var(--line-strong);
      background: #fff;
      box-shadow: 0 8px 20px -8px rgba(0, 0, 0, .1);
    }
    .check input {
      width: 16px;
      height: 16px;
      padding: 0;
      box-shadow: none;
    }
    .grid {
      display: grid;
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 6px 12px;
    }
    .alert {
      margin-bottom: 8px;
      padding: 9px 12px;
      border-radius: 12px;
      background: var(--danger-bg);
      color: var(--danger);
      font-size: 13px;
    }
    button {
      width: 100%;
      height: 38px;
      margin-top: 12px;
      border: 0;
      border-radius: 12px;
      background: var(--primary);
      color: white;
      font: inherit;
      font-weight: 700;
      cursor: pointer;
      box-shadow: 0 16px 34px -14px rgba(24, 24, 27, .42);
      transition: background-color .2s ease, box-shadow .2s ease;
    }
    button:hover {
      background: #27272a;
      box-shadow: 0 16px 34px -14px rgba(24, 24, 27, .56);
    }
    .badge {
      min-height: 26px;
      display: inline-flex;
      align-items: center;
      padding: 0 10px;
      border: 1px solid var(--line);
      border-radius: 999px;
      background: rgba(255, 255, 255, .76);
      color: #52525b;
      font-size: 12px;
      font-weight: 650;
      white-space: nowrap;
    }
  </style>
</head>
<body>
  <main>
    <div class="setup-header">
      <div class="title-wrap">
        <div class="brand-mark">FCB</div>
        <div>
          <h1>初始化 FileCodeBox</h1>
          <p>首次配置管理员密码、上传限制和取件策略，后续可在后台调整。</p>
        </div>
      </div>
      <span class="badge">首次配置向导</span>
    </div>
    <form method="post" action="/setup" autocomplete="off">
      {{ERROR_BLOCK}}
      <div class="panel-grid">
        <section class="panel">
          <div class="panel-title">基础设置</div>
          <label for="site_name">站点名称</label>
          <input id="site_name" name="site_name" maxlength="80" value="{{SITE_NAME}}" placeholder="文件快递柜 - FileCodeBox">

          <label for="admin_password">管理员密码</label>
          <input id="admin_password" name="admin_password" type="password" minlength="8" required autofocus>

          <label for="confirm_password">确认管理员密码</label>
          <input id="confirm_password" name="confirm_password" type="password" minlength="8" required>
        </section>

        <section class="panel">
          <div class="panel-title">上传设置</div>
          <label for="upload_size_value">单文件大小限制</label>
          <div class="row">
            <input id="upload_size_value" name="upload_size_value" type="number" min="1" value="{{UPLOAD_SIZE_VAL}}" required>
            <select name="upload_size_unit" aria-label="文件大小单位">
              <option value="KB"{{OPT_KB}}>KB</option>
              <option value="MB"{{OPT_MB}}>MB</option>
              <option value="GB"{{OPT_GB}}>GB</option>
            </select>
          </div>

          <label for="upload_count">上传频率 <span style="color:var(--muted)">次数 / 分钟</span></label>
          <div class="row">
            <input id="upload_count" name="upload_count" type="number" min="1" value="{{UPLOAD_COUNT}}" required>
            <input name="upload_minute" type="number" min="1" value="{{UPLOAD_MINUTE}}" aria-label="上传检测窗口分钟" required>
          </div>

          <div class="grid">
            <input type="hidden" name="open_upload" value="0">
            <label class="check"><input type="checkbox" name="open_upload" value="1"{{OPEN_UPLOAD_CHECKED}}> 允许游客上传</label>
            <input type="hidden" name="enable_chunk" value="0">
            <label class="check"><input type="checkbox" name="enable_chunk" value="1"{{CHUNK_CHECKED}}> 启用切片上传</label>
          </div>
        </section>

        <section class="panel">
          <div class="panel-title">取件与保存</div>
          <label for="error_count">取件错误频率 <span style="color:var(--muted)">次数 / 分钟</span></label>
          <div class="row">
            <input id="error_count" name="error_count" type="number" min="1" value="{{ERROR_COUNT}}" required>
            <input name="error_minute" type="number" min="1" value="{{ERROR_MINUTE}}" aria-label="取件错误检测窗口分钟" required>
          </div>

          <label for="login_count">管理员登录失败频率 <span style="color:var(--muted)">次数 / 分钟</span></label>
          <div class="row">
            <input id="login_count" name="login_count" type="number" min="1" value="{{LOGIN_COUNT}}" required>
            <input name="login_minute" type="number" min="1" value="{{LOGIN_MINUTE}}" aria-label="登录失败检测窗口分钟" required>
          </div>

          <label for="save_time_value">最长保存时间</label>
          <div class="row">
            <input id="save_time_value" name="save_time_value" type="number" min="0" value="{{SAVE_TIME_VAL}}" required>
            <select name="save_time_unit" aria-label="最长保存时间单位">
              <option value="second"{{OPT_SEC}}>秒</option>
              <option value="minute"{{OPT_MIN}}>分钟</option>
              <option value="hour"{{OPT_HOUR}}>小时</option>
              <option value="day"{{OPT_DAY}}>天</option>
            </select>
          </div>

          <label for="code_generate_type">提取码类型</label>
          <select id="code_generate_type" name="code_generate_type">
            <option value="number"{{OPT_CODE_NUM}}>数字</option>
            <option value="secret"{{OPT_CODE_SEC}}>随机字符</option>
          </select>
        </section>

        <section class="panel panel-wide">
          <div>
            <div class="panel-title">可用策略</div>
            <label>允许的过期方式</label>
            <div class="checks">
              {{EXPIRE_STYLE_INPUTS}}
            </div>
          </div>

          <div>
            <label for="allowed_file_types">允许文件类型 <span style="color:var(--muted)">逗号分隔，* 表示不限制</span></label>
            <input id="allowed_file_types" name="allowed_file_types" value="{{ALLOWED_TYPES}}" placeholder="* 或 .zip, image/*">
          </div>
        </section>
      </div>
      <button type="submit">完成初始化</button>
    </form>
  </main>
</body>
</html>`

	res := tpl
	res = strings.ReplaceAll(res, "{{ERROR_BLOCK}}", errorBlock)
	res = strings.ReplaceAll(res, "{{SITE_NAME}}", escapedSiteName)
	res = strings.ReplaceAll(res, "{{UPLOAD_SIZE_VAL}}", uploadSizeVal)
	res = strings.ReplaceAll(res, "{{OPT_KB}}", selectedOption("KB", uploadSizeUnit))
	res = strings.ReplaceAll(res, "{{OPT_MB}}", selectedOption("MB", uploadSizeUnit))
	res = strings.ReplaceAll(res, "{{OPT_GB}}", selectedOption("GB", uploadSizeUnit))
	res = strings.ReplaceAll(res, "{{UPLOAD_COUNT}}", uploadCount)
	res = strings.ReplaceAll(res, "{{UPLOAD_MINUTE}}", uploadMinute)
	res = strings.ReplaceAll(res, "{{OPEN_UPLOAD_CHECKED}}", openUploadChecked)
	res = strings.ReplaceAll(res, "{{CHUNK_CHECKED}}", chunkChecked)
	res = strings.ReplaceAll(res, "{{ERROR_COUNT}}", errorCount)
	res = strings.ReplaceAll(res, "{{ERROR_MINUTE}}", errorMinute)
	res = strings.ReplaceAll(res, "{{LOGIN_COUNT}}", loginCount)
	res = strings.ReplaceAll(res, "{{LOGIN_MINUTE}}", loginMinute)
	res = strings.ReplaceAll(res, "{{SAVE_TIME_VAL}}", saveTimeVal)
	res = strings.ReplaceAll(res, "{{OPT_SEC}}", selectedOption("second", saveTimeUnit))
	res = strings.ReplaceAll(res, "{{OPT_MIN}}", selectedOption("minute", saveTimeUnit))
	res = strings.ReplaceAll(res, "{{OPT_HOUR}}", selectedOption("hour", saveTimeUnit))
	res = strings.ReplaceAll(res, "{{OPT_DAY}}", selectedOption("day", saveTimeUnit))
	res = strings.ReplaceAll(res, "{{OPT_CODE_NUM}}", selectedOption("number", codeGenType))
	res = strings.ReplaceAll(res, "{{OPT_CODE_SEC}}", selectedOption("secret", codeGenType))
	res = strings.ReplaceAll(res, "{{EXPIRE_STYLE_INPUTS}}", strings.Join(expireStyleInputs, "\n"))
	res = strings.ReplaceAll(res, "{{ALLOWED_TYPES}}", escapedAllowedTypes)
	return strings.ReplaceAll(res, `action="/setup"`, `action="`+html.EscapeString(config.AppPath(setupBasePath(basePaths), "/setup"))+`"`)
}

func selectedOption(expected, current string) string {
	if expected == current {
		return " selected"
	}
	return ""
}

func buildSetupSuccessPage(basePaths ...string) string {
	page := `<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <meta http-equiv="refresh" content="2;url=/#/admin">
  <title>初始化完成</title>
  <style>
    body {
      margin: 0;
      min-height: 100vh;
      display: grid;
      place-items: center;
      padding: 24px;
      font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: #f6f8fb;
      color: #172033;
    }
    main {
      width: min(100%, 420px);
      padding: 28px;
      border: 1px solid #d9e1ec;
      border-radius: 8px;
      background: #fff;
      text-align: center;
      box-shadow: 0 18px 50px rgba(23, 32, 51, .08);
    }
    h1 { margin: 0 0 10px; font-size: 24px; letter-spacing: 0; }
    p { margin: 0 0 22px; color: #60708a; line-height: 1.65; }
    a {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-height: 42px;
      padding: 0 18px;
      border-radius: 6px;
      background: #2563eb;
      color: white;
      text-decoration: none;
      font-weight: 700;
    }
  </style>
</head>
<body>
  <main>
    <h1>初始化完成</h1>
    <p>管理员密码已设置，请使用刚才的密码登录后台。</p>
    <a href="/#/admin">进入后台</a>
  </main>
</body>
</html>`
	return strings.ReplaceAll(page, "/#/admin", html.EscapeString(config.AppPath(setupBasePath(basePaths), "/#/admin")))
}

func setupBasePath(basePaths []string) string {
	if len(basePaths) > 0 {
		return basePaths[0]
	}
	return "/"
}
