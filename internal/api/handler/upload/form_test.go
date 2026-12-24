package upload

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"filecodebox/internal/service"
)

func TestFileFormBoundaryAndCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	for _, tc := range []struct {
		name string
		size int
		bad  bool
	}{
		{"empty", 0, false}, {"in-memory", FormMemoryLimit, false}, {"spill", FormMemoryLimit + 1, false},
		{"over-limit", 3*FormMemoryLimit + 1, true}, {"duplicate", 2 * FormMemoryLimit, true},
		{"large-field", 2 * FormMemoryLimit, true}, {"truncated", 2 * FormMemoryLimit, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			m := multipart.NewWriter(&body)
			if err := m.WriteField("expire_style", "count"); err != nil {
				t.Fatal(err)
			}
			file, err := m.CreateFormFile("file", "test.bin")
			if err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte{'A'}, tc.size)
			if _, err := file.Write(payload); err != nil {
				t.Fatal(err)
			}
			note := "保留尾部字段"
			if tc.name == "large-field" {
				note = strings.Repeat("x", 1<<20)
			}
			for _, field := range [][2]string{{"public_note", note}, {"expire_value", "2"}} {
				if err := m.WriteField(field[0], field[1]); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name == "duplicate" {
				err = m.WriteField("expire_value", "3")
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			if tc.name == "truncated" {
				body.Truncate(body.Len() - 25)
			}
			req := httptest.NewRequest("POST", "/share/file/", &body)
			req.Header.Set("Content-Type", m.FormDataContentType())
			form, err := ReadFileForm(req, 3*FormMemoryLimit)
			if tc.bad {
				if err == nil {
					form.Close()
					t.Fatal("malformed form accepted")
				}
				if tc.name == "over-limit" && !errors.Is(err, service.ErrUploadSizePolicy) {
					t.Fatal(err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if (form.temp != nil) != (tc.size > FormMemoryLimit) {
					t.Fatal("wrong buffering strategy")
				}
				data, err := io.ReadAll(form.Content)
				form.Close()
				if err != nil || !bytes.Equal(payload, data) || form.Size != int64(tc.size) || form.Fields["public_note"] != "保留尾部字段" || form.Fields["expire_style"] != "count" || form.Fields["expire_value"] != "2" {
					t.Fatal("lost file content or fields")
				}
			}
			if list, err := os.ReadDir(dir); err != nil || len(list) != 0 {
				t.Fatal("temporary file leak", list, err)
			}
		})
	}
}
