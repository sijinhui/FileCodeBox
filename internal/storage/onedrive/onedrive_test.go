package onedrive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
)

type graphFixture struct {
	mu                     sync.Mutex
	files                  map[string][]byte
	folders                map[string]bool
	upload                 []byte
	uploadTarget           string
	tokens, ranges         int
	folderChecks           int
	enforceParentOnContent bool
	failure                string
	server                 *httptest.Server
}

func newGraphFixture(t *testing.T) (*Driver, *graphFixture) {
	t.Helper()
	f := &graphFixture{files: map[string][]byte{}, folders: map[string]bool{"": true}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		jsonReply := func(value interface{}) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(value)
		}
		if r.URL.Path == "/oauth" {
			if err := r.ParseForm(); err != nil || r.FormValue("grant_type") != "password" || r.FormValue("scope") != "https://graph.microsoft.com/.default" {
				t.Error("incorrect OAuth request")
			}
			f.tokens++
			jsonReply(map[string]interface{}{"access_token": "test-access-token", "expires_in": 3600})
			return
		}
		if r.URL.Path == "/bytes" {
			if r.Header.Get("Authorization") != "" {
				t.Error("Graph token leaked to download endpoint")
			}
			if f.failure == "download" {
				w.WriteHeader(503)
				return
			}
			body, ok := f.files[r.URL.Query().Get("path")]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", fmt.Sprint(len(body)))
			_, _ = w.Write(body)
			return
		}
		if r.URL.Path == "/upload-session" {
			if r.Header.Get("Authorization") != "" {
				t.Error("Graph token leaked to upload URL")
			}
			if r.Method == "DELETE" {
				w.WriteHeader(204)
				return
			}
			var start, end, total int
			if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &start, &end, &total); err != nil {
				t.Error(err)
			}
			body, _ := io.ReadAll(r.Body)
			if start != len(f.upload) || len(body) != end-start+1 || int64(len(body)) != r.ContentLength {
				t.Error("wrong Graph byte ranges")
			}
			if end+1 != total && len(body)%(320*1024) != 0 {
				t.Error("unaligned Graph range")
			}
			f.ranges++
			f.upload = append(f.upload, body...)
			if end+1 == total {
				f.files[f.uploadTarget] = bytes.Clone(f.upload)
				w.WriteHeader(201)
			} else {
				w.WriteHeader(202)
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-access-token" {
			t.Error("Graph request missing token")
		}
		tail := strings.TrimPrefix(r.URL.Path, "/v1.0/me/drive/root")
		name, action := "", tail
		if strings.HasPrefix(tail, ":/") {
			end := strings.LastIndex(tail, ":")
			name, action = tail[2:end], tail[end+1:]
		}
		if f.failure == r.Method {
			w.WriteHeader(503)
			return
		}
		switch {
		case action == "/children" && r.Method == "POST":
			var item struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&item)
			f.folders[path.Join(name, item.Name)] = true
			w.WriteHeader(201)
		case action == "/content" && r.Method == "PUT":
			if f.enforceParentOnContent && !f.folders[path.Dir(name)] {
				w.WriteHeader(404)
				return
			}
			body, _ := io.ReadAll(r.Body)
			if len(body) > simpleUploadLimit {
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			if r.ContentLength != int64(len(body)) {
				t.Error("simple PUT missing exact length")
			}
			f.files[name] = body
			w.WriteHeader(201)
		case action == "/createUploadSession" && r.Method == "POST":
			f.uploadTarget, f.upload = name, nil
			jsonReply(map[string]string{"uploadUrl": f.server.URL + "/upload-session"})
		case action == "" && r.Method == "GET":
			if f.folders[name] {
				f.folderChecks++
				jsonReply(map[string]interface{}{"folder": map[string]interface{}{}})
				return
			}
			body, exists := f.files[name]
			if !exists {
				w.WriteHeader(404)
				return
			}
			jsonReply(map[string]interface{}{"size": len(body), "@microsoft.graph.downloadUrl": f.server.URL + "/bytes?path=" + url.QueryEscape(name), "lastModifiedDateTime": "2030-01-01T00:00:00Z"})
		case action == "" && r.Method == "DELETE":
			delete(f.files, name)
			for key := range f.files {
				if strings.HasPrefix(key, name+"/") {
					delete(f.files, key)
				}
			}
			delete(f.folders, name)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected Graph operation %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
		}
	}))
	t.Cleanup(f.server.Close)
	cfg := config.DefaultDynamicConfig()
	cfg.OneDriveDomain, cfg.OneDriveClientID, cfg.OneDriveUsername, cfg.OneDrivePassword = "test-tenant", "test-client", "test-user", "test-password"
	cfg.OneDriveRootPath = "root.with.dots"
	driver, err := NewDriver(cfg, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	driver.tokenURL, driver.graphURL, driver.client = f.server.URL+"/oauth", f.server.URL+"/v1.0", f.server.Client()
	t.Cleanup(func() { _ = driver.Close() })
	return driver, f
}

