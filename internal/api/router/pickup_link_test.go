package router_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
)

func TestPickupLinkMetadataPreservesPublicationIdentity(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			ctx := service.WithUploadCredential(context.Background(), uploadHTTPCapability(t))
			ctx = service.WithManagementCredential(ctx, "m1."+strings.Repeat("a", 64))
			// Managed Local chunks reserve an identity; immediate text publication does not.
			init, err := service.InitChunkUpload(ctx, a.db, a.cfg.Get(), "original.txt", 4, 4, "fingerprint")
			if err != nil {
				t.Fatal(err)
			}
			if init.PublicationID == "" || init.ReservedCode == "" {
				t.Fatal("fixture did not reserve a publication")
			}
			if _, _, err := service.UploadChunk(ctx, a.db, a.cfg.Get(), a.driver, init.UploadID, 0, strings.NewReader("data")); err != nil {
				t.Fatal(err)
			}
			code, _, err := service.CompleteChunkUpload(ctx, a.db, a.cfg.Get(), a.driver, init.UploadID, 3, "count")
			if err != nil {
				t.Fatal(err)
			}
			if code != init.ReservedCode {
				t.Fatal("publication did not preserve its reserved code")
			}
			status, err := service.PublicPickupStatus(a.db, code, init.PublicationID)
			if err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"code":%q}`, code)
			metadata := func(identity string) int {
				out := deliveryCall(a, "POST", base+"share/metadata/", "application/json", strings.NewReader(body), map[string]string{"X-Publication-ID": identity})
				if out.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("cacheable bound metadata")
				}
				return out.Code
			}
			if metadata(status.PublicationID) != 200 || metadata(strings.Repeat("f", 32)) != 404 {
				t.Fatal("metadata binding not enforced")
			}
			var file model.FileCode
			if err := a.db.Where("code=?", code).Take(&file).Error; err != nil {
				t.Fatal(err)
			}
			if file.UsedCount != 0 || file.ExpiredCount != 3 {
				t.Fatal("metadata consumed a claim")
			}
			if err := service.DeleteFilePhysical(ctx, a.db, a.driver, file.ID); err != nil {
				t.Fatal(err)
			}
			// Model eventual registry reclamation, followed by legitimate code reuse.
			if err := a.db.Where("code=?", code).Delete(&model.PickupReservation{}).Error; err != nil {
				t.Fatal(err)
			}
			text := "replacement"
			replacement := model.FileCode{Code: code, Prefix: "new publication", Text: &text, ExpiredCount: 5}
			if err := a.db.Create(&replacement).Error; err != nil {
				t.Fatal(err)
			}
			if metadata(status.PublicationID) != 404 || metadata("") != 200 {
				t.Fatal("old identity resolved recycled short code")
			}
			var retained model.FileCode
			if err := a.db.First(&retained, replacement.ID).Error; err != nil || retained.ExpiredCount != 5 || retained.UsedCount != 0 {
				t.Fatalf("replacement %+v %v", retained, err)
			}
		})
	}
}
