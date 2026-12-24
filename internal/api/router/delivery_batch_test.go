package router_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestDeliveryBatchHTTPAdminOnlyAndStrictSelection(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			headers := map[string]string{"Authorization": "Bearer " + admin}
			input := service.DeliveryBatchInput{Key: fmt.Sprintf("b1.%d.%s", time.Now().UnixMilli(), strings.Repeat("a", 64)), Count: 2, DeliveryInput: service.DeliveryInput{Remark: "HTTP", ExpiresAt: time.Now().UTC().Add(time.Hour), MaxCount: 3}}
			body, _ := json.Marshal(input)
			path := base + "api/ext/admin/delivery-codes/batch"
			if out := deliveryCall(a, "POST", path, "application/json", strings.NewReader(string(body)), nil); out.Code != 401 {
				t.Fatal("anonymous batch create accepted")
			}
			out := deliveryCall(a, "POST", path, "application/json", strings.NewReader(string(body)), headers)
			var envelope struct{ Detail service.DeliveryBatchResult }
			if err := json.Unmarshal(out.Body.Bytes(), &envelope); err != nil || out.Code != 200 || len(envelope.Detail.Items) != 2 || out.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("batch %d %s %v", out.Code, out.Body.String(), err)
			}
			for _, item := range envelope.Detail.Items {
				secret, err := service.ReadDeliverySecret(a.db, item.ID)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(out.Body.String(), secret) {
					t.Fatal("batch exposed secrets")
				}
			}
			ids := []uint{envelope.Detail.Items[0].ID, envelope.Detail.Items[1].ID}
			invalid := fmt.Sprintf(`{"ids":[%d],"action":"reset"}`, ids[0])
			if out := deliveryCall(a, "POST", path+"/action", "application/json", strings.NewReader(invalid), headers); out.Code != 400 {
				t.Fatal("batch reset allowed")
			}
			unknown := fmt.Sprintf(`{"ids":[%d],"action":"disable","all":true}`, ids[0])
			if out := deliveryCall(a, "POST", path+"/action", "application/json", strings.NewReader(unknown), headers); out.Code != 400 {
				t.Fatal("implicit selection accepted")
			}
			action := fmt.Sprintf(`{"ids":[%d,999999],"action":"disable"}`, ids[0])
			out = deliveryCall(a, "POST", path+"/action", "application/json", strings.NewReader(action), headers)
			if out.Code != 200 || !strings.Contains(out.Body.String(), `"success":true`) || !strings.Contains(out.Body.String(), `"success":false`) {
				t.Fatal("partial results missing")
			}
			other, err := service.GetDeliveryCode(a.db, ids[1])
			if err != nil || other.State != "active" {
				t.Fatal("selection widened")
			}
			out = deliveryCall(a, "GET", base+"api/ext/admin/delivery-codes?state=disabled&keyword=HTTP&size=1", "", nil, headers)
			var list struct{ Detail service.DeliveryList }
			if err := json.Unmarshal(out.Body.Bytes(), &list); err != nil || out.Code != 200 || list.Detail.Total != 1 || len(list.Detail.Items) != 1 || list.Detail.Items[0].ID != ids[0] {
				t.Fatalf("filtered list %s", out.Body.String())
			}
		})
	}
}
