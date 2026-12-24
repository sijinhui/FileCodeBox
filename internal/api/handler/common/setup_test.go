package common

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"filecodebox/internal/api/httpx"
	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
	}
	_ = db.AutoMigrate(&model.KeyValue{})
	return db
}

func TestSetupWizardFlow(t *testing.T) {
	db := setupTestDB(t)

	// 初始未配置 admin_token
	dynCfg := config.DefaultDynamicConfig()
	dynCfg.AdminToken = ""
	cfgMgr := config.NewConfigManager(dynCfg)

	handler := NewSetupHandler(db, cfgMgr)

	r := httpx.New()
	r.Use(SetupGuardMiddleware(cfgMgr))
	r.GET("/setup", handler.GetSetupPage)
	r.POST("/setup", handler.PostSetupSubmit)
	r.GET("/api/test", func(c *httpx.Context) {
		c.JSON(200, httpx.H{"status": "ok"})
	})

	// 1. 未初始化时访问 API 应被拦截返回 HTTP 428
	apiReq := httptest.NewRequest(http.MethodGet, "/api/test", nil)
	apiReq.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, apiReq)
	if w.Code != http.StatusPreconditionRequired {
		t.Fatalf("expected 428 for uninitialized API, got %d", w.Code)
	}

	var errResp map[string]interface{}
	_ = json.Unmarshal(w.Body.Bytes(), &errResp)
	if errResp["code"] != float64(428) {
		t.Errorf("expected code 428, got %v", errResp["code"])
	}

	// 2. 浏览器访问未初始化页面应直接渲染 setup 页面
	browserReq := httptest.NewRequest(http.MethodGet, "/", nil)
	browserReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, browserReq)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for browser setup render, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "初始化 FileCodeBox") {
		t.Errorf("expected setup page title in HTML body")
	}

	// 3. 提交密码不匹配测试
	formMismatch := url.Values{
		"admin_password":   {"admin123456"},
		"confirm_password": {"mismatch_pass"},
	}
	submitMismatch := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(formMismatch.Encode()))
	submitMismatch.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, submitMismatch)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for password mismatch, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "两次输入的管理员密码不一致") {
		t.Errorf("expected error message in response")
	}

	// 4. 正确完成初次配置提交
	formValid := url.Values{
		"admin_password":     {"supersecret123"},
		"confirm_password":   {"supersecret123"},
		"site_name":          {"My Customized FileCodeBox"},
		"upload_size_value":  {"20"},
		"upload_size_unit":   {"MB"},
		"save_time_value":    {"7"},
		"save_time_unit":     {"day"},
		"allowed_file_types": {"*"},
		"open_upload":        {"1"},
		"enable_chunk":       {"1"},
		"code_generate_type": {"number"},
	}
	submitValid := httptest.NewRequest(http.MethodPost, "/setup", strings.NewReader(formValid.Encode()))
	submitValid.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, submitValid)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid setup submit, got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "初始化完成") {
		t.Errorf("expected success page")
	}

	// 5. 验证配置已更新并初始化
	activeCfg := cfgMgr.Get()
	if !activeCfg.IsInitialized() {
		t.Errorf("expected system to be initialized")
	}
	if activeCfg.Name != "My Customized FileCodeBox" {
		t.Errorf("expected site name updated, got %s", activeCfg.Name)
	}
	if activeCfg.UploadSize != 20*1024*1024 {
		t.Errorf("expected upload size 20MB, got %d", activeCfg.UploadSize)
	}
	if activeCfg.MaxSaveSeconds != 7*86400 {
		t.Errorf("expected max save seconds 7 days, got %d", activeCfg.MaxSaveSeconds)
	}
	if activeCfg.CodeGenerateType != "number" {
		t.Errorf("expected code_generate_type number, got %s", activeCfg.CodeGenerateType)
	}

	// 6. 初始化后 API 正常放行
	apiReq = httptest.NewRequest(http.MethodGet, "/api/test", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, apiReq)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for initialized API, got %d", w.Code)
	}

	// 7. 初始化后访问 /setup 应该重定向至首页 (303 SeeOther)
	setupAgain := httptest.NewRequest(http.MethodGet, "/setup", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, setupAgain)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect when accessing /setup after init, got %d", w.Code)
	}
}
