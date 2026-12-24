package router_test

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"strings"
	"testing"

	"filecodebox/internal/model"
)

func buildTypedFileForm(t *testing.T, filename, mimeType string, content []byte) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, filename))
	header.Set("Content-Type", mimeType)
	part, err := writer.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("expire_style", "day"); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("expire_value", "1"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), writer.FormDataContentType()
}

func TestCreateClaimCountsErrorRateLimitAndMetadataSuccessDoesNot(t *testing.T) {
	a := newUploadHTTPApp(t)
	if _, err := a.cfg.Update(map[string]interface{}{"error_count": 3, "error_minute": 5}); err != nil {
		t.Fatal(err)
	}
	file := claimHTTPFile(t, a, true)

	// Valid metadata queries must NOT increment the metadata error bucket and lock out normal users.
	a.ip = "198.51.100.21:41001"
	for i := 0; i < 6; i++ {
		rec := claimCall(a, "GET", "/share/metadata/?code="+file.Code, "", nil)
		if rec.Code != 200 {
			t.Fatalf("valid metadata request #%d blocked: HTTP %d %s", i+1, rec.Code, rec.Body.String())
		}
	}

	// Failed metadata lookups must still trip the metadata error bucket.
	for i := 0; i < 3; i++ {
		rec := claimCall(a, "GET", "/share/metadata/?code=WRONG", "", nil)
		if rec.Code != 404 {
			t.Fatalf("invalid metadata #%d expected 404, got %d", i+1, rec.Code)
		}
	}
	if rec := claimCall(a, "GET", "/share/metadata/?code=WRONG", "", nil); rec.Code != 423 {
		t.Fatalf("4th invalid metadata expected 423 rate limit, got %d %s", rec.Code, rec.Body.String())
	}

	// POST /api/ext/claims failures must record into the shared error bucket to prevent brute-force bypass.
	a.ip = "198.51.100.22:41002"
	for i := 0; i < 3; i++ {
		rec := claimCall(a, "POST", "/api/ext/claims", `{"code":"NOPE1"}`, nil)
		if rec.Code != 404 {
			t.Fatalf("invalid claim #%d expected 404, got %d %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if rec := claimCall(a, "POST", "/api/ext/claims", `{"code":"NOPE1"}`, nil); rec.Code != 423 {
		t.Fatalf("4th invalid claim expected 423 rate limit, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestLegacyShareFileRejectsForgedContentType(t *testing.T) {
	a := newUploadHTTPApp(t)
	if _, err := a.cfg.Update(map[string]interface{}{"allowed_file_types": []string{"image/*"}}); err != nil {
		t.Fatal(err)
	}

	// 1. Disallowed extension (.html) with forged image/svg+xml Content-Type must be rejected.
	body, ctype := buildTypedFileForm(t, "evil.html", "image/svg+xml", []byte("<script>alert(1)</script>"))
	if rec := a.call("POST", "/share/file/", "", ctype, bytes.NewReader(body)); rec.Code != 403 {
		t.Fatalf("expected 403 for evil.html with forged image/svg+xml, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Disallowed extension (.html) with PNG magic header + forged image/png Content-Type (polyglot) must be rejected.
	polyglot := append([]byte("\x89PNG\r\n\x1a\n"), []byte("<html><script>alert(1)</script></html>")...)
	body, ctype = buildTypedFileForm(t, "polyglot.html", "image/png", polyglot)
	if rec := a.call("POST", "/share/file/", "", ctype, bytes.NewReader(body)); rec.Code != 403 {
		t.Fatalf("expected 403 for PNG+HTML polyglot, got %d %s", rec.Code, rec.Body.String())
	}

	var count int64
	if err := a.db.Model(&model.FileCode{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("forged uploads should not publish any file, count=%d err=%v", count, err)
	}

	// 3. Legitimate PNG with matching extension, magic, and MIME must still succeed.
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR" + strings.Repeat("\x00", 16))
	body, ctype = buildTypedFileForm(t, "photo.png", "image/png", pngBytes)
	if rec := a.call("POST", "/share/file/", "", ctype, bytes.NewReader(body)); rec.Code != 200 {
		t.Fatalf("expected 200 for valid photo.png, got %d %s", rec.Code, rec.Body.String())
	}
}
