package router_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"filecodebox"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/internal/storage"
	"filecodebox/pkg/token"
)

func deploymentRequest(a *uploadHTTPApp, method, path, accept string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Accept", accept)
	req.RemoteAddr = a.ip
	rec := httptest.NewRecorder()
	a.engine.ServeHTTP(rec, req)
	return rec
}

func TestAPIAndAdminCacheControl(t *testing.T) {
	for _, prefix := range []string{"/", "/box/"} {
		t.Run(prefix, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, prefix, nil)
			admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			auth := map[string]string{"Authorization": "Bearer " + admin}
			for _, tc := range []struct {
				path    string
				headers map[string]string
				status  int
				cache   string
			}{
				{"api/v1/config", nil, 200, "no-store"},
				{"api/missing", nil, 404, "no-store"},
				{"api", nil, 404, "no-store"},
				{"admin", nil, 404, "no-store"},
				{"admin/config/get", nil, 401, "no-store"},
				{"admin/config/get", auth, 200, "no-store"},
				{"admin/file/list", auth, 200, "no-store"},
				{"", nil, 200, "no-cache"},
				{"apiary", nil, 404, ""},
				{"administrator", nil, 404, ""},
				{"ping", nil, 200, ""},
			} {
				out := deliveryCall(a, "GET", prefix+tc.path, "", nil, tc.headers)
				got := out.Result().Header.Values("Cache-Control")
				if out.Code != tc.status || strings.Join(got, ",") != tc.cache {
					t.Errorf("GET %s: status=%d Cache-Control=%q, want %d %q", prefix+tc.path, out.Code, got, tc.status, tc.cache)
				}
			}
		})
	}
}

func TestDeploymentPrefixesSetupAssetsAndPublicConfiguration(t *testing.T) {
	for _, prefix := range []string{"/", "/box/"} {
		t.Run(prefix, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, prefix, nil)
			if _, err := a.cfg.Update(map[string]interface{}{"admin_token": "", "site_url": "https://public.example:8443"}); err != nil {
				t.Fatal(err)
			}
			if got := deploymentRequest(a, "GET", "/health", "application/json"); got.Code != 200 {
				t.Fatalf("health before setup: %d", got.Code)
			}
			page := deploymentRequest(a, "GET", prefix, "text/html")
			if page.Code != 200 || !strings.Contains(page.Body.String(), `action="`+prefix+`setup"`) {
				t.Fatalf("setup page: %d %s", page.Code, page.Body.String())
			}
			blocked := deploymentRequest(a, "GET", prefix+"api/v1/config", "application/json")
			if got := blocked.Result().Header.Get("Cache-Control"); got != "no-store" {
				t.Errorf("setup API Cache-Control = %q, want no-store", got)
			}
			if blocked.Code != 428 || !strings.Contains(blocked.Body.String(), `"setup":"`+prefix+`setup"`) {
				t.Fatalf("setup API hint: %d %s", blocked.Code, blocked.Body.String())
			}
			if prefix != "/" {
				redirect := deploymentRequest(a, "GET", "/box?code=ABC", "text/html")
				if redirect.Code != 308 || redirect.Header().Get("Location") != "/box/?code=ABC" {
					t.Fatalf("canonical redirect: %d %s", redirect.Code, redirect.Header().Get("Location"))
				}
				for _, path := range []string{"/", "/api/v1/config", "/setup", "/assets/manifest.json", "/box2/"} {
					if got := deploymentRequest(a, "GET", path, "text/html"); got.Code != 404 {
						t.Fatalf("outside prefix accepted: %s %d", path, got.Code)
					}
				}
			}
			setup := a.call("POST", prefix+"setup", "", "application/json", strings.NewReader(`{"admin_password":"valid-test-password","confirm_password":"valid-test-password"}`))
			if setup.Code != 200 || !strings.Contains(setup.Body.String(), prefix+"#/admin") {
				t.Fatalf("setup submit: %d %s", setup.Code, setup.Body.String())
			}
			page = deploymentRequest(a, "GET", prefix, "text/html")
			if !strings.Contains(page.Body.String(), `<head><base href="`+prefix+`"><script>window.__FILECODEBOX__=`) || !strings.Contains(page.Body.String(), `"site_url":"https://public.example:8443"`) {
				t.Fatalf("bootstrap missing: %s", page.Body.String())
			}
			base, _ := url.Parse("https://inside.example:12345" + prefix)
			for _, match := range regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(page.Body.String(), -1) {
				if strings.HasSuffix(match[1], ".js") || strings.HasSuffix(match[1], ".css") || strings.HasSuffix(match[1], ".png") || strings.HasSuffix(match[1], ".json") {
					ref, err := url.Parse(match[1])
					if err != nil {
						t.Fatal(err)
					}
					path := base.ResolveReference(ref).RequestURI()
					if got := deploymentRequest(a, "GET", path, "*/*"); got.Code != 200 {
						t.Fatalf("asset %s: %d", path, got.Code)
					}
				}
			}
			for _, suffix := range []string{"api/missing", "share/missing", "assets/missing.js"} {
				if got := deploymentRequest(a, "GET", prefix+suffix, "text/html,*/*"); got.Code != 404 {
					t.Fatalf("API/asset fell back to HTML: %s", suffix)
				}
			}
			public := deploymentRequest(a, "GET", prefix+"api/v1/config", "application/json")
			if public.Code != 200 || !strings.Contains(public.Body.String(), `"base_path":"`+prefix+`"`) || !strings.Contains(public.Body.String(), `"public_config":"`+prefix+`api/v1/config"`) {
				t.Fatalf("public config: %s", public.Body.String())
			}
			head := deploymentRequest(a, "HEAD", prefix, "text/html")
			if head.Code != 200 || head.Body.Len() != 0 {
				t.Fatal("HEAD returned body")
			}
		})
	}
}

