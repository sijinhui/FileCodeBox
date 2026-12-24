package webdav

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
	"filecodebox/internal/transfer"
)

func TestProxyDownloadUsesTransferDeadlineAndCancelsStalledBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		if strings.HasSuffix(r.URL.Path, "slow") {
			select {
			case <-time.After(90 * time.Millisecond):
				_, _ = io.WriteString(w, "slow but valid")
			case <-r.Context().Done():
			}
		} else {
			<-r.Context().Done()
		}
	}))
	defer server.Close()
	cfg := config.DefaultDynamicConfig()
	cfg.WebDAVURL = server.URL
	driver, err := NewDriver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	driver.httpClient.Timeout = 30 * time.Millisecond
	tx := transfer.New(context.Background(), time.Second, 300*time.Millisecond)
	defer tx.Close()
	file, err := driver.GetFileResponse(tx.Context, storage.StoredFile{UUIDFileName: "slow"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(file.Stream)
	file.Close()
	if err != nil || string(body) != "slow but valid" {
		t.Fatalf("legacy HTTP client truncated transfer: %q %v", body, err)
	}
	stalled := transfer.New(context.Background(), time.Second, 70*time.Millisecond)
	defer stalled.Close()
	file, err = driver.GetFileResponse(stalled.Context, storage.StoredFile{UUIDFileName: "stalled"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(file.Stream)
	file.Close()
	if err == nil || !errors.Is(context.Cause(stalled.Context), transfer.ErrIdle) {
		t.Fatalf("stalled upstream did not cancel: %v", err)
	}
}

func TestWebDAVHTTPFileAndChunkLifecycle(t *testing.T) {
	var lock sync.Mutex
	objects := map[string][]byte{}
	directories := map[string]bool{"/dav/": true}
	denyDelete := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, _ := r.BasicAuth()
		if user != "fixture" || password != "fixture-password" {
			t.Error("missing WebDAV Basic authentication")
			w.WriteHeader(401)
			return
		}
		switch r.Method {
		case "HEAD":
			lock.Lock()
			_, exists := objects[r.URL.Path]
			exists = exists || directories[r.URL.Path]
			lock.Unlock()
			if !exists {
				w.WriteHeader(404)
			}
		case "MKCOL":
			lock.Lock()
			directories[r.URL.Path] = true
			lock.Unlock()
			w.WriteHeader(201)
		case "PUT":
			// Streaming PUT needs concurrent GETs for subsequent source parts.
			// Only protect the object map, never a network body read or write.
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			lock.Lock()
			objects[r.URL.Path] = body
			lock.Unlock()
			w.WriteHeader(201)
		case "GET":
			lock.Lock()
			body, ok := objects[r.URL.Path]
			lock.Unlock()
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(body)
		case "DELETE":
			lock.Lock()
			if denyDelete {
				lock.Unlock()
				w.WriteHeader(503)
				return
			}
			for name := range objects {
				if name == r.URL.Path || strings.HasPrefix(name, strings.TrimSuffix(r.URL.Path, "/")+"/") {
					delete(objects, name)
				}
			}
			lock.Unlock()
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected WebDAV request %s %s", r.Method, r.URL)
			w.WriteHeader(405)
		}
	}))
	defer server.Close()
	cfg := config.DefaultDynamicConfig()
	cfg.WebDAVURL, cfg.WebDAVUsername, cfg.WebDAVPassword = server.URL+"/dav", "fixture", "fixture-password"
	driver, err := NewDriver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	name := "nested/中文 file.txt"
	if err := driver.SaveFile(ctx, strings.NewReader("hello"), name, "text/plain"); err != nil {
		t.Fatal(err)
	}
	object, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: name})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(object.Stream)
	_ = object.Close()
	if err != nil || string(body) != "hello" {
		t.Fatalf("WebDAV data changed: %q %v", body, err)
	}
	if err := driver.DeleteFile(ctx, storage.StoredFile{UUIDFileName: name}); err != nil {
		t.Fatal(err)
	}
	records := map[int]string{}
	for i, part := range []string{"abcd", "ef"} {
		hash := sha256.Sum256([]byte(part))
		records[i] = hex.EncodeToString(hash[:])
		if err := driver.SaveChunk(ctx, "webdav-upload", i, []byte(part), records[i], name); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := driver.MergeChunks(ctx, "webdav-upload", 2, 4, name, records); err != nil {
		t.Fatal(err)
	}
	lock.Lock()
	merged := string(objects["/dav/"+name])
	denyDelete = true
	lock.Unlock()
	if merged != "abcdef" {
		t.Fatal("WebDAV streaming merge changed data")
	}
	var httpError *storage.HTTPError
	if err := driver.CleanChunks(ctx, "webdav-upload", name); !errors.As(err, &httpError) || httpError.StatusCode != 503 {
		t.Fatalf("hidden failed collection delete: %v", err)
	}
	lock.Lock()
	denyDelete = false
	lock.Unlock()
	if err := driver.CleanChunks(ctx, "webdav-upload", name); err != nil {
		t.Fatal(err)
	}
	lock.Lock()
	defer lock.Unlock()
	if len(objects) != 1 || string(objects["/dav/"+name]) != "abcdef" {
		t.Fatal("cleanup removed final object or retained chunks")
	}
}

