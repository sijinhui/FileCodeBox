package download

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
)

// Exercise the actual HTTP writer and client, rather than a recorder that
// cannot block or cancel a socket. Progress crosses several idle intervals;
// the total deadline and client cancellation must remain independent of it.
func TestTransferRealSocketProgressDeadlineAndDisconnect(t *testing.T) {
	for _, scenario := range []string{"progress", "total-deadline", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			cfg := config.DefaultDynamicConfig()
			cfg.DownloadIdleSeconds = 1
			cfg.DownloadTimeoutSeconds = 5
			if scenario == "total-deadline" {
				cfg.DownloadTimeoutSeconds = 2
			}
			manager := config.NewConfigManager(cfg)
			type outcome struct {
				cause error
				bytes int
			}
			finished := make(chan outcome, 1)
			block := bytes.Repeat([]byte("p"), 256)
			engine := httpx.New()
			engine.Use(Middleware())
			engine.GET("/progress", func(c *httpx.Context) {
				defer Begin(c, manager)()
				defer Wrap(c, c.Request.Context(), true)()
				written := 0
				defer func() { finished <- outcome{context.Cause(c.Request.Context()), written} }()
				ticker := time.NewTicker(200 * time.Millisecond)
				defer ticker.Stop()
				for index := 0; index < 16; index++ {
					n, err := c.Writer.Write(block)
					written += n
					if err != nil {
						return
					}
					c.Writer.Flush()
					if index == 15 {
						return
					}
					select {
					case <-c.Request.Context().Done():
						return
					case <-ticker.C:
					}
				}
			})
			server := httptest.NewServer(engine)
			defer server.Close()
			client := &http.Client{Timeout: 7 * time.Second}
			defer client.CloseIdleConnections()
			started := time.Now()
			response, err := client.Get(server.URL + "/progress")
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("unexpected status: %d", response.StatusCode)
			}
			var body []byte
			if scenario == "disconnect" {
				body = make([]byte, len(block))
				if _, err := io.ReadFull(response.Body, body); err != nil {
					t.Fatal(err)
				}
				response.Body.Close()
			} else {
				body, err = io.ReadAll(response.Body)
				if scenario == "progress" && err != nil {
					t.Fatalf("slow progress was interrupted: %v", err)
				}
				if scenario == "total-deadline" && err == nil {
					t.Fatal("deadline returned a falsely complete HTTP body")
				}
			}
			if !bytes.Equal(body, bytes.Repeat([]byte("p"), len(body))) {
				t.Fatal("streamed body changed")
			}
			select {
			case result := <-finished:
				elapsed := time.Since(started)
				switch scenario {
				case "progress":
					if result.cause != nil || len(body) != 16*len(block) || elapsed < 2800*time.Millisecond {
						t.Fatalf("progress did not survive several idle intervals: bytes=%d elapsed=%s cause=%v", len(body), elapsed, result.cause)
					}
				case "total-deadline":
					// net/http may cancel its request when the socket write
					// deadline fires just before the transfer timer delivers
					// DeadlineExceeded. Both terminate at the fixed total limit;
					// the received progress and elapsed time exclude idle expiry.
					terminated := errors.Is(result.cause, context.DeadlineExceeded) || errors.Is(result.cause, context.Canceled)
					if !terminated || len(body) < 8*len(block) || result.bytes >= 16*len(block) || elapsed < 1800*time.Millisecond || elapsed > 4*time.Second {
						t.Fatalf("total deadline was reset or replaced by idle expiry: bytes=%d elapsed=%s cause=%v", len(body), elapsed, result.cause)
					}
				case "disconnect":
					if !errors.Is(result.cause, context.Canceled) || elapsed > 2*time.Second {
						t.Fatalf("client disconnect did not release transfer promptly: elapsed=%s cause=%v", elapsed, result.cause)
					}
				}
			case <-time.After(2 * time.Second):
				t.Fatal("HTTP handler did not exit after client completion or cancellation")
			}
		})
	}
}
