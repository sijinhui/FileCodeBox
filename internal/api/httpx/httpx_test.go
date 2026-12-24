package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRouterStaticParamTrailingSlashAndFullPath(t *testing.T) {
	r := New()
	var seenPaths []string
	r.Use(func(c *Context) {
		c.Next()
		seenPaths = append(seenPaths, c.FullPath())
	})

	api := r.Group("/api/ext/admin/delivery-codes")
	api.GET("", func(c *Context) { c.String(200, "list") })
	api.POST("/batch/action", func(c *Context) { c.String(200, "batch-action") })
	api.POST("/:id/action", func(c *Context) { c.String(200, "id-action:%s", c.Param("id")) })
	r.POST("/share/text/", func(c *Context) { c.String(200, "text") })
	r.NoRoute(func(c *Context) { c.JSON(404, H{"error": "missing"}) })

	cases := []struct {
		method   string
		path     string
		wantCode int
		wantBody string
		wantFull string
	}{
		{"GET", "/api/ext/admin/delivery-codes", 200, "list", "/api/ext/admin/delivery-codes"},
		{"POST", "/api/ext/admin/delivery-codes/batch/action", 200, "batch-action", "/api/ext/admin/delivery-codes/batch/action"},
		{"POST", "/api/ext/admin/delivery-codes/42/action", 200, "id-action:42", "/api/ext/admin/delivery-codes/:id/action"},
		{"POST", "/share/text/", 200, "text", "/share/text/"},
		{"POST", "/share/text", 307, "", ""},
		{"GET", "/unknown", 404, `{"error":"missing"}`, ""},
	}

	for i, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		r.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Fatalf("%s %s: status=%d want=%d body=%q", tc.method, tc.path, rec.Code, tc.wantCode, rec.Body.String())
		}
		if tc.wantBody != "" && rec.Body.String() != tc.wantBody {
			t.Fatalf("%s %s: body=%q want=%q", tc.method, tc.path, rec.Body.String(), tc.wantBody)
		}
		if seenPaths[i] != tc.wantFull {
			t.Fatalf("%s %s: FullPath=%q want=%q", tc.method, tc.path, seenPaths[i], tc.wantFull)
		}
	}
}

func TestRouterMiddlewareAbortStopsHandlersAndHeaderDel(t *testing.T) {
	r := New()
	called := false
	r.Use(func(c *Context) {
		c.Header("X-Temp", "1")
		c.Header("X-Temp", "")
		c.AbortWithStatusJSON(http.StatusForbidden, H{"blocked": true})
	})
	r.GET("/secret", func(c *Context) {
		called = true
		c.Status(200)
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/secret", nil))
	if called {
		t.Fatal("aborted middleware still invoked handler")
	}
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d want 403", rec.Code)
	}
	if rec.Header().Get("X-Temp") != "" {
		t.Fatal("empty Header value did not delete header")
	}
}

func TestShouldBindJSONFormAndRequiredSlice(t *testing.T) {
	r := New()
	r.POST("/bind", func(c *Context) {
		var req struct {
			IDs  []uint  `json:"ids" binding:"required"`
			Note *string `json:"note" form:"note"`
		}
		if err := c.ShouldBind(&req); err != nil {
			c.Status(400)
			return
		}
		c.JSON(200, req)
	})

	for _, tc := range []struct {
		body     string
		wantCode int
	}{
		{`{"ids":[1,2],"note":"ok"}`, 200},
		{`{"ids":[]}`, 400},
		{`{}`, 400},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/bind", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(rec, req)
		if rec.Code != tc.wantCode {
			t.Fatalf("body=%s: status=%d want=%d", tc.body, rec.Code, tc.wantCode)
		}
	}
}
