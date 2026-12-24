package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage/local"
)

func TestPresignProxyUploadLifecycle(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := uploadTestContext(t)

	tempDir := t.TempDir()
	driver, err := local.NewDriver(tempDir+"/uploads", tempDir+"/temp")
	if err != nil {
		t.Fatal(err)
	}

	testData := []byte("%PDF-1.7\nPresign proxy upload test content")
	fileSize := int64(len(testData))

	// 1. 初始化后按服务端协商的代理模式上传。
	initRes, err := InitPresignUpload(ctx, db, cfg, driver, "proxy_doc.pdf", fileSize, 2, "day")
	if err != nil {
		t.Fatalf("InitPresignUpload failed: %v", err)
	}
	if initRes.Mode != "proxy" || initRes.UploadID == "" || initRes.ProxyUploadURL == "" {
		t.Fatalf("unexpected init response: %+v", initRes)
	}

	uploadID := initRes.UploadID

	// 2. 查询会话状态
	st, err := GetPresignStatus(ctx, db, uploadID)
	if err != nil || st.Mode != "proxy" || st.IsExpired {
		t.Fatalf("unexpected status: %+v", st)
	}

	// 3. 校验会话
	session, err := GetValidPresignSession(ctx, db, uploadID, "proxy")
	if err != nil {
		t.Fatalf("GetValidPresignSession failed: %v", err)
	}

	// 4. 提交代理上传
	code, err := CommitProxyUpload(ctx, db, cfg, driver, session, bytes.NewReader(testData), fileSize, "application/pdf")
	if err != nil {
		t.Fatalf("CommitProxyUpload failed: %v", err)
	}
	if len(code) != 5 {
		t.Fatalf("expected 5-char code, got %s", code)
	}

	// 5. 校验 FileCode 记录生成
	fc, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatalf("GetCodeFileByCode failed: %v", err)
	}
	if fc.Size != fileSize || fc.UUIDFileName != "proxy_doc.pdf" {
		t.Fatalf("unexpected fc: %+v", fc)
	}

	// 6. 校验物理文件内容
	fullPath := tempDir + "/uploads/" + fc.GetRelativePath()
	content, err := os.ReadFile(fullPath)
	if err != nil || !bytes.Equal(content, testData) {
		t.Fatalf("physical file content mismatch, err: %v", err)
	}

	// 7. 元数据清理后仍能查询原发布结果。
	status, err := GetPresignStatus(ctx, db, uploadID)
	if err != nil || status.State != UploadReady || status.Code != code || status.ExpiredAt == nil {
		t.Fatalf("missing durable result: %+v %v", status, err)
	}
}

func TestPresignCancelUpload(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := uploadTestContext(t)

	tempDir := t.TempDir()
	driver, err := local.NewDriver(tempDir+"/uploads", tempDir+"/temp")
	if err != nil {
		t.Fatal(err)
	}

	initRes, err := InitPresignUpload(ctx, db, cfg, driver, "to_cancel.txt", 100, 1, "day")
	if err != nil {
		t.Fatal(err)
	}

	err = CancelPresignUpload(ctx, db, driver, initRes.UploadID)
	if err != nil {
		t.Fatalf("CancelPresignUpload failed: %v", err)
	}

	status, err := GetPresignStatus(ctx, db, initRes.UploadID)
	if err != nil || status.State != UploadCancelled || status.CleanupPending {
		t.Fatalf("missing cancellation result: %+v %v", status, err)
	}
}

func TestPresignLegacyDirectCannotBeAdopted(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	ctx := uploadTestContext(t)

	tempDir := t.TempDir()
	driver, err := local.NewDriver(tempDir+"/uploads", tempDir+"/temp")
	if err != nil {
		t.Fatal(err)
	}

	uploadID := "mockdirect12345"
	savePath := "share/data/2026/10/08/mockdirect12345/direct.txt"
	fullPath := tempDir + "/uploads/" + savePath
	_ = os.MkdirAll(filepath.Dir(fullPath), 0755)
	_ = os.WriteFile(fullPath, []byte("Direct S3 content"), 0644)

	session := model.PresignUploadSession{
		UploadID:    uploadID,
		FileName:    "direct.txt",
		FileSize:    17,
		SavePath:    savePath,
		Mode:        "direct",
		ExpireValue: 1,
		ExpireStyle: "day",
		ExpiresAt:   time.Now().Add(15 * time.Minute),
	}
	_ = db.Create(&session).Error

	// Existing bytes and an upload ID cannot establish ownership after upgrade.
	if _, err := ConfirmDirectUpload(ctx, db, cfg, driver, &session); !errors.Is(err, ErrUploadCredential) {
		t.Fatalf("unowned legacy upload was published: %v", err)
	}
	if err := CancelPresignUpload(ctx, db, driver, uploadID); !errors.Is(err, ErrUploadCredential) {
		t.Fatalf("legacy upload was publicly cancelled: %v", err)
	}
	if err := CleanupPresignUpload(ctx, db, driver, uploadID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fullPath); err != nil {
		t.Fatal("legacy object removed before its deadline")
	}
	if err := db.Model(&session).Update("expires_at", time.Now().UTC().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if err := CleanupPresignUpload(ctx, db, driver, uploadID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fullPath); !os.IsNotExist(err) {
		t.Fatalf("expired legacy object not cleaned: %v", err)
	}
}
