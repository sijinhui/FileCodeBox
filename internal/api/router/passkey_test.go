package router_test

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/api/router"
	"filecodebox/internal/config"
	"filecodebox/internal/passkey"
	"filecodebox/internal/repository"
	"filecodebox/pkg/token"
)

func TestPasswordlessMigration(t *testing.T) {
	const origin = "https://files.example.com"
	root := t.TempDir()
	db, err := repository.InitDB(filepath.Join(root, "account.db"))
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	cfg := config.DefaultDynamicConfig()
	cfg.AdminToken, cfg.JWTSecret = rand.Text(), rand.Text()
	old, _, err := token.CreateAdminToken(cfg.JWTSecret, 3600, cfg.AdminToken)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"http://files.example.com", "https://files.example.com/path", "https://user@files.example.com"} {
		test := cfg.Clone()
		if test.EnablePasskeys(bad) == nil {
			t.Fatal("accepted invalid origin")
		}
	}
	if err := cfg.EnablePasskeys(origin); err != nil {
		t.Fatal(err)
	}
	if cfg.AdminToken != "" || !cfg.IsInitialized() {
		t.Fatal("legacy authentication is still enabled")
	}
	cfg.MCPRequireToken = 1
	session, _, err := cfg.Passkeys.SignIn(cfg.JWTSecret, 300)
	if err != nil {
		t.Fatal(err)
	}
	mgr := config.NewConfigManager(cfg)
	static := config.DefaultStaticConfig()
	static.Storage.Local.RootPath = filepath.Join(root, "store")
	static.Storage.Local.DataRoot = root
	static.Storage.Local.TempPath = filepath.Join(root, "temp")
	engine := httpx.New()
	if err := router.SetupRouter(engine, db, mgr, nil, static, time.Now()); err != nil {
		t.Fatal(err)
	}
	saved, err := repository.LoadDynamicConfig(db)
	if err != nil || saved.EnablePasskeys("") != nil || saved.Passkeys == nil || saved.EnablePasskeys("https://other.example.com") == nil {
		t.Fatal("passkey origin persistence")
	}
	call := func(method, path, from, bearer, body string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "[2001:db8:7::1]:1234"
		req.Header.Set("Content-Type", "application/json")
		if from != "" {
			req.Header.Set("Origin", from)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s expected %d got %d", path, status, rec.Code)
		}
		if strings.HasPrefix(path, "/admin/passkeys") && (rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Access-Control-Allow-Origin") != "") {
			t.Fatal("passkey cache or CORS policy")
		}
		return rec.Body.String()
	}
	call("POST", "/admin/login", origin, "", "{}", 403)
	call("POST", "/setup", origin, "", "{}", 303)
	call("GET", "/admin/verify", origin, old, "", 401)
	call("GET", "/admin/passkeys", origin, "", "", 401)
	begin := "/admin/passkeys/begin"
	call("POST", begin, "https://other.example.com", "", `{"action":"login"}`, 403)
	call("POST", begin, origin, "", `{"action":"login"}`, 409)
	call("POST", begin, origin, "", `{"action":"add"}`, 401)
	call("POST", begin, origin, session, `{"action":"remove"}`, 409)
	for _, patch := range []string{`{"PassKeys":null}`, `{"ADMIN_TOKEN":"changed"}`} {
		call("PATCH", "/admin/config/update", origin, session, patch, 400)
	}
	data := call("GET", "/admin/config/get", origin, session, "", 200)
	if strings.Contains(data, "passkeys") || strings.Contains(data, cfg.JWTSecret) {
		t.Fatal("settings leaked")
	}
	code, err := repository.IssueEmergency(db)
	if err != nil {
		t.Fatal(err)
	}
	var result struct{ Detail struct{ Flow string } }
	data = call("POST", begin, origin, "", fmt.Sprintf(`{"action":"recover","code":%q}`, code), 200)
	if json.Unmarshal([]byte(data), &result) != nil || result.Detail.Flow == "" || !strings.Contains(data, `"userVerification":"required"`) || !strings.Contains(data, `"residentKey":"required"`) {
		t.Fatal("invalid registration options")
	}
	call("POST", "/admin/passkeys/finish", origin, "", fmt.Sprintf(`{"flow":%q,"credential":{}}`, result.Detail.Flow), 403)
	if !repository.CheckEmergency(db, passkey.CodeHash(code)) {
		t.Fatal("failed registration consumed code")
	}
	mcp := `{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"share_text","arguments":{}}}`
	call("POST", "/mcp", "", session, mcp, 200)
	call("POST", "/admin/logout", origin, session, "{}", 200)
	call("POST", "/mcp", "", session, mcp, 401)
	call("GET", "/admin/verify", origin, session, "", 401)
	saved, err = repository.LoadDynamicConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = saved.VerifyAdmin(session); err == nil {
		t.Fatal("revoked JWT survived restart")
	}
}
