package middleware

import (
	"bytes"
	"net/http/httptest"
	"strings"
	"testing"

	"filecodebox/internal/api/httpx"
)

func TestRequestLogsNeverIncludeCapabilitiesOrPanicValues(t *testing.T) {
	var output bytes.Buffer
	engine := httpx.New()
	engine.Use(AccessLogger(&output), Recovery(&output))
	engine.GET("/share/download", func(c *httpx.Context) { c.String(200, "safe") })
	engine.GET("/panic/:id", func(c *httpx.Context) { panic(c.GetHeader("X-Upload-Token")) })
	for _, path := range []string{"/share/download?claim=claim-secret&key=signing-secret", "/panic/private-id?claim=claim-secret"} {
		request := httptest.NewRequest("GET", path, nil)
		request.Header.Set("X-Claim-Token", "claim-header-secret")
		request.Header.Set("X-Upload-Token", "upload-secret")
		request.Header.Set("Authorization", "Bearer admin-secret")
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, request)
		if strings.HasPrefix(path, "/panic/") && rec.Code != 500 {
			t.Fatalf("panic status %d", rec.Code)
		}
	}
	for _, secret := range []string{"claim-secret", "signing-secret", "claim-header-secret", "upload-secret", "admin-secret", "private-id"} {
		if strings.Contains(output.String(), secret) {
			t.Fatalf("request secret leaked: %s", secret)
		}
	}
	if !strings.Contains(output.String(), "/share/download") || !strings.Contains(output.String(), "/panic/:id") {
		t.Fatal("route diagnostics missing")
	}
}
