package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"gorm.io/gorm"
)

func textContent(value *string) interface{} {
	if value == nil {
		return nil
	}
	return *value
}

func parseSysStartMillis(raw string, fallback time.Time) int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		var unquoted string
		if strings.HasPrefix(trimmed, `"`) && json.Unmarshal([]byte(trimmed), &unquoted) == nil {
			trimmed = strings.TrimSpace(unquoted)
		}
		if num, err := strconv.ParseInt(trimmed, 10, 64); err == nil && num > 0 {
			if num < 1_000_000_000_000 {
				return num * 1000
			}
			return num
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
			if parsed, err := time.Parse(layout, trimmed); err == nil {
				return parsed.UTC().UnixMilli()
			}
		}
	}
	return fallback.UTC().UnixMilli()
}

// 规则与 BuildFileStatusInsights 一致。中间列只在 SQLite 中计算，列表投影不加载完整文本正文。
const adminFileListProjection = `id, code, prefix, suffix, uuid_file_name, file_path, size,
	CASE WHEN text IS NULL THEN NULL ELSE '' END AS text,
	expired_at, revoked_at, expired_count, used_count, created_at, file_hash, is_chunked, upload_id,
	collection_id, delivery_id, storage_id, public_note, hash_source`

func adminFileQuery(db *gorm.DB, now time.Time) *gorm.DB {
	flags := db.Model(&model.FileCode{}).Select(`id, code, prefix, suffix, uuid_file_name, file_path, size, text,
		expired_at, revoked_at, expired_count, used_count, created_at, file_hash, is_chunked, upload_id,
		collection_id, delivery_id, storage_id, public_note, hash_source,
		(revoked_at IS NOT NULL OR expired_count = 0 OR (expired_at IS NOT NULL AND expired_at <= @now)) AS f_expired,
		(expired_count = 0) AS f_exhausted,
		(text IS NULL AND COALESCE(file_path, '') = '' AND COALESCE(uuid_file_name, '') = '') AS f_storage_issue,
		(expired_at IS NOT NULL AND expired_at >= @soon_min AND expired_at < @soon_max) AS f_soon,
		(expired_at IS NULL AND expired_count < 0) AS f_permanent`,
		sql.Named("now", now.UTC()), sql.Named("soon_min", now.Add(time.Second).UTC()),
		sql.Named("soon_max", now.Add(86401*time.Second).UTC()))
	severity := db.Table("(?) AS flags", flags).Select(`flags.*,
		(f_expired OR f_exhausted OR f_storage_issue) AS f_danger,
		(NOT (f_expired OR f_exhausted OR f_storage_issue) AND f_soon) AS f_warning`)
	return db.Table("(?) AS files", severity)
}

type adminFileTotals struct {
	TotalFiles, ExpiredCount, TextCount, ChunkedCount int
	HealthDangerCount, HealthWarningCount             int
	ExpiringSoonCount, StorageIssueCount              int
	NeverRetrievedCount, PermanentCount               int
	StorageUsed, UsedCount                            int64
	TodayCount, YesterdayCount                        int64
	TodaySize, YesterdaySize                          int64
}

func loadAdminFileTotals(db *gorm.DB, now time.Time) (*adminFileTotals, error) {
	today := now.In(CstLocation)
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, CstLocation).UTC()
	var result adminFileTotals
	err := adminFileQuery(db, now).Select(`COUNT(*) AS total_files,
		COALESCE(SUM(f_expired), 0) AS expired_count,
		COALESCE(SUM(text IS NOT NULL), 0) AS text_count,
		COALESCE(SUM(is_chunked = 1), 0) AS chunked_count,
		COALESCE(SUM(f_danger), 0) AS health_danger_count,
		COALESCE(SUM(f_warning), 0) AS health_warning_count,
		COALESCE(SUM(f_soon), 0) AS expiring_soon_count,
		COALESCE(SUM(f_storage_issue), 0) AS storage_issue_count,
		COALESCE(SUM(used_count = 0), 0) AS never_retrieved_count,
		COALESCE(SUM(f_permanent AND NOT f_danger AND NOT f_warning), 0) AS permanent_count,
		COALESCE(SUM(CASE WHEN COALESCE(file_path, '') != @local_ref THEN size ELSE 0 END), 0) AS storage_used,
		COALESCE(SUM(used_count), 0) AS used_count,
		COALESCE(SUM(created_at >= @today), 0) AS today_count,
		COALESCE(SUM(created_at >= @yesterday AND created_at < @today), 0) AS yesterday_count,
		COALESCE(SUM(CASE WHEN created_at >= @today AND COALESCE(file_path, '') != @local_ref THEN size ELSE 0 END), 0) AS today_size,
		COALESCE(SUM(CASE WHEN created_at >= @yesterday AND created_at < @today AND COALESCE(file_path, '') != @local_ref THEN size ELSE 0 END), 0) AS yesterday_size`,
		sql.Named("local_ref", LocalRefMarker), sql.Named("today", today), sql.Named("yesterday", today.AddDate(0, 0, -1))).Scan(&result).Error
	return &result, err
}

