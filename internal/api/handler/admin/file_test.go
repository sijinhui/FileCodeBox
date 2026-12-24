package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
)

func TestAdminDatePatchContract(t *testing.T) {
	db, err := repository.InitDB(filepath.Join(t.TempDir(), "dates.db"))
	if err != nil {
		t.Fatal(err)
	}
	connection, _ := db.DB()
	defer connection.Close()
	handler := NewFileHandler(db, config.NewConfigManager(nil), nil, "")
	router := httpx.New()
	router.PATCH("/single", handler.UpdateFile)
	router.PATCH("/batch", handler.BatchUpdateFiles)
	original := time.Date(2035, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, endpoint := range []string{"single", "batch"} {
		for _, kind := range []string{"omitted", "null", "minute", "second", "rfc3339", "invalid"} {
			t.Run(endpoint+"/"+kind, func(t *testing.T) {
				file := model.FileCode{Code: endpoint + "-" + kind, ExpiredAt: &original, ExpiredCount: -1}
				if err := db.Create(&file).Error; err != nil {
					t.Fatal(err)
				}
				payload := map[string]interface{}{}
				if endpoint == "single" {
					payload["id"], payload["prefix"] = file.ID, "renamed"
				} else {
					payload["ids"] = []uint{file.ID}
				}
				want := original
				switch kind {
				case "omitted":
					payload["expired_count"] = 3
				case "null":
					payload["expired_at"] = nil
				case "minute":
					payload["expired_at"] = "2036-02-03T04:05"
					want = time.Date(2036, 2, 3, 4, 5, 0, 0, service.CstLocation)
				case "second":
					payload["expired_at"] = "2036-02-03T04:05:06"
					want = time.Date(2036, 2, 3, 4, 5, 6, 0, service.CstLocation)
				case "rfc3339":
					payload["expired_at"] = "2036-02-03T04:05:06-07:00"
					want = time.Date(2036, 2, 3, 11, 5, 6, 0, time.UTC)
				case "invalid":
					payload["expired_at"] = "not-a-date"
				}
				body, _ := json.Marshal(payload)
				request := httptest.NewRequest(http.MethodPatch, "/"+endpoint, strings.NewReader(string(body)))
				request.Header.Set("Content-Type", "application/json")
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				status := http.StatusOK
				if kind == "invalid" {
					status = http.StatusBadRequest
				}
				if response.Code != status {
					t.Fatalf("status %d: %s", response.Code, response.Body)
				}
				var stored model.FileCode
				if err := db.First(&stored, file.ID).Error; err != nil {
					t.Fatal(err)
				}
				if kind == "null" {
					if stored.ExpiredAt != nil || stored.ExpiredCount != -1 {
						t.Fatal("null did not clear expiration")
					}
					return
				}
				if stored.ExpiredAt == nil || !stored.ExpiredAt.Equal(want) {
					t.Fatalf("stored expiry %v, expected %v", stored.ExpiredAt, want)
				}
				_, offset := stored.ExpiredAt.Zone()
				if offset != 0 {
					t.Fatal("persisted a non-UTC expiry")
				}
				if kind == "invalid" && stored.Prefix != file.Prefix {
					t.Fatal("invalid date applied a partial patch")
				}
				if kind == "omitted" && stored.ExpiredCount != 3 {
					t.Fatal("omitted date prevented independent count patch")
				}
			})
		}
	}
	file := model.FileCode{Code: "utc-policy", ExpiredCount: -1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := service.ApplyFilesPolicyAction(db, []uint{file.ID}, "extend_24h", nil); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&model.FileCode{}).Where("id = ? AND expired_at BETWEEN ? AND ?", file.ID, now.Add(24*time.Hour), time.Now().UTC().Add(24*time.Hour)).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("shortcut renewal is not comparable with UTC queries: %d %v", count, err)
	}
}

func TestAdminUpdateMetadataLargeIDNullNoteAndInvalidTags(t *testing.T) {
	db, err := repository.InitDB(filepath.Join(t.TempDir(), "metadata.db"))
	if err != nil {
		t.Fatal(err)
	}
	connection, _ := db.DB()
	defer connection.Close()

	handler := NewFileHandler(db, config.NewConfigManager(nil), nil, "")
	router := httpx.New()
	router.PATCH("/metadata", handler.UpdateMetadata)

	largeID := uint(1500000)
	file := model.FileCode{ID: largeID, Code: "LARGEID", Prefix: "report", Suffix: ".pdf", ExpiredCount: -1}
	if err := db.Create(&file).Error; err != nil {
		t.Fatal(err)
	}

	// 1. Set note and tags for ID >= 1e6 (previously broke via float64 "%v" -> "1.5e+06").
	req1 := httptest.NewRequest(http.MethodPatch, "/metadata", strings.NewReader(`{"id":1500000,"note":"first note","tags":["alpha","beta"]}`))
	req1.Header.Set("Content-Type", "application/json")
	resp1 := httptest.NewRecorder()
	router.ServeHTTP(resp1, req1)
	if resp1.Code != http.StatusOK {
		t.Fatalf("set metadata failed (%d): %s", resp1.Code, resp1.Body.String())
	}
	meta := service.GetFileMetadata(db, largeID)
	if meta.Note != "first note" || len(meta.Tags) != 2 {
		t.Fatalf("unexpected stored metadata: %+v", meta)
	}

	// 2. Invalid non-array tags must return 400 and NOT wipe existing tags.
	reqBad := httptest.NewRequest(http.MethodPatch, "/metadata", strings.NewReader(`{"id":1500000,"tags":"not-an-array"}`))
	reqBad.Header.Set("Content-Type", "application/json")
	respBad := httptest.NewRecorder()
	router.ServeHTTP(respBad, reqBad)
	if respBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-array tags, got %d: %s", respBad.Code, respBad.Body.String())
	}
	meta = service.GetFileMetadata(db, largeID)
	if len(meta.Tags) != 2 || meta.Note != "first note" {
		t.Fatalf("invalid tags payload mutated stored metadata: %+v", meta)
	}

	// 3. note: null clears note while omitting tags preserves existing tags.
	reqClear := httptest.NewRequest(http.MethodPatch, "/metadata", strings.NewReader(`{"id":1500000,"note":null}`))
	reqClear.Header.Set("Content-Type", "application/json")
	respClear := httptest.NewRecorder()
	router.ServeHTTP(respClear, reqClear)
	if respClear.Code != http.StatusOK {
		t.Fatalf("clear note failed (%d): %s", respClear.Code, respClear.Body.String())
	}
	meta = service.GetFileMetadata(db, largeID)
	if meta.Note != "" || len(meta.Tags) != 2 {
		t.Fatalf("expected cleared note and intact tags, got %+v", meta)
	}
}
