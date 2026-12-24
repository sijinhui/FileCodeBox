package router_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/token"
)

func claimHTTPFile(t *testing.T, a *uploadHTTPApp, text bool) model.FileCode {
	t.Helper()
	expiry := time.Now().UTC().Add(time.Hour)
	file := model.FileCode{Code: "CLAIM-HTTP", Prefix: "claim", Suffix: ".txt", Size: 10, UUIDFileName: "claim.txt", ExpiredCount: 1, ExpiredAt: &expiry}
	if text {
		body := "0123456789"
		file.Text = &body
	} else if err := a.driver.SaveFile(context.Background(), strings.NewReader("0123456789"), "claim.txt", "text/plain"); err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	return file
}
func claimCall(a *uploadHTTPApp, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = a.ip
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	a.engine.ServeHTTP(rec, req)
	return rec
}
func pendingHTTPClaim(t *testing.T, a *uploadHTTPApp) string {
	t.Helper()
	raw, err := service.NewDownloadClaimToken()
	if err != nil {
		t.Fatal(err)
	}
	rec := claimCall(a, "POST", "/api/ext/claims", `{"code":"CLAIM-HTTP"}`, map[string]string{"X-Claim-Token": raw})
	if rec.Code != 200 {
		t.Fatalf("init: %d %s", rec.Code, rec.Body)
	}
	var envelope struct{ Detail map[string]interface{} }
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Detail["claim_token"] != raw || envelope.Detail["claim_active"] != false || envelope.Detail["content"] != nil || envelope.Detail["text"] != nil {
		t.Fatalf("claim init returned body or wrong authority: %s", rec.Body)
	}
	return raw
}
func claimUsage(t *testing.T, a *uploadHTTPApp, file model.FileCode, used int) {
	t.Helper()
	var current model.FileCode
	if err := a.db.First(&current, file.ID).Error; err != nil {
		t.Fatal(err)
	}
	if current.UsedCount != used || current.ExpiredCount != 1-used {
		t.Fatalf("usage %d/%d, expected %d/%d", current.UsedCount, current.ExpiredCount, used, 1-used)
	}
}

func TestDownloadHTTPMetadataConditionsAndLastUseRanges(t *testing.T) {
	a := newUploadHTTPApp(t)
	file := claimHTTPFile(t, a, false)
	raw := pendingHTTPClaim(t, a)
	path := "/share/download?code=" + file.Code + "&claim=" + url.QueryEscape(raw)
	head := claimCall(a, "HEAD", path, "", nil)
	if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("ETag") == "" {
		t.Fatalf("HEAD: %d %s", head.Code, head.Body)
	}
	checks := []struct {
		headers map[string]string
		status  int
	}{
		{map[string]string{"If-None-Match": head.Header().Get("ETag")}, 304},
		{map[string]string{"If-Modified-Since": head.Header().Get("Last-Modified")}, 304},
		{map[string]string{"If-Match": "\"wrong\""}, 412},
		{map[string]string{"Range": "bytes=50-100"}, 416},
		{map[string]string{"Range": "bytes=" + strings.Repeat("0-0,", 16) + "0-0"}, 416},
	}
	for _, check := range checks {
		rec := claimCall(a, "GET", path, "", check.headers)
		if rec.Code != check.status {
			t.Fatalf("conditions %v: %d %s", check.headers, rec.Code, rec.Body)
		}
		claimUsage(t, a, file, 0)
	}
	first := claimCall(a, "GET", path, "", map[string]string{"Range": "bytes=0-3"})
	if first.Code != 206 || first.Body.String() != "0123" {
		t.Fatalf("first range: %d %s", first.Code, first.Body)
	}
	second := claimCall(a, "GET", path, "", map[string]string{"Range": "bytes=4-9", "If-Range": first.Header().Get("ETag")})
	if second.Code != 206 || second.Body.String() != "456789" {
		t.Fatalf("last use resume: %d %s", second.Code, second.Body)
	}
	whole := claimCall(a, "GET", path, "", map[string]string{"Range": "bytes=4-9", "If-Range": "\"old-etag\""})
	if whole.Code != 200 || whole.Body.String() != "0123456789" {
		t.Fatalf("If-Range fallback: %d %s", whole.Code, whole.Body)
	}
	claimUsage(t, a, file, 1)
	for _, legacy := range []string{"/share/select/?code=" + file.Code, "/share/download?code=" + file.Code + "&key=" + token.GetSelectToken(file.Code, a.cfg.Get().JWTSecret, 0)} {
		if rec := claimCall(a, "GET", legacy, "", nil); rec.Code != 404 {
			t.Fatalf("legacy silently reused another claim: %d %s", rec.Code, rec.Body)
		}
	}
	if first.Header().Get("X-Claim-Token") != raw || first.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(first.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("claim response lacks privacy headers")
	}
}

