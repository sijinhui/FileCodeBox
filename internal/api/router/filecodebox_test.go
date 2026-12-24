package router_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestOriginalVueUploads(t *testing.T) {
	a := newUploadHTTPApp(t)
	init := uploadHTTPStatus(t, a.call("POST", "/chunk/upload/init/", "", "application/x-www-form-urlencoded", strings.NewReader("file_name=vue.txt&file_size=6&chunk_size=4&file_hash=fingerprint")))
	for i, part := range []string{"abcd", "ef"} {
		if res := a.part(t, init.UploadID, "", i, part); res.Code != 200 {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	status := uploadHTTPStatus(t, a.call("GET", "/chunk/upload/status/"+init.UploadID, "", "", nil))
	if status.UploadID != init.UploadID || len(status.UploadedChunks) != 2 {
		t.Fatal(status)
	}
	ready := uploadHTTPStatus(t, a.call("POST", "/chunk/upload/complete/"+init.UploadID, "", "application/x-www-form-urlencoded", strings.NewReader("expire_value=1&expire_style=count")))
	if ready.Code == "" || ready.Name != "vue.txt" {
		t.Fatal(ready)
	}
	if res := a.call("GET", "/share/select/?code="+ready.Code, "", "", nil); res.Code != 200 || res.Body.String() != "abcdef" {
		t.Fatal(res.Code, res.Body.String())
	}
	for _, prefix := range []string{"/presign", "/api/presign"} {
		init := presignHTTPStatus(t, a.call("POST", prefix+"/upload/init", "", "application/json", strings.NewReader(`{"file_name":"proxy.txt","file_size":4}`)))
		if !strings.HasSuffix(init.UploadURL, "/"+init.UploadID) {
			t.Fatal(init.UploadURL)
		}
		data, ctype := presignHTTPBody(t, "good", false)
		ready := presignHTTPStatus(t, a.call("PUT", prefix+"/upload/proxy/"+init.UploadID, "", ctype, bytes.NewReader(data)))
		if ready.Code == "" || ready.Name != "proxy.txt" {
			t.Fatal(ready)
		}
		status := presignHTTPStatus(t, a.call("GET", prefix+"/upload/status/"+init.UploadID, "", "", nil))
		if status.Code != ready.Code {
			t.Fatal(status)
		}
	}
}

func TestMCPUploadsAndAuthorization(t *testing.T) {
	a := newUploadHTTPApp(t)
	call := func(raw, origin, credential string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(raw))
		req.RemoteAddr = a.ip
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		a.engine.ServeHTTP(w, req)
		return w
	}
	for _, tc := range []struct {
		input    string
		status   int
		contains string
	}{
		{`{"jsonrpc":"2.0","id":1,"method":"initialize"}`, 200, "2025-03-26"},
		{`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, 200, "share_file"},
		{`{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202, ""},
		{`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"share_file","arguments":{"filename":"a","content_base64":"?"}}}`, 200, "isError"},
		{`{`, 400, "-32700"},
	} {
		res := call(tc.input, "", "")
		if res.Code != tc.status || !strings.Contains(res.Body.String(), tc.contains) {
			t.Fatal(res.Code, res.Body.String())
		}
	}
	const text = `{"jsonrpc":"2.0","id":42,"method":"tools/call","params":{"name":"share_text","arguments":{"text":"Go 分享"}}}`
	const file = `{"jsonrpc":"2.0","id":43,"method":"tools/call","params":{"name":"share_file","arguments":{"filename":"../a.txt","content_base64":"Z29vZA=="}}}`
	if w := call(text, "https://other.invalid", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if err := service.UpdateAdminConfig(a.db, a.cfg, map[string]any{"mcp_require_token": "1", "site_url": "https://files.example"}); err != nil {
		t.Fatal(err)
	}
	if w := call(text, "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	cfg := a.cfg.Get()
	auth, _, err := token.CreateAdminToken(cfg.JWTSecret, 3600, cfg.AdminToken)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]string{text: "Go 分享", file: "good"} {
		res := call(raw, "https://example.com", auth)
		var decoded struct {
			Result struct {
				StructuredContent struct{ Code, URL, Markdown string }
			}
		}
		if err := json.Unmarshal(res.Body.Bytes(), &decoded); err != nil {
			t.Fatal(err)
		}
		data := decoded.Result.StructuredContent
		if data.Code == "" || data.URL != "https://files.example/#/?code="+data.Code || !strings.Contains(data.Markdown, data.URL) {
			t.Fatal(res.Code, res.Body.String())
		}
		get := a.call("GET", "/share/select/?code="+data.Code, "", "", nil)
		if get.Code != 200 || !strings.Contains(get.Body.String(), want) {
			t.Fatal(get.Code, get.Body.String())
		}
	}
}

func TestThemeSwitchAndEndpointGuard(t *testing.T) {
	a := newUploadHTTPApp(t)
	t.Setenv("APP_ENV", "production")
	for _, bad := range []map[string]any{{"themes_select": "../data"}, {"mcp_require_token": 2}, {"webdav_url": "http://127.0.0.1:9000"}, {"s3_hostname": "example.internal"}, {"s3_endpoint_url": "file:///etc/"}} {
		if err := service.UpdateAdminConfig(a.db, a.cfg, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if err := service.UpdateAdminConfig(a.db, a.cfg, map[string]any{"themes_select": "themes/glass", "themes_choices": []string{}, "background": "/a.png?x=1&y=2", "name": "<test>"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := service.GetAdminConfig(a.cfg)
	if err != nil {
		t.Fatal(err)
	}
	choices, _ := json.Marshal(cfg["themes_choices"])
	if !strings.Contains(string(choices), "themes/glass") {
		t.Fatal(string(choices))
	}
	page := a.call("GET", "/", "", "", nil)
	if !strings.Contains(page.Body.String(), `data-background="/a.png?x=1&amp;y=2"`) || !strings.Contains(page.Body.String(), "&lt;test&gt;") {
		t.Fatal(page.Body.String())
	}
}

func TestMCPStreamedFileAndRejection(t *testing.T) {
	a := newUploadHTTPApp(t)
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	payload := bytes.Repeat([]byte{0xff, 0x00, 0x02}, 128<<10)
	encoded := base64.StdEncoding.EncodeToString(payload)
	for _, unknownLength := range []bool{false, true} {
		body := `{"jsonrpc":"2.0","id":"file","method":"tools/call","params":{"name":"share_file","arguments":{"content_base64":"` + encoded + `","filename":"after.bin"}}}`
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		req.RemoteAddr = a.ip
		req.Header.Set("Content-Type", "application/json")
		if unknownLength {
			req.ContentLength = -1
		}
		res := httptest.NewRecorder()
		a.engine.ServeHTTP(res, req)
		var reply struct {
			Result struct{ StructuredContent struct{ Code string } }
		}
		if err := json.Unmarshal(res.Body.Bytes(), &reply); err != nil || reply.Result.StructuredContent.Code == "" {
			t.Fatal(err, res.Body.String())
		}
		get := a.call("GET", "/share/select/?code="+reply.Result.StructuredContent.Code, "", "", nil)
		if get.Code != 200 || !bytes.Equal(get.Body.Bytes(), payload) {
			t.Fatal("MCP download mismatch", get.Code)
		}
	}
	if _, err := a.cfg.Update(map[string]any{"mcp_require_token": 1}); err != nil {
		t.Fatal(err)
	}
	res := a.call("POST", "/mcp", "", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"share_file","arguments":{"content_base64":"`+encoded+`","filename":"private.bin"}}}`))
	if res.Code != 401 {
		t.Fatal("authorization bypass", res.Code)
	}
	if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
		t.Fatal("MCP temp leak", list, err)
	}
}
