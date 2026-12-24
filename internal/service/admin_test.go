package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/storage/local"

	sqlite "filecodebox/internal/sqlitedb"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupAdminTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("failed to open sqlite in-memory db: %v", err)
	}

	err = db.AutoMigrate(
		&model.FileCode{}, &model.ShareManagement{}, &model.PickupReservation{}, &model.Collection{}, &model.CollectionMember{},
		&model.DownloadClaim{},
		&model.UploadChunk{},
		&model.KeyValue{},
		&model.PresignUploadSession{},
		&model.StorageReservation{},
	)
	if err != nil {
		t.Fatalf("failed to auto migrate: %v", err)
	}

	return db
}

func TestAdminConfigAndHotReload(t *testing.T) {
	db := setupAdminTestDB(t)
	cfgMgr := config.NewConfigManager(config.DefaultDynamicConfig())

	// 1. 获取配置
	conf, err := GetAdminConfig(cfgMgr)
	if err != nil {
		t.Fatalf("GetAdminConfig failed: %v", err)
	}
	if conf["admin_token"] != "" {
		t.Errorf("admin_token should be masked, got: %v", conf["admin_token"])
	}
	if _, ok := conf["jwt_secret"]; ok {
		t.Errorf("jwt_secret should be stripped")
	}

	// 2. 更新配置热生效
	patch := map[string]interface{}{
		"name":        "New Box Name",
		"open_upload": 0,
		"admin_token": "NewAdminPass123",
	}
	err = UpdateAdminConfig(db, cfgMgr, patch)
	if err != nil {
		t.Fatalf("UpdateAdminConfig failed: %v", err)
	}

	updated := cfgMgr.Get()
	if updated.Name != "New Box Name" {
		t.Errorf("expected name 'New Box Name', got: %s", updated.Name)
	}
	if updated.OpenUpload != 0 {
		t.Errorf("expected open_upload 0, got: %d", updated.OpenUpload)
	}
	if updated.AdminToken == "NewAdminPass123" || updated.AdminToken == "" {
		t.Errorf("admin_token should be hashed")
	}

	// 3. 验证审计日志记录
	actResult, err := ListAdminActivities(db, 10, "config.update", "", "")
	if err != nil {
		t.Fatalf("ListAdminActivities failed: %v", err)
	}
	if actResult.Total == 0 {
		t.Errorf("expected config.update activity to be recorded")
	}
}

func TestAdminActivityAndPresets(t *testing.T) {
	db := setupAdminTestDB(t)

	// 1. 记录审计日志
	_, err := RecordAdminActivity(db, "file.delete", "file", 1, "test.txt", 1, map[string]interface{}{"code": "XYZ"})
	if err != nil {
		t.Fatalf("RecordAdminActivity failed: %v", err)
	}

	res, err := ListAdminActivities(db, 10, "file.delete", "file", "test")
	if err != nil {
		t.Fatalf("ListAdminActivities failed: %v", err)
	}
	if res.Total != 1 {
		t.Errorf("expected 1 activity, got: %d", res.Total)
	}

	// 2. 预设保存与查询
	preset, err := SaveViewPreset(db, "", "My Preset", map[string]interface{}{"status": "active"})
	if err != nil {
		t.Fatalf("SaveViewPreset failed: %v", err)
	}
	if preset.Name != "My Preset" {
		t.Errorf("expected preset name 'My Preset', got: %s", preset.Name)
	}

	presetList, err := ListViewPresets(db)
	if err != nil {
		t.Fatalf("ListViewPresets failed: %v", err)
	}
	if presetList["total"].(int) != 1 {
		t.Errorf("expected 1 preset, got: %v", presetList["total"])
	}

	// 3. 删除预设
	_, err = DeleteViewPreset(db, preset.ID)
	if err != nil {
		t.Fatalf("DeleteViewPreset failed: %v", err)
	}
	presetListAfter, _ := ListViewPresets(db)
	if presetListAfter["total"].(int) != 0 {
		t.Errorf("expected 0 presets after delete, got: %v", presetListAfter["total"])
	}
}

