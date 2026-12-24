package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"filecodebox/internal/api/httpx"
)

func TestReleaseBindingContract(t *testing.T) {
	engine := httpx.New()
	engine.POST("/bind", func(c *httpx.Context) {
		var body struct {
			Name string `json:"name" form:"name" binding:"required"`
		}
		if err := c.ShouldBind(&body); err != nil {
			c.Status(http.StatusBadRequest)
			return
		}
		c.String(http.StatusOK, "%s", body.Name)
	})
	for _, tc := range []struct {
		contentType string
		body        string
		status      int
	}{
		{"application/json", `{"name":"example"}`, http.StatusOK},
		{"application/json", `{}`, http.StatusBadRequest},
		{"application/x-www-form-urlencoded", "name=example", http.StatusOK},
		{"application/x-www-form-urlencoded", "", http.StatusBadRequest},
	} {
		request := httptest.NewRequest(http.MethodPost, "/bind", strings.NewReader(tc.body))
		request.Header.Set("Content-Type", tc.contentType)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		if response.Code != tc.status || (tc.status == http.StatusOK && response.Body.String() != "example") {
			t.Errorf("%s %s: status=%d body=%q", tc.contentType, tc.body, response.Code, response.Body.String())
		}
	}
}
