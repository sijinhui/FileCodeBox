package router_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
)

func presignHTTPStatus(t *testing.T, rec *httptest.ResponseRecorder) service.PresignStatusResult {
	t.Helper()
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("response=%d %s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Detail service.PresignStatusResult `json:"detail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Detail
}
func (a *uploadHTTPApp) presign(t *testing.T, capability string) service.PresignStatusResult {
	t.Helper()
	return presignHTTPStatus(t, a.call("POST", "/presign/upload/init", capability, "application/json", strings.NewReader(`{"file_name":"proxy.txt","file_size":4}`)))
}
func presignHTTPBody(t *testing.T, data string, extra bool) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "proxy.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(part, data); err != nil {
		t.Fatal(err)
	}
	if extra {
		if err := writer.WriteField("unexpected", "more"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func TestPresignHTTPRejectsForeignAndLegacyBeforeBody(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner, foreign := uploadHTTPCapability(t), uploadHTTPCapability(t)
	first := a.presign(t, owner)
	for _, tc := range []struct {
		method, path, key string
		want              int
	}{
		{"PUT", "/presign/upload/proxy/" + first.UploadID, "", 426},
		{"PUT", "/presign/upload/proxy/" + first.UploadID, foreign, 403},
		{"PUT", "/api/presign/upload/proxy/" + first.UploadID, foreign, 403},
		{"POST", "/presign/upload/confirm/" + first.UploadID, foreign, 403},
		{"GET", "/presign/upload/status/" + first.UploadID, foreign, 403},
		{"DELETE", "/presign/upload/" + first.UploadID, foreign, 403},
		{"POST", "/presign/upload/confirm/" + first.UploadID, owner, 409},
	} {
		body := &observedUploadBody{}
		rec := a.call(tc.method, tc.path, tc.key, "multipart/form-data; boundary=unread", body)
		if rec.Code != tc.want || body.reads != 0 {
			t.Fatalf("%s: HTTP %d, body reads=%d: %s", tc.path, rec.Code, body.reads, rec.Body.String())
		}
		var payload struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil || payload.Error == "" {
			t.Fatal("untyped protocol error")
		}
	}
	status := presignHTTPStatus(t, a.call("GET", "/api/ext/presign-uploads/current", owner, "", nil))
	if status.UploadID != first.UploadID {
		t.Fatal("lost init response could not be found")
	}
}

func TestPresignHTTPValidatesStreamBeforePublication(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.presign(t, owner)
	for _, tc := range []struct {
		label, data      string
		extra, truncated bool
	}{
		{label: "short", data: "abc"},
		{label: "long", data: "abcde"},
		{label: "extra part", data: "data", extra: true},
		{label: "broken boundary", data: "data", truncated: true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			data, typ := presignHTTPBody(t, tc.data, tc.extra)
			if tc.truncated {
				data = data[:len(data)-12]
			}
			rec := a.call("PUT", init.UploadURL, owner, typ, bytes.NewReader(data))
			if rec.Code != 400 {
				t.Fatalf("accepted invalid body: %d %s", rec.Code, rec.Body.String())
			}
			var count int64
			if err := a.db.Model(&model.FileCode{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatal("invalid body was published")
			}
		})
	}
	data, typ := presignHTTPBody(t, "data", false)
	result := presignHTTPStatus(t, a.call("PUT", init.LegacyProxyUploadURL, owner, typ, bytes.NewReader(data)))
	if result.State != service.UploadReady || result.Code == "" {
		t.Fatalf("legacy path did not use v2 commit: %+v", result)
	}
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 0}); err != nil {
		t.Fatal(err)
	}
	unread := &observedUploadBody{}
	again := presignHTTPStatus(t, a.call("PUT", init.UploadURL, owner, typ, unread))
	if again.Code != result.Code || unread.reads != 0 || !again.ExpiredAt.Equal(*result.ExpiredAt) {
		t.Fatal("response-loss retry reread or changed published result")
	}
}

func TestPresignHTTPRecordsSuccessfulUploadOnce(t *testing.T) {
	a := newUploadHTTPApp(t)
	if _, err := a.cfg.Update(map[string]interface{}{"upload_count": 2}); err != nil {
		t.Fatal(err)
	}
	owner := uploadHTTPCapability(t)
	init := a.presign(t, owner)
	a.presign(t, owner)
	data, typ := presignHTTPBody(t, "data", false)
	for range 2 {
		presignHTTPStatus(t, a.call("PUT", init.UploadURL, owner, typ, bytes.NewReader(data)))
	}
	result := a.call("POST", "/share/text/", "", "application/x-www-form-urlencoded", strings.NewReader("text=second"))
	if result.Code != 200 {
		t.Fatalf("init/replay consumed successful-upload quota: %d %s", result.Code, result.Body.String())
	}
	blocked := a.call("POST", "/share/text/", "", "application/x-www-form-urlencoded", strings.NewReader("text=third"))
	if blocked.Code != 423 {
		t.Fatalf("successful proxy upload was not counted: %d %s", blocked.Code, blocked.Body.String())
	}
}

func TestPresignHTTPRevocationAndUnknownInitCancellation(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.presign(t, owner)
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 0}); err != nil {
		t.Fatal(err)
	}
	unread := &observedUploadBody{}
	denied := a.call("PUT", init.UploadURL, owner, "multipart/form-data; boundary=unread", unread)
	if denied.Code != 403 || unread.reads != 0 {
		t.Fatal("closed guest policy still accepted data")
	}
	presignHTTPStatus(t, a.call("GET", "/presign/upload/status/"+init.UploadID, owner, "", nil))
	cancelled := presignHTTPStatus(t, a.call("DELETE", "/presign/upload/"+init.UploadID, owner, "", nil))
	if cancelled.State != service.UploadCancelled {
		t.Fatal("revoked uploader could not cancel")
	}
	unknown := uploadHTTPCapability(t)
	cancelled = presignHTTPStatus(t, a.call("DELETE", "/api/ext/presign-uploads/current", unknown, "", nil))
	if cancelled.State != service.UploadCancelled {
		t.Fatal("unknown init was not cancelled")
	}
	if _, err := a.cfg.Update(map[string]interface{}{"open_upload": 1}); err != nil {
		t.Fatal(err)
	}
	late := a.call("POST", "/presign/upload/init", unknown, "application/json", strings.NewReader(`{"file_name":"late.txt","file_size":4}`))
	if late.Code != 410 {
		t.Fatalf("late init resurrected: %d %s", late.Code, late.Body.String())
	}
}

func TestPresignHTTPInitRetriesAreBounded(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	for range 30 {
		a.presign(t, owner)
	}
	body := &observedUploadBody{}
	limited := a.call("POST", "/presign/upload/init", owner, "application/json", body)
	if limited.Code != 429 || limited.Header().Get("Retry-After") == "" || body.reads != 0 {
		t.Fatal("initialization retries are unbounded")
	}
}