func TestOneDriveHTTPCompleteLifecycle(t *testing.T) {
	driver, fixture := newGraphFixture(t)
	ctx := context.Background()
	for _, body := range [][]byte{[]byte("hello"), {}, bytes.Repeat([]byte("z"), uploadPartSize+123)} {
		name := fmt.Sprintf("nested/report-%d.txt", len(body))
		if err := driver.SaveFile(ctx, bytes.NewReader(body), name, "text/plain"); err != nil {
			t.Fatal(err)
		}
		stored := storage.StoredFile{UUIDFileName: name}
		download, err := driver.GetFileResponse(ctx, stored)
		if err != nil {
			t.Fatal(err)
		}
		actual, err := io.ReadAll(download.Stream)
		_ = download.Close()
		if err != nil || !bytes.Equal(actual, body) || download.ContentSize != int64(len(body)) {
			t.Fatal("download differs")
		}
		if direct, err := driver.GetFileURL(ctx, stored); err != nil || direct == "" {
			t.Fatalf("direct link missing: %v", err)
		}
		if err := driver.DeleteFile(ctx, stored); err != nil {
			t.Fatal(err)
		}
		if exists, err := driver.FileExists(ctx, name); err != nil || exists {
			t.Fatalf("delete failed: %v", err)
		}
	}
	fixture.mu.Lock()
	defer fixture.mu.Unlock()
	if fixture.tokens != 1 || fixture.ranges != 2 {
		t.Fatalf("token caching/range upload: tokens=%d ranges=%d", fixture.tokens, fixture.ranges)
	}
}

func TestOneDriveChunksAndHTTPFailures(t *testing.T) {
	driver, fixture := newGraphFixture(t)
	ctx := context.Background()
	name := "nested/final.txt"
	records := map[int]string{}
	for i, body := range [][]byte{[]byte("abcd"), []byte("ef")} {
		hash := sha256.Sum256(body)
		records[i] = hex.EncodeToString(hash[:])
		if err := driver.SaveChunk(ctx, "upload-test", i, body, records[i], name); err != nil {
			t.Fatal(err)
		}
	}
	if _, hash, err := driver.MergeChunks(ctx, "upload-test", 2, 4, name, records); err != nil || hash == "" {
		t.Fatalf("merge: %v", err)
	}
	if err := driver.CleanChunks(ctx, "upload-test", name); err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	for name := range fixture.files {
		if strings.Contains(name, "/chunks/") {
			t.Fatal("chunks remain")
		}
	}
	fixture.mu.Unlock()
	for _, action := range []string{"DELETE", "GET", "download"} {
		fixture.mu.Lock()
		fixture.failure = action
		fixture.mu.Unlock()
		var err error
		if action == "DELETE" {
			err = driver.DeleteFile(ctx, storage.StoredFile{UUIDFileName: name})
		} else {
			_, err = driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: name})
		}
		var status *storage.HTTPError
		if !errors.As(err, &status) || status.StatusCode != 503 {
			t.Fatalf("hidden failure %s: %v", action, err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := driver.SaveFile(ctx, strings.NewReader("x"), "cancel.txt", ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if _, err := driver.GeneratePresignedUploadURL(context.Background(), name, time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestOneDriveSimpleUpload4MiBBoundaryFolderCacheAnd404(t *testing.T) {
	driver, fixture := newGraphFixture(t)
	ctx := context.Background()

	// 1. 4 MiB + 1 byte must use upload session (Graph simple upload cap is 4 MiB).
	over4MiB := bytes.Repeat([]byte("a"), simpleUploadLimit+1)
	if err := driver.SaveFile(ctx, bytes.NewReader(over4MiB), "nested/over4m.bin", "application/octet-stream"); err != nil {
		t.Fatalf("4MiB+1 SaveFile failed: %v", err)
	}
	fixture.mu.Lock()
	rangesAfterSaveFile := fixture.ranges
	fixture.mu.Unlock()
	if rangesAfterSaveFile != 1 {
		t.Fatalf("expected 1 upload-session range for 4MiB+1 file, got %d", rangesAfterSaveFile)
	}

	// 2. SaveChunk with default 5 MiB chunk size uses upload session and writes 0 temp files.
	fiveMiB := bytes.Repeat([]byte("b"), 5*1024*1024)
	chunkSum := sha256.Sum256(fiveMiB)
	if err := driver.SaveChunk(ctx, "upload-5m", 0, fiveMiB, hex.EncodeToString(chunkSum[:]), "nested/big.bin"); err != nil {
		t.Fatalf("5MiB SaveChunk failed: %v", err)
	}
	if entries, err := os.ReadDir(driver.temp); err != nil || len(entries) != 0 {
		t.Fatalf("SaveChunk should not spool temp files: entries=%v err=%v", entries, err)
	}

	// 3. Subsequent chunk in same upload reuses cached parent folders (no extra folder GET probes).
	fixture.mu.Lock()
	checksBefore := fixture.folderChecks
	fixture.mu.Unlock()
	smallChunk := []byte("tail")
	tailSum := sha256.Sum256(smallChunk)
	if err := driver.SaveChunk(ctx, "upload-5m", 1, smallChunk, hex.EncodeToString(tailSum[:]), "nested/big.bin"); err != nil {
		t.Fatalf("second SaveChunk failed: %v", err)
	}
	fixture.mu.Lock()
	checksAfter := fixture.folderChecks
	fixture.mu.Unlock()
	if checksAfter != checksBefore {
		t.Fatalf("expected cached folder to avoid extra GET checks, before=%d after=%d", checksBefore, checksAfter)
	}

	// 4. External folder deletion invalidates cache and succeeds via retry.
	fixture.mu.Lock()
	fixture.enforceParentOnContent = true
	delete(fixture.folders, "root.with.dots/nested/chunks/upload-5m")
	fixture.mu.Unlock()
	if err := driver.SaveChunk(ctx, "upload-5m", 2, smallChunk, hex.EncodeToString(tailSum[:]), "nested/big.bin"); err != nil {
		t.Fatalf("SaveChunk retry after external folder removal failed: %v", err)
	}

	// 5. Missing file GetFileResponse satisfies errors.Is(err, fs.ErrNotExist).
	if _, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: "nested/does-not-exist.bin"}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("expected fs.ErrNotExist for missing OneDrive object, got %v", err)
	}
}