func TestBuiltThemeIcons(t *testing.T) {
	if _, err := fs.Stat(assets.Themes, config.DefaultTheme+"/index.html"); err != nil {
		t.Skip("run make frontend to test the built themes")
	}
	app := newUploadHTTPAppAt(t, "/box/", nil)
	for _, theme := range config.Themes() {
		t.Run(theme.Name, func(t *testing.T) {
			if _, err := app.cfg.Update(map[string]any{"themes_select": theme.Key}); err != nil {
				t.Fatal(err)
			}
			page := deploymentRequest(app, "GET", "/box/", "text/html").Body.String()
			icon := regexp.MustCompile(`rel="icon" href="data:image/png;base64,([^"]+)"`).FindStringSubmatch(page)
			if icon == nil || strings.Contains(page, "logo_small.png") {
				t.Fatal("expected an inline favicon without a separate logo request")
			}
			small, err := png.DecodeConfig(base64.NewDecoder(base64.StdEncoding, strings.NewReader(icon[1])))
			if err != nil || small.Width != 32 || small.Height != 32 {
				t.Fatalf("invalid favicon: %v %v", small, err)
			}
			if theme.Key == "themes/2023" {
				return // The legacy theme has no web app manifest.
			}
			manifestURL, _ := url.Parse("https://example.org/box/assets/manifest.json")
			if !strings.Contains(page, `rel="manifest" href="`+manifestURL.Path+`"`) {
				t.Fatal("missing manifest under deployment prefix")
			}
			res := deploymentRequest(app, "GET", manifestURL.Path, "*/*")
			var manifest struct {
				StartURL string `json:"start_url"`
				Icons    []struct{ Src, Sizes, Type string }
			}
			if err := json.Unmarshal(res.Body.Bytes(), &manifest); err != nil || len(manifest.Icons) != 1 {
				t.Fatalf("invalid manifest: %s", res.Body)
			}
			start, err := manifestURL.Parse(manifest.StartURL)
			if err != nil || start.Path != "/box/" {
				t.Fatalf("unexpected start URL %q", manifest.StartURL)
			}
			entry := manifest.Icons[0]
			src, err := manifestURL.Parse(entry.Src)
			if err != nil || src.Query().Get("image_process") != "format,webp" || entry.Type != "" || entry.Sizes != "512x512" {
				t.Fatalf("invalid ESA icon entry: %+v", entry)
			}
			image := deploymentRequest(app, "GET", src.RequestURI(), "image/webp,image/*")
			if image.Header().Get("Content-Type") != "image/png" || !strings.Contains(image.Header().Get("Cache-Control"), "immutable") {
				t.Fatalf("expected cacheable PNG at origin: %d %v", image.Code, image.Header())
			}
			large, err := png.DecodeConfig(image.Body)
			if err != nil || large.Width != 512 || large.Height != 512 {
				t.Fatalf("invalid install icon: %v %v", large, err)
			}
		})
	}
}