func TestWebDAVUploadAndMergeBypass60sCutoffCacheMkdirAndTrailingSlashDelete(t *testing.T) {
	var lock sync.Mutex
	objects := map[string][]byte{}
	directories := map[string]bool{"/dav/": true}
	headCount := 0
	var deletedPaths []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "HEAD":
			lock.Lock()
			headCount++
			_, exists := objects[r.URL.Path]
			exists = exists || directories[r.URL.Path]
			lock.Unlock()
			if !exists {
				w.WriteHeader(404)
			}
		case "MKCOL":
			lock.Lock()
			directories[r.URL.Path] = true
			lock.Unlock()
			w.WriteHeader(201)
		case "PUT":
			// Simulate slow upload/merge exceeding driver.httpClient.Timeout (30ms).
			time.Sleep(80 * time.Millisecond)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			lock.Lock()
			objects[r.URL.Path] = body
			lock.Unlock()
			w.WriteHeader(201)
		case "GET":
			time.Sleep(50 * time.Millisecond)
			lock.Lock()
			body, ok := objects[r.URL.Path]
			lock.Unlock()
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(body)
		case "DELETE":
			lock.Lock()
			deletedPaths = append(deletedPaths, r.URL.Path)
			// Enforce RFC 4918 trailing slash on collection deletes.
			if directories[r.URL.Path+"/"] && !strings.HasSuffix(r.URL.Path, "/") {
				lock.Unlock()
				w.WriteHeader(409)
				return
			}
			delete(directories, r.URL.Path)
			for k := range objects {
				if k == r.URL.Path || strings.HasPrefix(k, strings.TrimSuffix(r.URL.Path, "/")+"/") {
					delete(objects, k)
				}
			}
			lock.Unlock()
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	defer server.Close()

	cfg := config.DefaultDynamicConfig()
	cfg.WebDAVURL = server.URL + "/dav"
	driver, err := NewDriver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	driver.httpClient.Timeout = 30 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Slow SaveFile PUT exceeds 30ms httpClient.Timeout without truncation.
	if err := driver.SaveFile(ctx, strings.NewReader("slow-put"), "dir/sub/file.bin", "application/octet-stream"); err != nil {
		t.Fatalf("SaveFile PUT was cut off by httpClient.Timeout: %v", err)
	}

	// 2. Repeated SaveChunk in same upload caches mkdirP (0 extra HEADs on chunk 1).
	records := map[int]string{}
	for i, part := range []string{"abcd", "ef"} {
		sum := sha256.Sum256([]byte(part))
		records[i] = hex.EncodeToString(sum[:])
		if i == 1 {
			lock.Lock()
			before := headCount
			lock.Unlock()
			if err := driver.SaveChunk(ctx, "dav-cache-1", i, []byte(part), records[i], "dir/sub/merged.bin"); err != nil {
				t.Fatal(err)
			}
			lock.Lock()
			after := headCount
			lock.Unlock()
			if after != before {
				t.Fatalf("expected mkdirP cache hit on second chunk, HEADs before=%d after=%d", before, after)
			}
		} else {
			if err := driver.SaveChunk(ctx, "dav-cache-1", i, []byte(part), records[i], "dir/sub/merged.bin"); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 3. Slow MergeChunks (both GET and PUT exceed 30ms httpClient.Timeout) succeeds.
	if _, _, err := driver.MergeChunks(ctx, "dav-cache-1", 2, 4, "dir/sub/merged.bin", records); err != nil {
		t.Fatalf("MergeChunks was cut off by httpClient.Timeout: %v", err)
	}

	// 4. CleanChunks sends DELETE with trailing slash for RFC 4918 compliance.
	if err := driver.CleanChunks(ctx, "dav-cache-1", "dir/sub/merged.bin"); err != nil {
		t.Fatalf("CleanChunks failed (missing trailing slash?): %v", err)
	}
	lock.Lock()
	defer lock.Unlock()
	if len(deletedPaths) == 0 || !strings.HasSuffix(deletedPaths[len(deletedPaths)-1], "/chunks/dav-cache-1/") {
		t.Fatalf("expected trailing slash on collection DELETE, got %v", deletedPaths)
	}
}
