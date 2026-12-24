package service

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"gorm.io/gorm"
)

func TestAdminSQLHealthMatchesFileInsights(t *testing.T) {
	db := setupAdminTestDB(t)
	now := time.Now().UTC()
	past, soon, later := now.Add(-time.Hour), now.Add(12*time.Hour), now.Add(48*time.Hour)
	times := []*time.Time{nil, &past, &soon, &later}
	text := "正文"
	var files []model.FileCode
	for _, expires := range times {
		for _, count := range []int{-1, 0, 3} {
			for _, kind := range []string{"text", "file", "incomplete"} {
				file := model.FileCode{Code: fmt.Sprint(len(files)), ExpiredAt: expires, ExpiredCount: count, Size: 12}
				if kind == "text" {
					file.Text = &text
				}
				if kind == "file" {
					file.UUIDFileName = "file.txt"
				}
				if err := db.Create(&file).Error; err != nil {
					t.Fatal(err)
				}
				// GORM 的 default:-1 会将 create 的零值改写，显式更新构造次数耗尽状态。
				if count == 0 {
					if err := db.Model(&file).Update("expired_count", 0).Error; err != nil {
						t.Fatal(err)
					}
					file.ExpiredCount = 0
				}
				files = append(files, file)
			}
		}
	}
	filters := map[string]func(*model.FileCode, map[string]interface{}) bool{
		"attention": func(_ *model.FileCode, i map[string]interface{}) bool { return i["severity"] != "success" },
		"danger":    func(_ *model.FileCode, i map[string]interface{}) bool { return i["severity"] == "danger" },
		"warning":   func(_ *model.FileCode, i map[string]interface{}) bool { return i["severity"] == "warning" },
		"expired": func(f *model.FileCode, i map[string]interface{}) bool {
			return f.IsExpired(now) || i["state"] == "expired"
		},
		"expiring_soon": func(_ *model.FileCode, i map[string]interface{}) bool {
			return containsString(i["reasons"].([]string), "expires_soon")
		},
		"storage_issue": func(_ *model.FileCode, i map[string]interface{}) bool {
			return containsString(i["reasons"].([]string), "storage_metadata_incomplete")
		},
		"never_retrieved": func(_ *model.FileCode, i map[string]interface{}) bool {
			return containsString(i["reasons"].([]string), "never_retrieved")
		},
		"healthy":   func(_ *model.FileCode, i map[string]interface{}) bool { return i["severity"] == "success" },
		"permanent": func(_ *model.FileCode, i map[string]interface{}) bool { return i["state"] == "permanent" },
	}
	for filter, match := range filters {
		want := 0
		for i := range files {
			if match(&files[i], BuildFileStatusInsights(&files[i], now)) {
				want++
			}
		}
		result, err := ListFiles(db, 1, 100, "", "", "", filter, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if result["total"] != want {
			t.Errorf("filter %s: got %v, want %d", filter, result["total"], want)
		}
		key := map[string]string{"attention": "health_attention_count", "danger": "health_danger_count", "warning": "health_warning_count", "healthy": "healthy_count", "permanent": "permanent_count", "expiring_soon": "expiring_soon_count", "storage_issue": "storage_issue_count", "never_retrieved": "never_retrieved_count"}[filter]
		if key != "" && result["summary"].(map[string]interface{})[key] != want {
			t.Errorf("summary %s differs: %v", key, result["summary"])
		}
	}
}

func TestAdminSQLSearchSortAndBoundedPage(t *testing.T) {
	db := setupAdminTestDB(t)
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 123; i++ {
		expires := base.Add(time.Duration(i) * time.Hour)
		body := strings.Repeat("x", 4096)
		if i == 42 {
			body = "中文 Résumé literal%_needle"
		}
		file := model.FileCode{Code: fmt.Sprintf("code%03d", i), Text: &body, ExpiredAt: &expires, ExpiredCount: -1}
		if i == 0 {
			file.ExpiredAt = nil
		}
		if err := db.Create(&file).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, keyword := range []string{"中文", "RÉSUMÉ", "%_needle"} {
		result, err := ListFiles(db, 1, 10, keyword, "", "", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if result["total"] != 1 {
			t.Fatalf("literal/Unicode keyword %q: %v", keyword, result["total"])
		}
	}
	var returnedRows []int
	if err := db.Callback().Query().After("gorm:query").Register("bounded_admin_page", func(tx *gorm.DB) {
		if files, ok := tx.Statement.Dest.(*[]model.FileCode); ok {
			returnedRows = append(returnedRows, len(*files))
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, order := range []string{"asc", "desc"} {
		result, err := ListFiles(db, 2, 7, "", "", "", "", "expired_at", order)
		if err != nil {
			t.Fatal(err)
		}
		items := result["data"].([]map[string]interface{})
		want := "code007"
		if order == "desc" {
			want = "code115"
		}
		if len(items) != 7 || items[0]["code"] != want {
			t.Fatalf("date sort %s: %#v", order, items)
		}
		if items[0]["is_text"] != true || items[0]["text"] != "" {
			t.Fatalf("list projection must mark text share without serializing full text body: is_text=%v text=%q", items[0]["is_text"], items[0]["text"])
		}
		if result["summary"].(map[string]interface{})["total_files"] != 123 {
			t.Fatal("summary must remain global")
		}
	}
	if !reflect.DeepEqual(returnedRows, []int{7, 7}) {
		t.Fatalf("loaded more than a page: %v", returnedRows)
	}
	returnedRows = nil
	if _, err := BuildDashboard(db, *config.DefaultDynamicConfig(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(returnedRows, []int{8}) {
		t.Fatalf("dashboard loaded all rows: %v", returnedRows)
	}
	if err := db.Migrator().DropTable(&model.FileCode{}); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildDashboard(db, *config.DefaultDynamicConfig(), time.Now()); err == nil {
		t.Fatal("dashboard hid a database failure")
	}
}
