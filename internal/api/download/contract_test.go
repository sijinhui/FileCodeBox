package download_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"filecodebox/internal/api/handler/admin"
	"filecodebox/internal/api/handler/share"
	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/storage"
	"filecodebox/internal/storage/local"
	"filecodebox/internal/storage/webdav"
	"filecodebox/pkg/token"
)

func TestDownloadRangeAndBackendErrorsKeepUsageAccurate(t *testing.T) {
	for _, endpoint := range []string{"legacy", "token", "admin"} {
		for _, state := range []string{"available", "missing", "unavailable"} {
			t.Run(endpoint+"/"+state, func(t *testing.T) {
				root := t.TempDir()
				db, err := repository.InitDB(filepath.Join(root, "files.db"))
				if err != nil {
					t.Fatal(err)
				}
				connection, _ := db.DB()
				defer connection.Close()
				cfg := config.DefaultDynamicConfig()
				cfg.JWTSecret = "download-contract-test-secret"
				manager := config.NewConfigManager(cfg)
				base, err := local.NewDriver(filepath.Join(root, "uploads"), filepath.Join(root, "temp"))
				if err != nil {
					t.Fatal(err)
				}
				var driver storage.Driver = base
				file := model.FileCode{Code: "DOWNLOAD", Prefix: "payload", Suffix: ".txt", UUIDFileName: "payload.txt", Size: 10, ExpiredCount: 3}
				if err := db.Create(&file).Error; err != nil {
					t.Fatal(err)
				}
				if state == "available" {
					if err := base.SaveFile(context.Background(), strings.NewReader("0123456789"), "payload.txt", "text/plain"); err != nil {
						t.Fatal(err)
					}
				} else if state == "unavailable" {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						http.Error(w, "injected storage outage", http.StatusServiceUnavailable)
					}))
					defer server.Close()
					cfg.WebDAVURL = server.URL
					driver, err = webdav.NewDriver(cfg)
					if err != nil {
						t.Fatal(err)
					}
				}
				router := httpx.New()
				router.GET("/legacy", share.NewSelectHandler(db, manager, driver).GetCodeFile)
				router.GET("/token", share.NewDownloadHandler(db, manager, driver, "").DownloadFile)
				router.GET("/admin", admin.NewFileHandler(db, manager, driver, "").DownloadFile)
				url := "/" + endpoint + "?code=" + file.Code + "&id=" + strconv.Itoa(int(file.ID)) + "&key=" + token.GetSelectToken(file.Code, cfg.JWTSecret, 0)
				request := httptest.NewRequest(http.MethodGet, url, nil)
				request.Header.Set("Range", "bytes=2-5")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				wantStatus := map[string]int{"available": 206, "missing": 404, "unavailable": 502}[state]
				if response.Code != wantStatus {
					t.Fatalf("status %d: %s", response.Code, response.Body)
				}
				if state == "available" && (response.Body.String() != "2345" || response.Header().Get("Content-Range") != "bytes 2-5/10") {
					t.Fatalf("incorrect range: %v, %q", response.Header(), response.Body)
				}
				var stored model.FileCode
				if err := db.First(&stored, file.ID).Error; err != nil {
					t.Fatal(err)
				}
				wantUsed := 0
				if state == "available" && endpoint != "admin" {
					wantUsed = 1
				}
				if stored.UsedCount != wantUsed || stored.ExpiredCount != 3-wantUsed {
					t.Fatalf("incorrect usage after status %d: used=%d remaining=%d", response.Code, stored.UsedCount, stored.ExpiredCount)
				}
			})
		}
	}
}