func TestDownloadHTTPConcurrentFirstRangesAndFixedExpiry(t *testing.T) {
	a := newUploadHTTPApp(t)
	file := claimHTTPFile(t, a, false)
	raw := pendingHTTPClaim(t, a)
	path := "/share/download?code=" + file.Code + "&claim=" + raw
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 4)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- claimCall(a, "GET", path, "", map[string]string{"Range": "bytes=0-3"})
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	for rec := range results {
		if rec.Code != 206 || rec.Body.String() != "0123" {
			t.Fatalf("parallel range: %d %s", rec.Code, rec.Body)
		}
	}
	claimUsage(t, a, file, 1)
	status := claimCall(a, "GET", "/api/ext/claims/current?code="+file.Code, "", map[string]string{"X-Claim-Token": raw})
	if status.Code != 200 || strings.Contains(status.Body.String(), `"text"`) {
		t.Fatalf("status: %d %s", status.Code, status.Body)
	}
	past := time.Now().UTC().Add(-time.Second)
	if err := a.db.Model(&model.DownloadClaim{}).Where("file_id = ?", file.ID).Update("expires_at", past).Error; err != nil {
		t.Fatal(err)
	}
	if rec := claimCall(a, "GET", path, "", nil); rec.Code != 410 {
		t.Fatalf("claim expiry ignored: %d %s", rec.Code, rec.Body)
	}
	claimUsage(t, a, file, 1)
}

func TestDownloadHTTPTextLostResponseReplaysOriginalClaim(t *testing.T) {
	a := newUploadHTTPApp(t)
	file := claimHTTPFile(t, a, true)
	raw := pendingHTTPClaim(t, a)
	headers := map[string]string{"X-Claim-Token": raw}
	for attempt := 0; attempt < 2; attempt++ {
		rec := claimCall(a, "POST", "/share/select/", `{"code":"CLAIM-HTTP"}`, headers)
		if rec.Code != 200 {
			t.Fatalf("text attempt %d: %d %s", attempt, rec.Code, rec.Body)
		}
		var result struct {
			Detail struct {
				Content string
				Used    int  `json:"used_count"`
				Active  bool `json:"claim_active"`
			}
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Detail.Content != "0123456789" || result.Detail.Used != 1 || !result.Detail.Active {
			t.Fatalf("text result inaccurate: %s", rec.Body)
		}
	}
	claimUsage(t, a, file, 1)
	if rec := claimCall(a, "POST", "/share/select/", `{"code":"CLAIM-HTTP"}`, nil); rec.Code != 404 {
		t.Fatalf("old caller got free text: %d %s", rec.Code, rec.Body)
	}
	path := "/share/download?code=" + file.Code + "&claim=" + raw
	if rec := claimCall(a, "GET", path, "", map[string]string{"Range": "bytes=0-2"}); rec.Code != 416 {
		t.Fatalf("text range accepted: %d %s", rec.Code, rec.Body)
	}
	if rec := claimCall(a, "GET", path, "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "0123456789") {
		t.Fatalf("text replay: %d %s", rec.Code, rec.Body)
	}
	claimUsage(t, a, file, 1)
}

func TestDownloadHTTPRejectsForeignTokensAndMissingObjectsWithoutConsumption(t *testing.T) {
	a := newUploadHTTPApp(t)
	file := claimHTTPFile(t, a, false)
	raw := pendingHTTPClaim(t, a)
	foreign, err := service.NewDownloadClaimToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, credential := range []string{foreign, uploadHTTPCapability(t), "malformed"} {
		rec := claimCall(a, "GET", "/share/download?code="+file.Code+"&claim="+credential, "", nil)
		if rec.Code != 403 {
			t.Fatalf("invalid authority accepted: %d %s", rec.Code, rec.Body)
		}
	}
	if err := a.driver.DeleteFile(context.Background(), storage.StoredFile{UUIDFileName: file.UUIDFileName}); err != nil {
		t.Fatal(err)
	}
	rec := claimCall(a, "GET", "/share/download?code="+file.Code+"&claim="+raw, "", nil)
	if rec.Code != 404 {
		t.Fatalf("missing object: %d %s", rec.Code, rec.Body)
	}
	claimUsage(t, a, file, 0)
}
