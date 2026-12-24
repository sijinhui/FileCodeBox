package download

import (
	"context"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
)

func TestTransferCancelsRealBlockedSocketWrite(t *testing.T) {
	cfg := config.DefaultDynamicConfig()
	cfg.DownloadIdleSeconds = 1
	cfg.DownloadTimeoutSeconds = 4
	manager := config.NewConfigManager(cfg)
	engine := httpx.New()
	engine.Use(Middleware())
	result := make(chan error, 1)
	engine.GET("/blocked", func(c *httpx.Context) {
		defer Begin(c, manager)()
		defer Wrap(c, c.Request.Context(), true)()
		block := make([]byte, 32*1024)
		for i := 0; i < 8192; i++ {
			if _, err := c.Writer.Write(block); err != nil {
				result <- err
				return
			}
		}
		result <- nil
	})
	server := httptest.NewServer(engine)
	defer server.Close()
	connection, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if tcp, ok := connection.(*net.TCPConn); ok {
		_ = tcp.SetReadBuffer(1024)
	}
	if _, err := io.WriteString(connection, "GET /blocked HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("non-reading socket accepted entire bounded workload")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("idle cancellation did not unblock actual socket write")
	}
}

func TestTransferLowBandwidthWaitAndReadCancellation(t *testing.T) {
	cfg := config.DefaultDynamicConfig()
	cfg.DownloadRateBytes = 1024
	cfg.DownloadIdleSeconds = 1
	cfg.DownloadTimeoutSeconds = 8
	manager := config.NewConfigManager(cfg)
	engine := httpx.New()
	engine.Use(Middleware())
	engine.GET("/slow", func(c *httpx.Context) {
		defer Begin(c, manager)()
		defer Wrap(c, c.Request.Context(), true)()
		if n, err := c.Writer.Write(make([]byte, 3072)); err != nil || n != 3072 {
			t.Errorf("active budget wait mistaken for idle: %d %v", n, err)
		}
	})
	start := time.Now()
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, httptest.NewRequest("GET", "/slow", nil))
	if out.Body.Len() != 3072 || time.Since(start) < 1800*time.Millisecond {
		t.Fatal("low rate did not bound the complete body")
	}
	engine.GET("/cancel", func(c *httpx.Context) {
		defer Begin(c, manager)()
		ctx, cancel := context.WithCancel(c.Request.Context())
		defer cancel()
		defer Wrap(c, ctx, true)()
		timer := time.AfterFunc(40*time.Millisecond, cancel)
		defer timer.Stop()
		start := time.Now()
		if _, err := c.Writer.Write(make([]byte, 16*1024)); err == nil || time.Since(start) > time.Second {
			t.Error("read cancellation did not cancel shared-budget wait")
		}
	})
	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/cancel", nil))
}
