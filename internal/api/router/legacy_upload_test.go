package router_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"filecodebox/internal/api/handler/upload"
	"filecodebox/internal/model"
)

func TestLegacyFileFormSpoolsBeyondMemoryBoundary(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		status int
		files  int64
	}{
		{"at memory boundary", upload.FormMemoryLimit, 200, 1},
		{"one byte over memory boundary", upload.FormMemoryLimit + 1, 200, 1},
		{"large file", 8*1024*1024 + 1, 200, 1},
		{"over site limit", 10 * 1024 * 1024, 403, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newUploadHTTPApp(t)
			if _, err := a.cfg.Update(map[string]interface{}{"upload_size": 9 * 1024 * 1024}); err != nil {
				t.Fatal(err)
			}
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			body, contentType := presignHTTPBody(t, strings.Repeat("B", tc.size), false)
			response := a.call("POST", "/share/file/", "", contentType, bytes.NewReader(body))
			if response.Code != tc.status {
				t.Fatalf("HTTP %d: %s", response.Code, response.Body.String())
			}
			if tc.status == 403 && !strings.Contains(response.Body.String(), "UPLOAD_POLICY_DENIED") {
				t.Fatal("missing policy indication", response.Body.String())
			}
			var count int64
			if err := a.db.Model(&model.FileCode{}).Count(&count).Error; err != nil || count != tc.files {
				t.Fatalf("published files=%d, error=%v", count, err)
			}
			entries, err := os.ReadDir(tmp)
			if err != nil || len(entries) != 0 {
				t.Fatalf("legacy parser left disk spools: %v, %v", entries, err)
			}
		})
	}
}
