package router_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
)

func TestShareAdjustmentHTTPAuthorityAndAbsoluteTargets(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			if _, err := a.cfg.Update(map[string]interface{}{"share_adjustment_enabled": 1, "share_adjustment_max_total": 10}); err != nil {
				t.Fatal(err)
			}
			key := "m1." + strings.Repeat("a", 64)
			ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), key)
			if _, err := service.CreateTextShare(ctx, a.db, a.cfg.Get(), "managed", 2, "count"); err != nil {
				t.Fatal(err)
			}
			call := func(method, token, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, base+"api/ext/shares/current", strings.NewReader(body))
				req.RemoteAddr = a.ip
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-Management-Token", token)
				out := httptest.NewRecorder()
				a.engine.ServeHTTP(out, req)
				return out
			}
			for _, foreign := range []string{"", "12345", "m1." + strings.Repeat("b", 64)} {
				if out := call("PATCH", foreign, "invalid JSON"); out.Code != 404 {
					t.Fatalf("foreign accepted: %d", out.Code)
				}
			}
			for _, payload := range []string{`{"total_count":11}`, `{"expired_at":"2030-01-01T00:00:00Z"}`, `{}`} {
				if out := call("PATCH", key, payload); out.Code != 409 {
					t.Fatalf("mode/limit: %d %s", out.Code, out.Body.String())
				}
			}
			if out := call("PATCH", key, `{"total_count":3,"used_count":0}`); out.Code != 400 {
				t.Fatal("accepted counter override")
			}
			for range 2 {
				out := call("PATCH", key, `{"total_count":5}`)
				var envelope struct{ Detail model.ShareManagement }
				if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil || out.Code != 200 || envelope.Detail.ExpiredCount != 5 || envelope.Detail.Adjustment == nil || envelope.Detail.Adjustment.MaxTotal != 10 || out.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("adjustment response: %d %s", out.Code, out.Body.String())
				}
			}
		})
	}
}