func TestAdminFileGovernance(t *testing.T) {
	db := setupAdminTestDB(t)
	cfg := *config.DefaultDynamicConfig()
	tmpDir := t.TempDir()
	storageDriver, _ := local.NewDriver(tmpDir, filepath.Join(tmpDir, "temp"))

	now := time.Now().In(CstLocation)
	exp := now.Add(24 * time.Hour)
	fc := model.FileCode{
		Code:         "TEST01",
		Prefix:       "hello",
		Suffix:       ".txt",
		UUIDFileName: "uuid-hello.txt",
		FilePath:     "share/data",
		Size:         100,
		ExpiredAt:    &exp,
		ExpiredCount: 5,
		UsedCount:    1,
		CreatedAt:    now,
	}
	db.Create(&fc)

	// 1. Dashboard 统计聚合
	dash, err := BuildDashboard(db, cfg, now)
	if err != nil {
		t.Fatalf("BuildDashboard failed: %v", err)
	}
	if dash["total_files"].(int64) != 1 {
		t.Errorf("expected total_files 1, got: %v", dash["total_files"])
	}

	// 2. 列表与筛选
	listRes, err := ListFiles(db, 1, 10, "hello", "active", "file", "all", "created_at", "desc")
	if err != nil {
		t.Fatalf("ListFiles failed: %v", err)
	}
	if listRes["total"].(int) != 1 {
		t.Errorf("expected 1 file in list, got: %v", listRes["total"])
	}

	// 3. 详情获取
	detail, err := GetFileDetail(db, fc.ID, cfg)
	if err != nil {
		t.Fatalf("GetFileDetail failed: %v", err)
	}
	if detail["code"] != "TEST01" {
		t.Errorf("expected code TEST01, got: %v", detail["code"])
	}

	// 4. 元数据更新
	note := "Test note"
	tags := []string{"urgent", "docs"}
	meta, err := UpdateFileMetadata(db, fc.ID, &note, tags, true, true)
	if err != nil {
		t.Fatalf("UpdateFileMetadata failed: %v", err)
	}
	if meta.Note != "Test note" || len(meta.Tags) != 2 {
		t.Errorf("metadata mismatch: %+v", meta)
	}

	// 5. 策略动作
	actionRes, err := ApplyFilePolicyAction(db, fc.ID, "extend_7d", nil)
	if err != nil {
		t.Fatalf("ApplyFilePolicyAction failed: %v", err)
	}
	if actionRes["updated_count"].(int) != 1 {
		t.Errorf("expected updated_count 1, got: %v", actionRes["updated_count"])
	}

	// 6. 批量更新
	newCount := 10
	batchRes, err := BatchUpdateFiles(db, []uint{fc.ID}, nil, &newCount, false)
	if err != nil {
		t.Fatalf("BatchUpdateFiles failed: %v", err)
	}
	if batchRes["updated_count"].(int) != 1 {
		t.Errorf("expected batch updated_count 1, got: %v", batchRes["updated_count"])
	}

	// 7. 删除
	err = DeleteFilePhysical(context.Background(), db, storageDriver, fc.ID)
	if err != nil {
		t.Fatalf("DeleteFilePhysical failed: %v", err)
	}
	var count int64
	db.Model(&model.FileCode{}).Count(&count)
	if count != 0 {
		t.Errorf("expected 0 files after delete, got: %d", count)
	}
}

func TestLocalFileShare(t *testing.T) {
	db := setupAdminTestDB(t)
	localDir := t.TempDir()

	// 创建测试本地文件
	subDir := filepath.Join(localDir, "documents")
	_ = os.MkdirAll(subDir, 0755)
	testFilePath := filepath.Join(subDir, "report.pdf")
	_ = os.WriteFile(testFilePath, []byte("Sample PDF Content"), 0644)

	// 1. 列表查看
	listRes, err := ListLocalFiles(localDir, "documents")
	if err != nil {
		t.Fatalf("ListLocalFiles failed: %v", err)
	}
	items := listRes["items"].([]LocalFileItem)
	if len(items) != 1 || items[0].File != "report.pdf" {
		t.Fatalf("expected report.pdf in items, got: %+v", items)
	}

	// 2. 穿透分享
	shareRes, err := ShareLocalFile(db, localDir, "documents/report.pdf", 1, "day", *config.DefaultDynamicConfig())
	if err != nil {
		t.Fatalf("ShareLocalFile failed: %v", err)
	}
	code := shareRes["code"].(string)
	if code == "" {
		t.Fatalf("expected generated share code")
	}

	// 3. 验证 FileCodes 记录
	var fc model.FileCode
	if err := db.Where("code = ?", code).First(&fc).Error; err != nil {
		t.Fatalf("failed to query file_code by code: %v", err)
	}
	if fc.FilePath != LocalRefMarker {
		t.Errorf("expected FilePath == LocalRefMarker, got: %s", fc.FilePath)
	}

	// 4. 删除本地文件
	err = DeleteLocalFile(localDir, "documents/report.pdf")
	if err != nil {
		t.Fatalf("DeleteLocalFile failed: %v", err)
	}
	if _, err := os.Stat(testFilePath); !os.IsNotExist(err) {
		t.Errorf("file should have been deleted")
	}
}