func (t *adminFileTotals) health() map[string]int {
	return map[string]int{
		"health_attention_count": t.HealthDangerCount + t.HealthWarningCount,
		"health_danger_count":    t.HealthDangerCount, "health_warning_count": t.HealthWarningCount,
		"expiring_soon_count": t.ExpiringSoonCount, "storage_issue_count": t.StorageIssueCount,
		"never_retrieved_count": t.NeverRetrievedCount,
		"healthy_count":         t.TotalFiles - t.HealthDangerCount - t.HealthWarningCount,
		"permanent_count":       t.PermanentCount,
	}
}

func (t *adminFileTotals) summary() map[string]interface{} {
	result := map[string]interface{}{
		"total_files": t.TotalFiles, "active_count": t.TotalFiles - t.ExpiredCount,
		"expired_count": t.ExpiredCount, "text_count": t.TextCount, "file_count": t.TotalFiles - t.TextCount,
		"chunked_count": t.ChunkedCount, "storage_used": t.StorageUsed, "used_count": t.UsedCount,
	}
	for key, value := range t.health() {
		result[key] = value
	}
	return result
}

func filterAdminFiles(query *gorm.DB, keyword, status, fileType, health string) *gorm.DB {
	switch status {
	case "active":
		query = query.Where("NOT f_expired")
	case "expired":
		query = query.Where("f_expired")
	}
	switch fileType {
	case "text":
		query = query.Where("text IS NOT NULL")
	case "file":
		query = query.Where("text IS NULL")
	case "chunked":
		query = query.Where("is_chunked = 1")
	}
	conditions := map[string]string{
		"attention": "(f_danger OR f_warning)", "danger": "f_danger", "warning": "f_warning",
		"expired": "(f_expired OR f_exhausted)", "expiring_soon": "f_soon", "storage_issue": "f_storage_issue",
		"never_retrieved": "used_count = 0", "healthy": "(NOT f_danger AND NOT f_warning)",
		"permanent": "(f_permanent AND NOT f_danger AND NOT f_warning)",
	}
	if condition := conditions[health]; condition != "" {
		query = query.Where(condition)
	}
	if keyword != "" {
		// instr 按字面值搜索，不把 % / _ 当作 LIKE 通配符。
		query = query.Where(`instr(fcb_lower(code), @keyword) > 0 OR
			instr(fcb_lower(COALESCE(prefix, '') || COALESCE(suffix, '')), @keyword) > 0 OR
			instr(fcb_lower(file_hash), @keyword) > 0 OR instr(fcb_lower(text), @keyword) > 0`,
			sql.Named("keyword", strings.ToLower(keyword)))
	}
	return query
}

// ListFiles 在数据库过滤、计数、排序和分页；内存只保留当前页。
func ListFiles(db *gorm.DB, page, size int, keyword, status, fileType, health, sortBy, sortOrder string, deliveryIDs ...uint) (map[string]interface{}, error) {
	page = max(page, 1)
	if size < 1 {
		size = 10
	}
	size = min(size, 100)
	now := time.Now().UTC()
	var total int64
	var totals *adminFileTotals
	var files []model.FileCode
	// 汇总、总数与当前页使用同一读取快照。
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		totals, err = loadAdminFileTotals(tx, now)
		if err != nil {
			return err
		}
		query := filterAdminFiles(adminFileQuery(tx, now), keyword, status, fileType, health)
		if len(deliveryIDs) > 0 {
			query = query.Where("delivery_id = ?", deliveryIDs[0])
		}
		if err := query.Session(&gorm.Session{}).Count(&total).Error; err != nil {
			return err
		}
		columns := map[string]string{"expired_at": "expired_at", "expiredat": "expired_at", "name": "COALESCE(prefix, '') || COALESCE(suffix, '')",
			"size": "size", "used_count": "used_count", "usedcount": "used_count", "code": "code"}
		column := columns[strings.ToLower(strings.ReplaceAll(sortBy, "-", "_"))]
		if column == "" {
			column = "created_at"
		}
		direction := " DESC"
		if strings.EqualFold(sortOrder, "asc") {
			direction = " ASC"
		}
		// 避免 page * size 整数溢出；空页无需读取任何正文。
		if total == 0 || int64(page-1) > (total-1)/int64(size) {
			return nil
		}
		return query.Select(adminFileListProjection).Order(column + direction).Order("id" + direction).Limit(size).Offset((page - 1) * size).Find(&files).Error
	})
	if err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(files))
	for i := range files {
		items = append(items, BuildAdminFileItem(&files[i], now))
	}
	return map[string]interface{}{"page": page, "size": size, "data": items, "total": int(total), "summary": totals.summary(), "count_unit": "file_records", "includes_collection_members": true}, nil
}

