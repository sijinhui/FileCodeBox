package download

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/internal/repository"
	"filecodebox/internal/service"
	"filecodebox/internal/storage/local"
)

type eventErrorReader struct{}

func (eventErrorReader) Read([]byte) (int, error) { return 0, errors.New("injected source failure") }

type eventFlushFailure struct{ *httptest.ResponseRecorder }

func (w *eventFlushFailure) FlushError() error { return errors.New("injected final flush failure") }

func TestShareEventsObserveBodyAndFinalFlush(t *testing.T) {
	for _, scenario := range []string{"success", "range", "head", "conditional", "precondition", "invalid-range", "short", "read-error", "flush-error", "cancel", "link", "event-error"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			db, err := repository.InitDB(filepath.Join(root, "events.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			sql, _ := db.DB()
			defer sql.Close()
			driver, err := local.NewDriver(filepath.Join(root, "files"), filepath.Join(root, "parts"))
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().UTC().Add(time.Hour)
			file := model.FileCode{Code: "EVENT", Prefix: "file", Suffix: ".txt", UUIDFileName: "file.txt", Size: 10, ExpiredCount: 2, ExpiredAt: &deadline}
			if err := db.Create(&file).Error; err != nil {
				t.Fatal(err)
			}
			if err := driver.SaveFile(context.Background(), strings.NewReader("0123456789"), "file.txt", "text/plain"); err != nil {
				t.Fatal(err)
			}
			access, err := service.CreateDownloadClaim(context.Background(), db, file.Code, "")
			if err != nil {
				t.Fatal(err)
			}
			out := httptest.NewRecorder()
			var writer http.ResponseWriter = out
			if scenario == "flush-error" {
				writer = &eventFlushFailure{out}
			}
			c, _ := httpx.CreateTestContext(writer)
			method := "GET"
			if scenario == "head" {
				method = "HEAD"
			}
			c.Request = httptest.NewRequest(method, "/", nil)
			switch scenario {
			case "range":
				c.Request.Header.Set("Range", "bytes=2-5")
			case "conditional":
				c.Request.Header.Set("If-None-Match", "*")
			case "precondition":
				c.Request.Header.Set("If-Match", `"foreign"`)
			case "invalid-range":
				c.Request.Header.Set("Range", "bytes=50-100")
			}
			finish := Begin(c, config.NewConfigManager(config.DefaultDynamicConfig()))
			defer finish()
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			read, err := service.OpenClaimDownload(ctx, db, driver, file.Code, access.Token, "")
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "short" || scenario == "read-error" {
				// Keep the admitted file descriptor alive: activation validates
				// its version before the injected response reader is consumed.
				original := read.Payload.Stream
				defer original.Close()
				var source io.Reader = strings.NewReader("short")
				if scenario == "read-error" {
					source = io.MultiReader(strings.NewReader("short"), eventErrorReader{})
					read.Payload.ContentSize = -1
				}
				read.Payload.Stream = io.NopCloser(source)
			}
			if scenario == "event-error" {
				if err := db.Exec(`CREATE TRIGGER reject_event BEFORE INSERT ON share_events BEGIN SELECT RAISE(ABORT,'event write failure'); END`).Error; err != nil {
					t.Fatal(err)
				}
			}
			func() {
				defer func() {
					if caught := recover(); caught != nil && (scenario != "flush-error" && scenario != "cancel" || caught != http.ErrAbortHandler) {
						t.Fatalf("unexpected panic: %v", caught)
					}
				}()
				if scenario == "link" {
					SendReadJSON(c, read, map[string]string{"url": "https://storage.invalid/file"})
				} else if scenario == "cancel" {
					withRead(c, read, true, func() {
						if err := read.Activate(); err != nil {
							t.Fatal(err)
						}
						c.Writer.Write([]byte("01234"))
						cancel()
					})
				} else {
					SendRead(c, read)
				}
			}()
			page, err := service.AdminShareEvents(db, file.ID, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			used := 1
			want := "transfer_completed"
			bytes := int64(10)
			switch scenario {
			case "head", "conditional", "precondition", "invalid-range":
				used = 0
				want = ""
			case "short", "read-error", "flush-error", "cancel":
				want = "transfer_interrupted"
			case "link":
				want = "link_delivered"
			case "event-error":
				want = ""
			case "range":
				bytes = 4
			}
			if err := db.First(&file, file.ID).Error; err != nil || file.UsedCount != used {
				t.Fatalf("usage: %d %v", file.UsedCount, err)
			}
			if want == "" {
				if len(page.Events) != 0 {
					t.Fatalf("invented transfer: %+v", page.Events)
				}
				return
			}
			expected := 3
			if scenario == "link" {
				expected = 2
			}
			if len(page.Events) != expected || page.Events[0].Kind != want {
				t.Fatalf("events: %+v", page.Events)
			}
			if want == "transfer_completed" && (page.Events[0].BytesSent != bytes || page.Events[0].Range != (scenario == "range")) {
				t.Fatalf("wrong sent bytes: %+v", page.Events[0])
			}
		})
	}
}