func TestAdminUnicodeTruncation(t *testing.T) {
	db := setupAdminTestDB(t)
	now := time.Now().In(CstLocation)
	exp := now.Add(24 * time.Hour)

	longText := strings.Repeat("中文测😀", 15) // 60 runes, 195 bytes
	fc := model.FileCode{
		Code:         "UTF801",
		Prefix:       "笔记",
		Suffix:       ".txt",
		Text:         &longText,
		Size:         int64(len(longText)),
		ExpiredAt:    &exp,
		ExpiredCount: 5,
		CreatedAt:    now,
	}
	if err := db.Create(&fc).Error; err != nil {
		t.Fatalf("failed to create text file_code: %v", err)
	}

	// 1. UpdateFileMetadata: note & tag truncate by rune without splitting multibyte UTF-8
	longNote := strings.Repeat("备注😀", MaxMetadataNoteLength)
	longTag := strings.Repeat("标签😀", MaxMetadataTagLength)
	meta, err := UpdateFileMetadata(db, fc.ID, &longNote, []string{longTag}, true, true)
	if err != nil {
		t.Fatalf("UpdateFileMetadata failed: %v", err)
	}
	if !utf8.ValidString(meta.Note) {
		t.Fatalf("truncated note is not valid UTF-8")
	}
	if got := utf8.RuneCountInString(meta.Note); got != MaxMetadataNoteLength {
		t.Errorf("expected note rune count %d, got %d", MaxMetadataNoteLength, got)
	}
	if len(meta.Tags) != 1 || !utf8.ValidString(meta.Tags[0]) {
		t.Fatalf("expected 1 valid UTF-8 tag, got %+v", meta.Tags)
	}
	if got := utf8.RuneCountInString(meta.Tags[0]); got != MaxMetadataTagLength {
		t.Errorf("expected tag rune count %d, got %d", MaxMetadataTagLength, got)
	}

	// 2. SaveViewPreset: name truncates by rune without splitting multibyte UTF-8
	longPresetName := strings.Repeat("视图😀", MaxViewPresetNameLength)
	preset, err := SaveViewPreset(db, "", longPresetName, map[string]interface{}{"status": "active"})
	if err != nil {
		t.Fatalf("SaveViewPreset failed: %v", err)
	}
	if !utf8.ValidString(preset.Name) {
		t.Fatalf("truncated preset name is not valid UTF-8")
	}
	if got := utf8.RuneCountInString(preset.Name); got != MaxViewPresetNameLength {
		t.Errorf("expected preset name rune count %d, got %d", MaxViewPresetNameLength, got)
	}

	// 3. PreviewFile: truncates by rune and reports rune counts accurately
	previewTrunc, err := PreviewFile(db, fc.ID, 10)
	if err != nil {
		t.Fatalf("PreviewFile (truncated) failed: %v", err)
	}
	content := previewTrunc["content"].(string)
	if !utf8.ValidString(content) {
		t.Fatalf("truncated preview content is not valid UTF-8: %q", content)
	}
	if got := utf8.RuneCountInString(content); got != 10 {
		t.Errorf("expected preview rune count 10, got %d (%q)", got, content)
	}
	if previewTrunc["length"].(int) != 60 || previewTrunc["preview_length"].(int) != 10 || !previewTrunc["truncated"].(bool) {
		t.Errorf("unexpected truncated preview metadata: %+v", previewTrunc)
	}

	// 4. PreviewFile: when bytes > maxChars (195 > 100) but runes <= maxChars (60 <= 100), should NOT truncate
	previewFull, err := PreviewFile(db, fc.ID, 100)
	if err != nil {
		t.Fatalf("PreviewFile (full) failed: %v", err)
	}
	if previewFull["content"].(string) != longText {
		t.Errorf("expected full multibyte content without truncation")
	}
	if previewFull["length"].(int) != 60 || previewFull["preview_length"].(int) != 60 || previewFull["truncated"].(bool) {
		t.Errorf("unexpected full preview metadata: %+v", previewFull)
	}
}
