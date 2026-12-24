package router_test

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"gorm.io/gorm"
)

func TestCollectionRealSocketExpiryRevocationDeadlineAndCleanup(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		for _, scenario := range []string{"expiry-completes", "revoke", "disconnect", "deadline"} {
			t.Run(base+scenario, func(t *testing.T) {
				a := newUploadHTTPAppAt(t, base, nil)
				settings := map[string]interface{}{"download_rate_bytes": 32768, "download_idle_seconds": 1, "download_timeout_seconds": 8, "collection_zip_concurrency": 1}
				if scenario == "deadline" {
					settings["download_timeout_seconds"] = 1
				}
				if _, err := a.cfg.Update(settings); err != nil {
					t.Fatal(err)
				}
				publish := func(sizes []int, manager string) *service.CollectionStatus {
					t.Helper()
					ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), manager)
					input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day"}
					for index, size := range sizes {
						input.Files = append(input.Files, service.CollectionFileInput{Name: string(rune('a'+index)) + ".txt", Size: int64(size), Capability: uploadHTTPCapability(t)})
					}
					collection, err := service.InitCollection(ctx, a.db, a.cfg.Get(), a.driver, input)
					if err != nil {
						t.Fatal(err)
					}
					for index, member := range collection.Members {
						child := service.WithUploadCredential(context.Background(), input.Files[index].Capability)
						if _, _, err := service.UploadChunk(child, a.db, a.cfg.Get(), a.driver, member.UploadID, 0, strings.NewReader(strings.Repeat("x", sizes[index]))); err != nil {
							t.Fatal(err)
						}
						if _, _, err := service.CompleteChunkUpload(child, a.db, a.cfg.Get(), a.driver, member.UploadID, 1, "day"); err != nil {
							t.Fatal(err)
						}
					}
					collection, err = service.PublishCollection(ctx, a.db, a.cfg.Get())
					if err != nil {
						t.Fatal(err)
					}
					return collection
				}
				manager := "m1." + strings.Repeat("a", 64)
				sizes := []int{64 << 10, 16 << 10}
				collection := publish(sizes, manager)
				other := publish([]int{4, 4}, "m1."+strings.Repeat("b", 64))
				server := httptest.NewServer(a.engine)
				defer server.Close()
				client := &http.Client{Timeout: 10 * time.Second}
				defer client.CloseIdleConnections()
				url := server.URL + base + "api/ext/collections/zip?code=" + collection.Code + "&publication_id=" + collection.ID
				started := time.Now()
				response, err := client.Get(url)
				if err != nil {
					t.Fatal(err)
				}
				defer response.Body.Close()
				if response.StatusCode != http.StatusOK {
					t.Fatalf("initial ZIP status: %d", response.StatusCode)
				}
				prefix := make([]byte, 128)
				if _, err := io.ReadFull(response.Body, prefix); err != nil {
					t.Fatal(err)
				}
				// Advance only fixture expiry while the real response is still
				// sending its first member. The rate budget bounds this overlap.
				past := time.Now().UTC().Add(-time.Second)
				if err := a.db.Transaction(func(tx *gorm.DB) error {
					if err := tx.Model(&model.Collection{}).Where("id = ?", collection.ID).Update("expired_at", past).Error; err != nil {
						return err
					}
					return tx.Model(&model.FileCode{}).Where("collection_id = ?", collection.ID).Update("expired_at", past).Error
				}); err != nil {
					t.Fatal(err)
				}
				if err := service.CleanupCollections(context.Background(), a.db, a.driver); err != nil {
					t.Fatal(err)
				}
				var remaining int64
				if err := a.db.Model(&model.FileCode{}).Where("collection_id = ?", collection.ID).Count(&remaining).Error; err != nil || remaining != 2 {
					t.Fatalf("natural cleanup removed a protected member: count=%d err=%v", remaining, err)
				}
				// A retained expired status remains public, but cannot confer a
				// new download authority. Use a spare admission slot here so a
				// concurrency rejection cannot mask broken expiry validation.
				if fresh, err := service.OpenCollectionRead(context.Background(), a.db, a.driver, collection.Code, collection.ID, "", 2); err == nil {
					fresh.Close()
					t.Fatal("expired collection still admits a new ZIP")
				}
				if _, err := service.CreateDownloadClaim(context.Background(), a.db, collection.Members[1].Code, "", collection.ID); err == nil {
					t.Fatal("expired collection still issues a new member claim")
				}
				if scenario == "revoke" {
					if _, err := service.RevokeManagedCollection(context.Background(), a.db, a.driver, manager); err != nil {
						t.Fatal(err)
					}
				}
				if scenario == "disconnect" {
					response.Body.Close()
				} else {
					rest, readErr := io.ReadAll(response.Body)
					body := append(prefix, rest...)
					archive, zipErr := zip.NewReader(bytes.NewReader(body), int64(len(body)))
					if scenario == "expiry-completes" {
						if readErr != nil || zipErr != nil || len(archive.File) != 2 {
							t.Fatalf("natural expiry interrupted ZIP: read=%v zip=%v", readErr, zipErr)
						}
						for index, file := range archive.File {
							reader, err := file.Open()
							if err != nil {
								t.Fatal(err)
							}
							contents, err := io.ReadAll(reader)
							reader.Close()
							if err != nil || file.Method != zip.Store || string(contents) != strings.Repeat("x", sizes[index]) {
								t.Fatalf("member %d changed or failed CRC: %v", index, err)
							}
						}
					} else if readErr == nil || zipErr == nil {
						t.Fatalf("interrupted ZIP looked complete: read=%v zip=%v", readErr, zipErr)
					}
				}
				if scenario == "deadline" && time.Since(started) > 3*time.Second {
					t.Fatal("total deadline did not terminate the rate-limited ZIP")
				}
				deadline := time.Now().Add(2 * time.Second)
				for {
					if err := service.CleanupCollections(context.Background(), a.db, a.driver); err != nil {
						t.Fatal(err)
					}
					if err := a.db.Model(&model.FileCode{}).Where("collection_id = ?", collection.ID).Count(&remaining).Error; err != nil {
						t.Fatal(err)
					}
					if remaining == 0 {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("completed or interrupted HTTP response leaked cleanup protection")
					}
					time.Sleep(10 * time.Millisecond)
				}
				read, err := service.OpenCollectionRead(context.Background(), a.db, a.driver, other.Code, other.ID, "", 1)
				if err != nil {
					t.Fatalf("HTTP response leaked its single ZIP admission slot: %v", err)
				}
				read.Close()
			})
		}
	}
}
