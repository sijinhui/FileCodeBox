package router_test

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestPhase2SharedHTTPBudgetIncludesAdminAndZIP(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			if _, err := a.cfg.Update(map[string]interface{}{"download_rate_bytes": 8192}); err != nil {
				t.Fatal(err)
			}
			ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), "m1."+strings.Repeat("b", 64))
			input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []service.CollectionFileInput{
				{Name: "one.bin", Size: 4096, Capability: uploadHTTPCapability(t)},
				{Name: "two.bin", Size: 4096, Capability: uploadHTTPCapability(t)},
			}}
			collection, err := service.InitCollection(ctx, a.db, a.cfg.Get(), a.driver, input)
			if err != nil {
				t.Fatal(err)
			}
			body := strings.Repeat("x", 4096)
			for i, member := range collection.Members {
				child := service.WithUploadCredential(context.Background(), input.Files[i].Capability)
				if _, _, err := service.UploadChunk(child, a.db, a.cfg.Get(), a.driver, member.UploadID, 0, strings.NewReader(body)); err != nil {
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
			var file model.FileCode
			if err := a.db.Where("code = ?", collection.Members[0].Code).Take(&file).Error; err != nil {
				t.Fatal(err)
			}
			adminToken, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			paths := []string{base + "share/select/?code=" + file.Code, fmt.Sprintf("%sadmin/file/download?id=%d", base, file.ID), base + "api/ext/collections/zip?code=" + collection.Code + "&publication_id=" + collection.ID}
			var wg sync.WaitGroup
			start := time.Now()
			for i, path := range paths {
				wg.Add(1)
				go func() {
					defer wg.Done()
					req := httptest.NewRequest("GET", path, nil)
					req.RemoteAddr = a.ip
					if i == 1 {
						req.Header.Set("Authorization", "Bearer "+adminToken)
					}
					out := httptest.NewRecorder()
					a.engine.ServeHTTP(out, req)
					if out.Code != 200 {
						t.Errorf("entry %d: %d %s", i, out.Code, out.Body)
						return
					}
					if i == 2 {
						if _, err := zip.NewReader(bytes.NewReader(out.Body.Bytes()), int64(out.Body.Len())); err != nil {
							t.Error(err)
						}
					} else if out.Body.String() != body {
						t.Error("download body changed")
					}
				}()
			}
			wg.Wait()
			// 16 KiB + ZIP metadata, with only one shared 8 KiB initial burst.
			if time.Since(start) < 900*time.Millisecond {
				t.Fatal("a download entry bypassed the total budget")
			}
		})
	}
}