// BuildDashboard 聚合查询不将全部分享（含正文）传回 Go。
func BuildDashboard(db *gorm.DB, cfg config.DynamicConfig, serverStartTime time.Time) (map[string]interface{}, error) {
	now := time.Now().UTC()
	var totals *adminFileTotals
	var suffixRows []SuffixCount
	var recent []model.FileCode
	var start model.KeyValue
	var activities *AdminActivityListResult
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		if totals, err = loadAdminFileTotals(tx, now); err != nil {
			return err
		}
		if err := tx.Model(&model.FileCode{}).Where("text IS NULL").Select("suffix, COUNT(*) AS count").
			Group("suffix").Order("count DESC, suffix ASC").Limit(8).Scan(&suffixRows).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.FileCode{}).Select(`id, code, prefix, suffix, size, expired_at, revoked_at, expired_count, used_count, created_at,
			CASE WHEN text IS NULL THEN NULL ELSE '' END AS text`).Order("created_at DESC, id DESC").Limit(8).Find(&recent).Error; err != nil {
			return err
		}
		if err := tx.Where("key = ?", "sys_start").Take(&start).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		activities, err = ListAdminActivities(tx, 8, "", "", "")
		return err
	})
	if err != nil {
		return nil, err
	}
	topSuffixes := make([]map[string]interface{}, 0, len(suffixRows))
	for _, row := range suffixRows {
		suffix := row.Suffix
		if suffix == "" {
			suffix = "file"
		}
		topSuffixes = append(topSuffixes, map[string]interface{}{"suffix": suffix, "count": row.Count})
	}
	recentFiles := make([]map[string]interface{}, 0, len(recent))
	for _, file := range recent {
		var expires interface{}
		if file.ExpiredAt != nil {
			expires = file.ExpiredAt.In(CstLocation).Format("2006-01-02 15:04:05")
		}
		recentFiles = append(recentFiles, map[string]interface{}{
			"id": file.ID, "code": file.Code, "name": file.Prefix + file.Suffix, "suffix": file.Suffix,
			"size": file.Size, "text": file.Text != nil, "expired_at": expires, "expired_count": file.ExpiredCount,
			"used_count": file.UsedCount, "created_at": file.CreatedAt.In(CstLocation).Format("2006-01-02 15:04:05"),
			"is_expired": file.IsExpired(now),
		})
	}
	uptime := parseSysStartMillis(start.Value, serverStartTime)
	result := map[string]interface{}{
		"total_files": int64(totals.TotalFiles), "storage_used": fmt.Sprint(totals.StorageUsed), "sys_uptime": uptime,
		"yesterday_count": totals.YesterdayCount, "yesterday_size": fmt.Sprint(totals.YesterdaySize),
		"today_count": totals.TodayCount, "today_size": fmt.Sprint(totals.TodaySize),
		"active_count": int64(totals.TotalFiles - totals.ExpiredCount), "expired_count": int64(totals.ExpiredCount),
		"text_count": int64(totals.TextCount), "file_count": int64(totals.TotalFiles - totals.TextCount),
		"chunked_count": int64(totals.ChunkedCount), "used_count": totals.UsedCount,
		"storage_backend": cfg.FileStorage, "upload_size_limit": cfg.UploadSize, "open_upload": cfg.OpenUpload,
		"enable_chunk": cfg.EnableChunk, "max_save_seconds": cfg.MaxSaveSeconds,
		"top_suffixes": topSuffixes, "recent_files": recentFiles, "recent_activities": activities.Activities,
		"health_summary": totals.health(),
	}
	for key, value := range totals.health() {
		result[key] = value
	}
	return result, nil
}
