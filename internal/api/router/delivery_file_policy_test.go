package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestDeliveryFilePolicyHTTPManagementHintsAndCompatibility(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			if _, err := a.cfg.Update(map[string]interface{}{"upload_size": int64(16), "open_upload": 0}); err != nil {
				t.Fatal(err)
			}
			admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{"Authorization": "Bearer " + admin}
			input := service.DeliveryInput{Remark: "private", ExpiresAt: time.Now().Add(time.Hour), MaxCount: 4, MaxFileSize: 4, AllowedFileTypes: []string{"TXT"}}
			encoded, _ := json.Marshal(input)
			createPath := base + "api/ext/admin/delivery-codes"
			out := deliveryCall(a, "POST", createPath, "application/json", bytes.NewReader(encoded), headers)
			var created struct{ Detail service.DeliverySummary }
			if err := json.Unmarshal(out.Body.Bytes(), &created); err != nil || out.Code != 200 || created.Detail.MaxFileSize != 4 || strings.Join(created.Detail.AllowedFileTypes, ",") != ".txt" {
				t.Fatalf("policy create: %d %s", out.Code, out.Body.String())
			}
			secret, err := service.ReadDeliverySecret(a.db, created.Detail.ID)
			if err != nil {
				t.Fatal(err)
			}
			out = deliveryCall(a, "POST", base+"api/ext/delivery/authorize", "application/json", strings.NewReader(`{"code":"`+secret+`"}`), nil)
			var grant struct{ Detail service.DeliveryAccess }
			if err := json.Unmarshal(out.Body.Bytes(), &grant); err != nil || out.Code != 200 || grant.Detail.MaxFileSize != 4 || strings.Join(grant.Detail.AllowedFileTypes, ",") != ".txt" || strings.Contains(out.Body.String(), "private") {
				t.Fatalf("policy hint: %s", out.Body.String())
			}
			delivery := map[string]string{"X-Delivery-Token": grant.Detail.AccessToken, "X-Upload-Protocol": "2", "X-Upload-Token": uploadHTTPCapability(t)}
			for _, path := range []string{"presign/upload/init", "chunk/upload/init/"} {
				out = deliveryCall(a, "POST", base+path, "application/json", strings.NewReader(`{"file_name":"large.txt","file_size":8}`), delivery)
				if out.Code != 403 || !strings.Contains(out.Body.String(), "DELIVERY_FILE_POLICY_DENIED") {
					t.Fatalf("size denied: %d %s", out.Code, out.Body.String())
				}
				out = deliveryCall(a, "POST", base+path, "application/json", strings.NewReader(`{"file_name":"one.txt","file_size":4,"max_file_size":16}`), delivery)
				if out.Code != 400 {
					t.Fatal("sender override accepted", out.Code)
				}
			}
			out = deliveryCall(a, "POST", base+"presign/upload/init", "application/json", strings.NewReader(`{"file_name":"one.txt","file_size":4}`), delivery)
			var init struct{ Detail service.PresignStatusResult }
			if err := json.Unmarshal(out.Body.Bytes(), &init); err != nil || out.Code != 200 {
				t.Fatalf("init: %s", out.Body.String())
			}
			input.MaxFileSize = 3
			encoded, _ = json.Marshal(input)
			out = deliveryCall(a, "PATCH", fmt.Sprintf("%s/%d", createPath, created.Detail.ID), "application/json", bytes.NewReader(encoded), headers)
			if out.Code != 200 {
				t.Fatal(out.Body.String())
			}
			delivery["X-Upload-ID"] = init.Detail.UploadID
			body, typ := presignHTTPBody(t, "data", false)
			out = deliveryCall(a, "POST", base+"share/file/", typ, bytes.NewReader(body), delivery)
			if out.Code != 403 || !strings.Contains(out.Body.String(), "DELIVERY_FILE_POLICY_DENIED") {
				t.Fatalf("compatibility bypass: %d %s", out.Code, out.Body.String())
			}
			input.MaxFileSize = 17
			encoded, _ = json.Marshal(input)
			out = deliveryCall(a, "POST", createPath, "application/json", bytes.NewReader(encoded), headers)
			if out.Code != 400 || !strings.Contains(out.Body.String(), "DELIVERY_FILE_POLICY_INVALID") {
				t.Fatal("admin ignored live global bound", out.Code, out.Body.String())
			}
		})
	}
}
