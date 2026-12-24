package router_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestAdminOperationsHTTPAuthorityAndMembership(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			manager := "m1." + strings.Repeat("a", 64)
			parentToken := uploadHTTPCapability(t)
			ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), parentToken), manager)
			input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []service.CollectionFileInput{
				{Name: "one.txt", Size: 4, Fingerprint: "one", Capability: uploadHTTPCapability(t)},
				{Name: "two.txt", Size: 4, Fingerprint: "two", Capability: uploadHTTPCapability(t)},
			}}
			parent, err := service.InitCollection(ctx, a.db, a.cfg.Get(), a.driver, input)
			if err != nil {
				t.Fatal(err)
			}
			firstCode := ""
			for i, member := range parent.Members {
				memberCtx := service.WithUploadCredential(context.Background(), input.Files[i].Capability)
				if _, _, err := service.UploadChunk(memberCtx, a.db, a.cfg.Get(), a.driver, member.UploadID, 0, strings.NewReader("data")); err != nil {
					t.Fatal(err)
				}
				code, _, err := service.CompleteChunkUpload(memberCtx, a.db, a.cfg.Get(), a.driver, member.UploadID, 1, "day")
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					firstCode = code
				}
			}
			if _, err := service.PublishCollection(ctx, a.db, a.cfg.Get()); err != nil {
				t.Fatal(err)
			}
			claim, err := service.CreateDownloadClaim(ctx, a.db, firstCode, "", parent.ID)
			if err != nil {
				t.Fatal(err)
			}
			read, err := service.OpenClaimDownload(ctx, a.db, a.driver, firstCode, claim.Token, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := read.Activate(); err != nil {
				t.Fatal(err)
			}
			read.Close()
			admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{"Authorization": "Bearer " + admin}
			for _, path := range []string{"admin/collection/list", "admin/collection/detail?id=" + parent.ID, "admin/capacity", "admin/file/events?collection_id=" + parent.ID} {
				for _, unauthorized := range []map[string]string{nil, {"X-Management-Token": manager}, {"X-Upload-Token": parentToken}} {
					if out := deliveryCall(a, "GET", base+path, "", nil, unauthorized); out.Code != 401 {
						t.Fatalf("unauthorized %s %d", path, out.Code)
					}
				}
				out := deliveryCall(a, "GET", base+path, "", nil, headers)
				if out.Code != 200 || out.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("admin %s %d %s", path, out.Code, out.Body.String())
				}
				for _, secret := range []string{manager, parentToken, "credential_hash", "management_hash", "file_policy_snapshot"} {
					if strings.Contains(out.Body.String(), secret) {
						t.Fatal("secret exposed")
					}
				}
				if strings.Contains(path, "events?") && !strings.Contains(out.Body.String(), "claim_activated") {
					t.Fatal("missing parent events")
				}
			}
			out := deliveryCall(a, "GET", base+"admin/collection/detail?id="+parent.ID, "", nil, headers)
			var result struct{ Detail service.AdminCollectionDetail }
			if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || len(result.Detail.Members) != 2 || result.Detail.UsedCount != 1 {
				t.Fatalf("detail %s %v", out.Body.String(), err)
			}
			memberID := *result.Detail.Members[0].FileID
			for _, action := range []struct{ method, path, body string }{
				{"DELETE", "admin/file/delete", fmt.Sprintf(`{"id":%d}`, memberID)},
				{"PATCH", "admin/file/update", fmt.Sprintf(`{"id":%d,"prefix":"changed"}`, memberID)},
				{"POST", "admin/file/policy-action", fmt.Sprintf(`{"id":%d,"action":"make_permanent"}`, memberID)},
			} {
				out := deliveryCall(a, action.method, base+action.path, "application/json", strings.NewReader(action.body), headers)
				if out.Code != 400 || !strings.Contains(out.Body.String(), "COLLECTION_MEMBER_OPERATION") {
					t.Fatalf("member mutation %d %s", out.Code, out.Body.String())
				}
			}
			out = deliveryCall(a, "GET", fmt.Sprintf("%sadmin/file/detail?id=%d", base, memberID), "", nil, headers)
			if out.Code != 200 || !strings.Contains(out.Body.String(), `"collection_id":"`+parent.ID+`"`) || !strings.Contains(out.Body.String(), `"can_modify_share":false`) {
				t.Fatalf("membership %s", out.Body.String())
			}
			for _, test := range []struct {
				path string
				code int
			}{
				{"admin/collection/detail?id=invalid", 400}, {"admin/collection/detail?id=" + strings.Repeat("f", 32), 404}, {"admin/collection/list?state=unexpected", 400},
			} {
				if out := deliveryCall(a, "GET", base+test.path, "", nil, headers); out.Code != test.code {
					t.Fatalf("invalid query %s %d", test.path, out.Code)
				}
			}
			body := fmt.Sprintf(`{"id":%q}`, parent.ID)
			if out := deliveryCall(a, "POST", base+"admin/collection/revoke", "application/json", strings.NewReader(body), nil); out.Code != 401 {
				t.Fatal("anonymous revoke")
			}
			if out := deliveryCall(a, "POST", base+"admin/collection/revoke", "application/json", strings.NewReader(fmt.Sprintf(`{"id":%q,"all":true}`, parent.ID)), headers); out.Code != 400 {
				t.Fatal("unknown revoke field")
			}
			out = deliveryCall(a, "POST", base+"admin/collection/revoke", "application/json", strings.NewReader(body), headers)
			if out.Code != 200 || !strings.Contains(out.Body.String(), `"state":"revoked"`) || !strings.Contains(out.Body.String(), `"stored_member_count":0`) {
				t.Fatalf("revoke %s", out.Body.String())
			}
		})
	}
}
