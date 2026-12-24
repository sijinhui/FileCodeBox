package local

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"filecodebox/internal/storage"
)

func TestLocalStorageDriver(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "fcb_storage_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	rootDir := filepath.Join(tmpDir, "uploads")
	tempDir := filepath.Join(tmpDir, "temp")

	driver, err := NewDriver(rootDir, tempDir)
	if err != nil {
		t.Fatalf("NewDriver failed: %v", err)
	}

	ctx := context.Background()
	testContent := []byte("hello world storage test content")
	savePath := "2026/10/08/uuid123/test.txt"

	// 1. 测试 SaveFile
	if err := driver.SaveFile(ctx, bytes.NewReader(testContent), savePath, "text/plain"); err != nil {
		t.Fatalf("SaveFile failed: %v", err)
	}

	// 2. 测试 FileExists
	exists, err := driver.FileExists(ctx, savePath)
	if err != nil || !exists {
		t.Fatalf("FileExists failed: exists=%v, err=%v", exists, err)
	}

	// 3. 测试 GetFileResponse
	storedFile := storage.StoredFile{
		FilePath:     "2026/10/08/uuid123",
		UUIDFileName: "test.txt",
		Prefix:       "test",
		Suffix:       ".txt",
	}
	resp, err := driver.GetFileResponse(ctx, storedFile)
	if err != nil {
		t.Fatalf("GetFileResponse failed: %v", err)
	}
	defer resp.Close()
	if resp.ContentSize != int64(len(testContent)) {
		t.Fatalf("expected size %d, got %d", len(testContent), resp.ContentSize)
	}

	// 4. 测试分片上传与合并
	uploadID := "session_999"
	chunk0 := []byte("chunk_part_0_data_start")
	chunk1 := []byte("chunk_part_1_data_end")
	hash0 := sha256.Sum256(chunk0)
	hash1 := sha256.Sum256(chunk1)
	hash0Hex := hex.EncodeToString(hash0[:])
	hash1Hex := hex.EncodeToString(hash1[:])

	if err := driver.SaveChunk(ctx, uploadID, 0, chunk0, hash0Hex, ""); err != nil {
		t.Fatalf("SaveChunk 0 failed: %v", err)
	}
	if err := driver.SaveChunk(ctx, uploadID, 1, chunk1, hash1Hex, ""); err != nil {
		t.Fatalf("SaveChunk 1 failed: %v", err)
	}

	chunkRecords := map[int]string{
		0: hash0Hex,
		1: hash1Hex,
	}
	mergedSavePath := "2026/10/08/uuid123/merged.bin"
	finalPath, wholeHash, err := driver.MergeChunks(ctx, uploadID, 2, len(chunk0), mergedSavePath, chunkRecords)
	if err != nil {
		t.Fatalf("MergeChunks failed: %v", err)
	}
	if finalPath == "" || wholeHash == "" {
		t.Fatal("empty finalPath or wholeHash")
	}

	expectedWhole := append(chunk0, chunk1...)
	expectedWholeHash := sha256.Sum256(expectedWhole)
	if wholeHash != hex.EncodeToString(expectedWholeHash[:]) {
		t.Fatalf("wholeHash mismatch: got %s, expected %s", wholeHash, hex.EncodeToString(expectedWholeHash[:]))
	}

	// 5. 测试 DeleteFile
	if err := driver.DeleteFile(ctx, storedFile); err != nil {
		t.Fatalf("DeleteFile failed: %v", err)
	}
	existsAfterDelete, _ := driver.FileExists(ctx, savePath)
	if existsAfterDelete {
		t.Fatal("file still exists after DeleteFile")
	}
}

func TestStageChunkKeepsConfirmedBytesUntilCommit(t *testing.T) {
	d, err := NewDriver(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := d.SaveChunk(ctx, "x", 0, []byte("old"), "", ""); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		dir := d.getChunkDir("x")
		b, err := os.ReadFile(filepath.Join(dir, d.chunkName(0)))
		if err != nil || string(b) != want {
			t.Fatal(string(b), err)
		}
		if list, err := os.ReadDir(dir); err != nil || len(list) != 1 {
			t.Fatal("staged file leaked", list, err)
		}
	}
	pending, err := d.StageChunk(ctx, "x", 0, bytes.NewBufferString("discard"), "")
	if err != nil {
		t.Fatal(err)
	}
	pending.Close()
	check("old")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.StageChunk(cancelled, "x", 0, bytes.NewBufferString("cancelled"), ""); err == nil {
		t.Fatal("cancellation ignored")
	}
	check("old")
	pending, err = d.StageChunk(ctx, "x", 0, bytes.NewBufferString("new"), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := pending.Commit(); err != nil {
		t.Fatal(err)
	}
	pending.Close()
	check("new")
}
