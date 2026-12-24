package router_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"strings"
	"testing"

	"filecodebox/internal/model"
)

func TestPublicationHTTPProxyMetadataAndCompletion(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			owner := uploadHTTPCapability(t)
			init := presignHTTPStatus(t, a.call("POST", base+"presign/upload/init", owner, "application/json", strings.NewReader(`{"file_name":"data.txt","file_size":4,"expire_value":2,"expire_style":"count","public_note":"<b>plain</b>\r\n😀"}`)))
			body, ctype := presignHTTPBody(t, "data", false)
			ready := presignHTTPStatus(t, a.call("PUT", base+"presign/upload/proxy/"+init.UploadID, owner, ctype, bytes.NewReader(body)))
			for _, payload := range []string{`{"public_note":""}`, `{"public_note":"changed"}`} {
				out := a.call("POST", base+"presign/upload/confirm/"+init.UploadID, owner, "application/json", strings.NewReader(payload))
				if out.Code != 409 {
					t.Fatalf("ready changed note accepted: %d %s", out.Code, out.Body.String())
				}
			}
			for _, payload := range []string{`{}`, `{"expire_value":7,"expire_style":"day"}`, `{"public_note":"<b>plain</b>\n😀"}`, ""} {
				out := a.call("POST", base+"presign/upload/confirm/"+init.UploadID, owner, "application/json", strings.NewReader(payload))
				if out.Code != 200 {
					t.Fatalf("replay failed: %d %s", out.Code, out.Body.String())
				}
			}
			for range 3 {
				out := a.call("GET", base+"share/metadata/?code="+ready.Code, "", "", nil)
				var response struct {
					Detail struct {
						PublicNote string `json:"public_note"`
						Checksum   struct{ Algorithm, Value string }
					}
				}
				if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil || out.Code != 200 {
					t.Fatalf("metadata response: %d %s %v", out.Code, out.Body.String(), err)
				}
				if response.Detail.PublicNote != "<b>plain</b>\n😀" || response.Detail.Checksum.Algorithm != "SHA-256" || response.Detail.Checksum.Value != "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7" {
					t.Fatalf("metadata: %+v", response)
				}
			}
			var stored model.FileCode
			if err := a.db.Where("code = ?", ready.Code).Take(&stored).Error; err != nil || stored.UsedCount != 0 || stored.ExpiredCount != 2 {
				t.Fatalf("metadata consumed: %+v %v", stored, err)
			}
		})
	}
}

func TestPublicationHTTPFormAndUnicodeLimits(t *testing.T) {
	a := newUploadHTTPApp(t)
	for _, length := range []int{1000, 1001} {
		request, _ := json.Marshal(map[string]interface{}{"file_name": "data.txt", "file_size": 4, "file_hash": "fingerprint", "chunk_size": 1024, "public_note": strings.Repeat("😀", length)})
		out := a.call("POST", "/chunk/upload/init/", uploadHTTPCapability(t), "application/json", bytes.NewReader(request))
		want := 200
		if length > 1000 {
			want = 400
		}
		if out.Code != want {
			t.Fatalf("Unicode limit %d: %d %s", length, out.Code, out.Body.String())
		}
	}
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("public_note", "form\r\nnote"); err != nil {
		t.Fatal(err)
	}
	part, err := w.CreateFormFile("file", "data.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out := a.call("POST", "/share/file/", "", w.FormDataContentType(), &body)
	if out.Code != 200 {
		t.Fatalf("form: %d %s", out.Code, out.Body.String())
	}
	var stored model.FileCode
	if err := a.db.Where("public_note = ?", "form\nnote").Take(&stored).Error; err != nil || stored.HashSource != "server-sha256-v1" {
		t.Fatalf("form metadata: %+v %v", stored, err)
	}
}
