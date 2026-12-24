package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
)

func TestAttachmentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	for _, length := range []int{0, 1, 2, 3, 24573, 24574, 24575, 24576, 24577, 1024*1024 + 1} {
		value := bytes.Repeat([]byte{255}, length)
		encoded := base64.StdEncoding.EncodeToString(value)
		if length < 30000 {
			encoded = strings.ReplaceAll(encoded, "/", `\/`)
			encoded = strings.ReplaceAll(encoded, "=", `\u003d`)
		}
		raw := `{"params":{"arguments":{"filename":"a\"b.txt","content_\u0062ase64" : "` + encoded + `","expire_value":2},"name":"share_file"},"id":3,"jsonrpc":"2.0","method":"tools/call"}`
		var a attachment
		small, err := readEnvelope(iotest.HalfReader(strings.NewReader(raw)), &a)
		if err != nil || a.invalid || a.file == nil {
			t.Fatal(length, err)
		}
		var obj struct{ Params struct{ Arguments arguments } }
		if err := json.Unmarshal(small, &obj); err != nil {
			t.Fatal(err)
		}
		args := obj.Params.Arguments
		actual, err := io.ReadAll(a.file)
		a.close()
		if err != nil || args.Filename != `a"b.txt` || args.ExpireValue != 2 || args.Content == nil || *args.Content != a.marker || !bytes.Equal(actual, value) || a.size != int64(length) {
			t.Fatal("attachment or JSON fields changed", length, err)
		}
	}
	if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
		t.Fatal("temporary file leak", list, err)
	}
}

func TestAttachmentRejectsInvalidEncoding(t *testing.T) {
	for _, invalid := range []string{"A", "AAAA?===", "AB==", `AA\nA=`, `AA\u000aA=`, "AA==AAAA", strings.Repeat("A", 32760) + "AA==AAAA"} {
		var a attachment
		_, err := readEnvelope(strings.NewReader(`{"content_base64":"`+invalid+`"}`), &a)
		a.close()
		if err == nil && !a.invalid {
			t.Fatal("accepted noncanonical payload", len(invalid))
		}
	}
}

func TestEnvelopeLimitsAndCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	for _, raw := range []string{`{"content_base64":"AAAA`, `{"content_base64":"\x"}`, `{"content_base64":"\uXXXX"}`, `{"id":"` + strings.Repeat("x", maxEnvelope) + `"}`} {
		var a attachment
		_, err := readEnvelope(strings.NewReader(raw), &a)
		a.close()
		if err == nil {
			t.Fatal("unbounded or truncated payload accepted")
		}
	}
	var a attachment
	r := http.MaxBytesReader(httptest.NewRecorder(), io.NopCloser(strings.NewReader(`{"content_base64":"`+strings.Repeat("A", 128000)+`"}`)), 70000)
	_, err := readEnvelope(r, &a)
	a.close()
	var sizeErr *http.MaxBytesError
	if !errors.As(err, &sizeErr) {
		t.Fatal("HTTP body limit not enforced", err)
	}
	if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
		t.Fatal("temporary file leak", list, err)
	}
}