func TestDeploymentPrefixPresignAndClaimsKeepOriginalCount(t *testing.T) {
	a := newUploadHTTPAppAt(t, "/box/", nil)
	capability := uploadHTTPCapability(t)
	init := a.call("POST", "/box/presign/upload/init", capability, "application/json", strings.NewReader(`{"file_name":"prefix.txt","file_size":3,"expire_style":"count","expire_value":1}`))
	var response struct {
		Detail service.PresignStatusResult `json:"detail"`
	}
	if err := json.Unmarshal(init.Body.Bytes(), &response); err != nil || init.Code != 200 {
		t.Fatalf("init: %s %v", init.Body.String(), err)
	}
	for _, link := range []string{response.Detail.UploadURL, response.Detail.ProxyUploadURL, response.Detail.LegacyProxyUploadURL} {
		if !strings.HasPrefix(link, "/box/") {
			t.Fatalf("missing proxy prefix: %q", link)
		}
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "prefix.txt")
	_, _ = io.WriteString(part, "abc")
	_ = writer.Close()
	put := a.call("PUT", response.Detail.LegacyProxyUploadURL, capability, writer.FormDataContentType(), &body)
	if err := json.Unmarshal(put.Body.Bytes(), &response); err != nil || put.Code != 200 {
		t.Fatalf("proxy: %s %v", put.Body.String(), err)
	}
	code := response.Detail.Code
	selectBody, _ := json.Marshal(map[string]string{"code": code})
	selected := a.call("POST", "/box/share/select/", "", "application/json", bytes.NewReader(selectBody))
	var detail struct {
		Detail struct {
			DownloadURL string `json:"download_url"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(selected.Body.Bytes(), &detail); err != nil || selected.Code != 200 {
		t.Fatalf("select: %s %v", selected.Body.String(), err)
	}
	link := detail.Detail.DownloadURL
	if !strings.HasPrefix(link, "/box/share/download?") {
		t.Fatalf("claim prefix: %q", link)
	}
	for _, method := range []string{"HEAD", "GET", "GET"} {
		got := deploymentRequest(a, method, link, "*/*")
		if got.Code != 200 || !strings.HasPrefix(got.Header().Get("Content-Location"), "/box/share/download?") {
			t.Fatalf("claim %s: %d %s", method, got.Code, got.Body.String())
		}
	}
	var file model.FileCode
	if err := a.db.Where("code = ?", code).Take(&file).Error; err != nil || file.UsedCount != 1 || file.ExpiredCount != 0 {
		t.Fatalf("wrong consumption: %+v %v", file, err)
	}
	root := newUploadHTTPApp(t)
	if got := deploymentRequest(root, "GET", "/api/v1/config", "application/json"); got.Code != 200 || strings.Contains(got.Body.String(), `"base_path":"/box/"`) {
		t.Fatal("prefix leaked into another app")
	}
}

type deploymentCloudDriver struct{ storage.Driver }

const deploymentCloudURL = "https://cloud.example:8443/object?signature=a%2Fb%3D"

func (d deploymentCloudDriver) GetFileURL(context.Context, storage.StoredFile) (string, error) {
	return deploymentCloudURL, nil
}
func (d deploymentCloudDriver) GetFileResponse(context.Context, storage.StoredFile) (*storage.StoredDownload, error) {
	return &storage.StoredDownload{Stream: io.NopCloser(strings.NewReader("abc")), ContentSize: 3}, nil
}

func TestDeploymentPrefixPreservesExternalCloudURL(t *testing.T) {
	a := newUploadHTTPAppAt(t, "/box/", func(driver storage.Driver) storage.Driver { return deploymentCloudDriver{driver} })
	file := model.FileCode{Code: "CLOUD", StorageID: a.cfg.Get().StorageID, UUIDFileName: "cloud.txt", Size: 3, ExpiredCount: -1}
	if err := a.db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	got := a.call("POST", "/box/share/select/", "", "application/json", strings.NewReader(`{"code":"CLOUD"}`))
	var body struct {
		Detail struct {
			DownloadURL string `json:"download_url"`
			Proxy       bool   `json:"download_via_proxy"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(got.Body.Bytes(), &body); err != nil || got.Code != 200 || body.Detail.DownloadURL != deploymentCloudURL || body.Detail.Proxy {
		t.Fatalf("external URL changed: %s %v", got.Body.String(), err)
	}
}
