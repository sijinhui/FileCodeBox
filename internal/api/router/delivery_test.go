package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func deliveryCall(a *uploadHTTPApp, method, path, contentType string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	req.RemoteAddr = a.ip
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	response := httptest.NewRecorder()
	a.engine.ServeHTTP(response, req)
	return response
}

func newDeliveryHTTP(t *testing.T, a *uploadHTTPApp, count int) (uint, string, string) {
	t.Helper()
	code, err := service.CreateDeliveryCode(a.db, service.DeliveryInput{Remark: "private remark", ExpiresAt: time.Now().Add(time.Hour), MaxCount: count})
	if err != nil {
		t.Fatal(err)
	}
	secret, err := service.ReadDeliverySecret(a.db, code.ID)
	if err != nil {
		t.Fatal(err)
	}
	response := deliveryCall(a, "POST", "/api/ext/delivery/authorize", "application/json", strings.NewReader(`{"code":"`+secret+`"}`), nil)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || strings.Contains(response.Body.String(), secret) || strings.Contains(response.Body.String(), "private remark") {
		t.Fatal("authorization leaked or cached a secret")
	}
	var envelope struct {
		Detail service.DeliveryAccess `json:"detail"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return code.ID, secret, envelope.Detail.AccessToken
}

func TestDeliveryHTTPClosedGuestAndInvalidExplicitAuthorization(t *testing.T) {
	a := newUploadHTTPApp(t)
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 0}); err != nil {
		t.Fatal(err)
	}
	id, _, access := newDeliveryHTTP(t, a, 2)
	form := url.Values{"text": {"hello delivery"}, "expire_value": {"1"}, "expire_style": {"day"}}.Encode()
	request := func(headers map[string]string) *httptest.ResponseRecorder {
		return deliveryCall(a, "POST", "/share/text/", "application/x-www-form-urlencoded", strings.NewReader(form), headers)
	}
	if r := request(nil); r.Code != 403 {
		t.Fatal("closed guest accepted", r.Code)
	}
	headers := map[string]string{"X-Delivery-Token": access, "X-Upload-Protocol": "2", "X-Upload-Token": uploadHTTPCapability(t)}
	first := request(headers)
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	if second := request(headers); second.Code != 200 || second.Body.String() != first.Body.String() {
		t.Fatal("text HTTP replay changed result", second.Body.String())
	}
	summary, _ := service.GetDeliveryCode(a.db, id)
	if summary.UsedCount != 1 {
		t.Fatal("text retry counted twice")
	}
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 1}); err != nil {
		t.Fatal(err)
	}
	admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"", "invalid", access} {
		if raw == access {
			if _, err := service.ChangeDeliveryCode(a.db, id, "disable"); err != nil {
				t.Fatal(err)
			}
		}
		headers["X-Delivery-Token"], headers["Authorization"] = raw, "Bearer "+admin
		if r := request(headers); r.Code != 403 {
			t.Fatalf("explicit invalid permit downgraded to guest/admin: %d %s", r.Code, r.Body.String())
		}
	}
	status := deliveryCall(a, "GET", "/api/ext/text-uploads/current", "", nil,
		map[string]string{"X-Upload-Protocol": "2", "X-Upload-Token": headers["X-Upload-Token"]})
	if status.Code != 200 || !strings.Contains(status.Body.String(), `"state":"ready"`) {
		t.Fatal("revoked grant blocked capability status", status.Body.String())
	}
}

func TestDeliveryHTTPProxyCompatibilityAndUnknownFields(t *testing.T) {
	a := newUploadHTTPApp(t)
	_, _, access := newDeliveryHTTP(t, a, 3)
	headers := map[string]string{"X-Delivery-Token": access, "X-Upload-Protocol": "2", "X-Upload-Token": uploadHTTPCapability(t)}
	for _, path := range []string{"/chunk/upload/init/", "/presign/upload/init"} {
		for _, field := range []string{"owner_id", "storage_id", "storage_path", "delivery_id", "file_path"} {
			body := `{"file_name":"safe.txt","file_size":4,"` + field + `":"override"}`
			r := deliveryCall(a, "POST", path, "application/json", strings.NewReader(body), headers)
			if r.Code != 400 {
				t.Fatalf("override accepted at %s: %d %s", path, r.Code, r.Body.String())
			}
		}
	}
	r := deliveryCall(a, "POST", "/share/file/", "application/octet-stream", strings.NewReader("body"), headers)
	if r.Code != 426 {
		t.Fatal("delivery used unreserved legacy parser", r.Code)
	}
	init := deliveryCall(a, "POST", "/presign/upload/init", "application/json", strings.NewReader(`{"file_name":"safe.txt","file_size":4}`), headers)
	if init.Code != 200 {
		t.Fatal(init.Body.String())
	}
	var envelope struct {
		Detail service.PresignStatusResult `json:"detail"`
	}
	if err := json.Unmarshal(init.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	headers["X-Upload-ID"] = envelope.Detail.UploadID
	body, typ := presignHTTPBody(t, "body", false)
	upload := deliveryCall(a, "POST", "/share/file/", typ, bytes.NewReader(body), headers)
	if upload.Code != 200 {
		t.Fatal(upload.Code, upload.Body.String())
	}
	var file model.FileCode
	if err := a.db.First(&file).Error; err != nil || file.DeliveryID == nil {
		t.Fatal("proxy alias lost association", err)
	}
	if r := deliveryCall(a, "GET", "/api/ext/admin/delivery-codes", "", nil, map[string]string{"Authorization": "Bearer " + access}); r.Code != 401 {
		t.Fatal("delivery became admin")
	}
}

func TestDeliveryHTTPExplicitInvalidHeaderCannotBorrowPublishedReplay(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.presign(t, owner)
	body, typ := presignHTTPBody(t, "data", false)
	presignHTTPStatus(t, a.call("PUT", init.UploadURL, owner, typ, bytes.NewReader(body)))
	for _, path := range []string{init.UploadURL, init.LegacyProxyUploadURL, "/presign/upload/confirm/" + init.UploadID} {
		method := "PUT"
		if strings.Contains(path, "/confirm/") {
			method = "POST"
		}
		unread := &observedUploadBody{}
		r := deliveryCall(a, method, path, typ, unread, map[string]string{
			"X-Upload-Protocol": "2", "X-Upload-Token": owner, "X-Delivery-Token": "invalid",
		})
		if r.Code != 403 || unread.reads != 0 {
			t.Fatalf("explicit invalid grant accepted at %s: %d, reads=%d", path, r.Code, unread.reads)
		}
	}
	chunkOwner := uploadHTTPCapability(t)
	chunk := a.init(t, chunkOwner)
	for i, data := range []string{"abcd", "ef"} {
		if r := a.part(t, chunk.UploadID, chunkOwner, i, data); r.Code != 200 {
			t.Fatal(r.Body.String())
		}
	}
	path := "/chunk/upload/complete/" + chunk.UploadID
	uploadHTTPStatus(t, a.call("POST", path, chunkOwner, "application/json", strings.NewReader(`{}`)))
	r := deliveryCall(a, "POST", path, "application/json", strings.NewReader(`{}`), map[string]string{
		"X-Upload-Protocol": "2", "X-Upload-Token": chunkOwner, "X-Delivery-Token": "invalid",
	})
	if r.Code != 403 {
		t.Fatalf("explicit invalid grant accepted for complete: %d", r.Code)
	}
}

func TestDeliveryHTTPRevocationAndDeadlineInterruptProxyBody(t *testing.T) {
	for _, action := range []string{"disable", "deadline"} {
		t.Run(action, func(t *testing.T) {
			a := newUploadHTTPApp(t)
			id, _, access := newDeliveryHTTP(t, a, 1)
			if action == "deadline" {
				var err error
				access, _, err = token.CreateDeliveryToken(a.cfg.Get().JWTSecret, id, 1, time.Now().Add(3*time.Second))
				if err != nil {
					t.Fatal(err)
				}
			}
			owner := uploadHTTPCapability(t)
			headers := map[string]string{"X-Delivery-Token": access, "X-Upload-Protocol": "2", "X-Upload-Token": owner}
			init := presignHTTPStatus(t, deliveryCall(a, "POST", "/presign/upload/init", "application/json",
				strings.NewReader(`{"file_name":"stalled.txt","file_size":4}`), headers))
			reading, finished := make(chan struct{}), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r.Body = &notifiedChunkBody{ReadCloser: r.Body, started: reading}
				a.engine.ServeHTTP(w, r)
				close(finished)
			}))
			defer server.Close()
			conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			prefix := "--stall\r\nContent-Disposition: form-data; name=\"file\"; filename=\"stalled.txt\"\r\n\r\n"
			ending := "\r\n--stall--\r\n"
			request := fmt.Sprintf("PUT %s HTTP/1.1\r\nHost: test\r\nContent-Type: multipart/form-data; boundary=stall\r\nContent-Length: %d\r\nX-Upload-Protocol: 2\r\nX-Upload-Token: %s\r\nX-Delivery-Token: %s\r\n\r\n",
				init.UploadURL, len(prefix)+4+len(ending), owner, access)
			if _, err := io.WriteString(conn, request+prefix+"d"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-reading:
			case <-time.After(2 * time.Second):
				t.Fatal("proxy body was not admitted")
			}
			if action == "disable" {
				if _, err := service.ChangeDeliveryCode(a.db, id, action); err != nil {
					t.Fatal(err)
				}
			}
			select {
			case <-finished:
			case <-time.After(4 * time.Second):
				t.Fatal("stalled request outlived its delivery authorization")
			}
			var count int64
			if err := a.db.Model(&model.FileCode{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("stalled request was published: %d %v", count, err)
			}
			code, err := service.GetDeliveryCode(a.db, id)
			if err != nil || code.UsedCount != 0 || code.ReservedCount != 0 {
				t.Fatalf("expired/revoked request retained a delivery slot: %+v %v", code, err)
			}
		})
	}
}
