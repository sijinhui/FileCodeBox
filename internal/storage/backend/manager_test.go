package backend_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
	"filecodebox/internal/storage/backend"
)

func TestBackendSwitchKeepsFilesAndSessionsAcrossRestart(t *testing.T) {
	root := t.TempDir()
	static := config.DefaultStaticConfig()
	static.Storage.Local.RootPath = filepath.Join(root, "uploads")
	static.Storage.Local.TempPath = filepath.Join(root, "temp")
	static.Storage.Local.DataRoot = root
	db, err := repository.InitDB(filepath.Join(root, "database.db"))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	cfg := config.DefaultDynamicConfig()
	cfg.EnableChunk, cfg.AdminToken, cfg.JWTSecret = 1, "unused-admin-marker", "unused-jwt-marker"
	configMgr := config.NewConfigManager(cfg)
	manager, err := backend.NewManager(db, configMgr, static, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	ctx := service.WithUploadCredential(context.Background(), fmt.Sprintf("v2.%d.%s", time.Now().UnixMilli(), strings.Repeat("a", 64)))
	oldID := configMgr.Get().StorageID
	code, _, err := service.CreateFileShare(ctx, db, configMgr.Get(), manager, "old.txt", strings.NewReader("old"), 3, "text/plain", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	oldCodes := []string{code}
	proxyCtx := service.WithUploadCredential(context.Background(), fmt.Sprintf("v2.%d.%s", time.Now().UnixMilli(), strings.Repeat("b", 64)))
	proxy, err := service.InitPresignUpload(proxyCtx, db, configMgr.Get(), manager, "proxy.txt", 5, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := service.InitChunkUpload(ctx, db, configMgr.Get(), "chunk.txt", 6, 4, "old-fingerprint")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.UploadChunk(ctx, db, configMgr.Get(), manager, chunk.UploadID, 0, strings.NewReader("abcd")); err != nil {
		t.Fatal(err)
	}
	var lock sync.Mutex
	objects := map[string][]byte{}
	dav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		switch r.Method {
		case "HEAD", "MKCOL":
			w.WriteHeader(200)
		case "PUT":
			objects[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(201)
		case "GET":
			body, ok := objects[r.URL.Path]
			if !ok {
				w.WriteHeader(404)
				return
			}
			_, _ = w.Write(body)
		case "DELETE":
			delete(objects, r.URL.Path)
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	defer dav.Close()
	if err := service.UpdateAdminConfig(db, configMgr, map[string]interface{}{"file_storage": "webdav", "webdav_url": dav.URL, "storage_path": "next/prefix"}); err != nil {
		t.Fatal(err)
	}
	if configMgr.Get().StorageID == oldID {
		t.Fatal("backend did not change")
	}
	newCode, _, err := service.CreateFileShare(ctx, db, configMgr.Get(), manager, "new.txt", strings.NewReader("new"), 3, "text/plain", 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	lock.Lock()
	writes := len(objects)
	lock.Unlock()
	if writes != 1 {
		t.Fatal("new upload did not use WebDAV")
	}
	session, err := service.GetValidPresignSession(proxyCtx, db, proxy.UploadID, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	proxyCode, err := service.CommitProxyUpload(proxyCtx, db, configMgr.Get(), manager, session, strings.NewReader("proxy"), 5, "text/plain")
	if err != nil {
		t.Fatal(err)
	}
	oldCodes = append(oldCodes, proxyCode)
	if _, _, err := service.UploadChunk(ctx, db, configMgr.Get(), manager, chunk.UploadID, 1, strings.NewReader("ef")); err != nil {
		t.Fatal(err)
	}
	chunkCode, _, err := service.CompleteChunkUpload(ctx, db, configMgr.Get(), manager, chunk.UploadID, 1, "day")
	if err != nil {
		t.Fatal(err)
	}
	oldCodes = append(oldCodes, chunkCode)
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := repository.LoadDynamicConfig(db)
	if err != nil {
		t.Fatal(err)
	}
	configMgr = config.NewConfigManager(reloaded)
	manager, err = backend.NewManager(db, configMgr, static, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i, code := range append(oldCodes, newCode) {
		file, err := service.GetCodeFileByCode(db, code, false)
		if err != nil {
			t.Fatal(err)
		}
		if i < 3 && file.StorageID != oldID {
			t.Fatal("old upload lost original backend")
		}
		download, err := service.OpenDownload(ctx, manager, file, "")
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(download.Stream)
		_ = download.Close()
		if err != nil || string(body) != []string{"old", "proxy", "abcdef", "new"}[i] {
			t.Fatalf("restart download %d: %q %v", i, body, err)
		}
	}
	var snapshots []model.StorageBackend
	if err := db.Find(&snapshots).Error; err != nil {
		t.Fatal(err)
	}
	for _, snapshot := range snapshots {
		if strings.Contains(snapshot.Config, "admin_token") || strings.Contains(snapshot.Config, "jwt_secret") {
			t.Fatal("backend snapshot contains unrelated credentials")
		}
	}
	// 候选驱动可以构建，但设置写入失败时不能发布。
	before := configMgr.Get()
	if err := db.Exec(`CREATE TRIGGER reject_settings BEFORE UPDATE ON key_values WHEN NEW.key = 'settings' BEGIN SELECT RAISE(FAIL, 'injected write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.UpdateAdminConfig(db, configMgr, map[string]interface{}{"file_storage": "local"}); err == nil {
		t.Fatal("configuration failure hidden")
	}
	if configMgr.Get().StorageID != before.StorageID {
		t.Fatal("failed update changed active backend")
	}
	if err := service.UpdateAdminConfig(db, configMgr, map[string]interface{}{"file_storage": "unknown"}); err == nil {
		t.Fatal("unknown backend accepted")
	}
}
