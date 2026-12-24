package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"

	"filecodebox/internal/config"
	"filecodebox/internal/storage/local"
)

func TestChunkUploadLifecycle(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	cfg.EnableChunk = 1
	ctx := uploadTestContext(t)

	tempDir := t.TempDir()
	driver, err := local.NewDriver(tempDir+"/uploads", tempDir+"/temp")
	if err != nil {
		t.Fatal(err)
	}

	// 准备 3 个分片的数据
	part0 := bytes.Repeat([]byte("A"), 1024)
	part1 := bytes.Repeat([]byte("B"), 1024)
	part2 := bytes.Repeat([]byte("C"), 512)
	totalData := append(append(append([]byte{}, part0...), part1...), part2...)

	totalHashBytes := sha256.Sum256(totalData)
	totalHash := hex.EncodeToString(totalHashBytes[:])
	fileSize := int64(len(totalData))
	chunkSize := 1024

	// 1. 初始化分片上传
	initRes, err := InitChunkUpload(ctx, db, cfg, "test_file.txt", fileSize, chunkSize, totalHash)
	if err != nil {
		t.Fatalf("InitChunkUpload failed: %v", err)
	}
	if initRes.UploadID == "" || initRes.TotalChunks != 3 {
		t.Fatalf("unexpected init result: %+v", initRes)
	}

	uploadID := initRes.UploadID

	// 2. 相同会话凭证与参数恢复已有会话
	resumeRes, err := InitChunkUpload(ctx, db, cfg, "test_file.txt", fileSize, chunkSize, totalHash)
	if err != nil {
		t.Fatalf("InitChunkUpload resume failed: %v", err)
	}
	if resumeRes.UploadID != uploadID {
		t.Fatalf("expected resumed upload_id %s, got %s", uploadID, resumeRes.UploadID)
	}

	// 3. 上传分片 0
	h0, skipped, err := UploadChunk(ctx, db, cfg, driver, uploadID, 0, bytes.NewReader(part0))
	if err != nil || skipped {
		t.Fatalf("UploadChunk 0 failed: %v, skipped: %v", err, skipped)
	}
	part0Hash := hex.EncodeToString(func() []byte { h := sha256.Sum256(part0); return h[:] }())
	if h0 != part0Hash {
		t.Fatalf("chunk 0 hash mismatch: expected %s, got %s", part0Hash, h0)
	}

	// 4. 重复上传分片 0（应被 skipped）
	_, skippedAgain, err := UploadChunk(ctx, db, cfg, driver, uploadID, 0, bytes.NewReader(part0))
	if err != nil || !skippedAgain {
		t.Fatalf("expected skipped=true for duplicate chunk, got %v", skippedAgain)
	}

	// 5. 查看进度
	st1, err := GetUploadStatus(ctx, db, uploadID)
	if err != nil || len(st1.UploadedChunks) != 1 {
		t.Fatalf("status check 1 failed: %+v", st1)
	}

	// 6. 上传分片 1 和 2
	_, _, err = UploadChunk(ctx, db, cfg, driver, uploadID, 1, bytes.NewReader(part1))
	if err != nil {
		t.Fatalf("UploadChunk 1 failed: %v", err)
	}
	_, _, err = UploadChunk(ctx, db, cfg, driver, uploadID, 2, bytes.NewReader(part2))
	if err != nil {
		t.Fatalf("UploadChunk 2 failed: %v", err)
	}

	// 7. 查看全量就绪进度
	stFull, err := GetUploadStatus(ctx, db, uploadID)
	if err != nil || len(stFull.UploadedChunks) != 3 || stFull.Progress < 99.9 {
		t.Fatalf("expected 100%% progress, got %+v", stFull)
	}

	// 8. 触发分片合并
	code, name, err := CompleteChunkUpload(ctx, db, cfg, driver, uploadID, 2, "count")
	if err != nil {
		t.Fatalf("CompleteChunkUpload failed: %v", err)
	}
	if len(code) != 5 || name != "test_file.txt" {
		t.Fatalf("unexpected complete result: code=%s, name=%s", code, name)
	}

	// 9. 校验 FileCode 记录完整性
	fc, err := GetCodeFileByCode(db, code, true)
	if err != nil {
		t.Fatalf("GetCodeFileByCode failed: %v", err)
	}
	if fc.Size != fileSize || fc.FileHash != totalHash || !fc.IsChunked {
		t.Fatalf("fc metadata mismatch: size=%d, hash=%s, is_chunked=%v", fc.Size, fc.FileHash, fc.IsChunked)
	}

	// 10. 校验物理文件内容
	fullFilePath := tempDir + "/uploads/" + fc.GetRelativePath()
	content, err := os.ReadFile(fullFilePath)
	if err != nil {
		t.Fatalf("read final merged file failed: %v", err)
	}
	if !bytes.Equal(content, totalData) {
		t.Fatal("merged file content does not match original data")
	}
}

func TestCancelUpload(t *testing.T) {
	db := setupTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	cfg.EnableChunk = 1
	ctx := uploadTestContext(t)

	tempDir := t.TempDir()
	driver, err := local.NewDriver(tempDir+"/uploads", tempDir+"/temp")
	if err != nil {
		t.Fatal(err)
	}

	initRes, err := InitChunkUpload(ctx, db, cfg, "cancel_test.txt", 2048, 1024, "mockhash")
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = UploadChunk(ctx, db, cfg, driver, initRes.UploadID, 0, bytes.NewReader(bytes.Repeat([]byte("X"), 1024)))
	if err != nil {
		t.Fatal(err)
	}

	err = CancelUpload(ctx, db, driver, initRes.UploadID)
	if err != nil {
		t.Fatalf("CancelUpload failed: %v", err)
	}

	// 取消结果仍可查询，物理清理状态单独返回。
	status, err := GetUploadStatus(ctx, db, initRes.UploadID)
	if err != nil || status.State != UploadCancelled || status.CleanupPending {
		t.Fatalf("unexpected cancellation result: %+v %v", status, err)
	}
}
