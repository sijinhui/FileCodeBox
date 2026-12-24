package download

import (
	"context"
	"io"
	"net/http"
	"time"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/config"
	"filecodebox/internal/transfer"
)

const budgetKey = "download.shared-budget"

// Middleware creates one budget for the application, including admin and ZIP.
func Middleware() httpx.HandlerFunc {
	budget := &transfer.Budget{}
	return func(c *httpx.Context) { c.Set(budgetKey, budget); c.Next() }
}

// Begin starts before opening storage, so blocked upstream headers/reads are
// covered as well as the final HTTP writes. No lifetime is reset by a member.
func Begin(c *httpx.Context, manager *config.ConfigManager) func() {
	cfg := manager.Get()
	t := transfer.New(c.Request.Context(), time.Duration(cfg.DownloadTimeoutSeconds)*time.Second, time.Duration(cfg.DownloadIdleSeconds)*time.Second)
	c.Request = c.Request.WithContext(t.Context)
	c.Set("download.config", manager)
	return t.Close
}

// Wrap connects the read/collection cancellation to both the budget wait and
// the socket deadline. Call its returned function before reusing the connection.
func Wrap(c *httpx.Context, ctx context.Context, limited bool) func() {
	t := transfer.FromContext(ctx)
	if t == nil {
		return func() {}
	}
	var underlying http.ResponseWriter = c.Writer
	for {
		wrapper, ok := underlying.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			break
		}
		underlying = wrapper.Unwrap()
	}
	controller := http.NewResponseController(underlying)
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = controller.SetWriteDeadline(time.Now())
		close(finished)
	})
	budget, _ := c.Get(budgetKey)
	shared, _ := budget.(*transfer.Budget)
	manager, _ := c.Get("download.config")
	cfg, _ := manager.(*config.ConfigManager)
	original := c.Writer
	c.Writer = &transferWriter{ResponseWriter: original, ctx: ctx, transfer: t, controller: controller,
		budget: shared, config: cfg, limited: limited}
	return func() {
		interrupted := recover()
		var flushErr error
		if interrupted == nil && original.Written() && (original.Status() == 200 || original.Status() == 206) {
			// Flush net/http's final buffered bytes while cancellation and the
			// deadline still apply. Returning first would leave that write bare.
			_ = controller.SetWriteDeadline(t.WriteDeadline())
			flushErr = ctx.Err()
			if flushErr == nil {
				flushErr = controller.Flush()
			}
		}
		if !stop() {
			<-finished
		}
		_ = controller.SetWriteDeadline(time.Time{})
		c.Writer = original
		if interrupted != nil {
			panic(interrupted)
		}
		if flushErr != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

type transferWriter struct {
	httpx.ResponseWriter
	ctx          context.Context
	transfer     *transfer.Transfer
	controller   *http.ResponseController
	budget       *transfer.Budget
	config       *config.ConfigManager
	limited      bool
	lastDeadline time.Time
}

func (w *transferWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *transferWriter) updateWriteDeadline() {
	deadline := w.transfer.WriteDeadline()
	if w.lastDeadline.IsZero() || deadline.Before(w.lastDeadline) || deadline.Sub(w.lastDeadline) >= 250*time.Millisecond {
		_ = w.controller.SetWriteDeadline(deadline)
		w.lastDeadline = deadline
	}
}

func (w *transferWriter) Write(data []byte) (int, error) {
	written := 0
	for len(data) > 0 {
		if err := w.ctx.Err(); err != nil {
			return written, err
		}
		rate := int64(0)
		if w.limited && w.budget != nil && w.config != nil && (w.Status() == 200 || w.Status() == 206) {
			rate = w.config.DownloadRateBytes()
		}
		var n int
		if rate > 0 {
			n = min(len(data), transfer.WriteChunk)
			w.transfer.WaitBudget()
			var err error
			n, err = w.budget.Take(w.ctx, n, w.config.DownloadRateBytes)
			w.transfer.ResumeBudget()
			if err != nil {
				return written, err
			}
			// Reset cached deadline after budget wait since remaining window changed.
			w.lastDeadline = time.Time{}
		} else {
			n = min(len(data), 256*1024)
		}
		if err := w.ctx.Err(); err != nil {
			return written, err
		}
		w.updateWriteDeadline()
		if err := w.ctx.Err(); err != nil {
			return written, err
		}
		n, err := w.ResponseWriter.Write(data[:n])
		written += n
		data = data[n:]
		if n > 0 {
			w.transfer.Progress()
		}
		if err != nil {
			return written, err
		}
		if n == 0 {
			return written, io.ErrShortWrite
		}
	}
	return written, nil
}
func (w *transferWriter) WriteString(value string) (int, error) { return w.Write([]byte(value)) }

// Gin exposes flushing; deadlines must also bound a buffered final flush.
func (w *transferWriter) Flush() {
	if w.ctx.Err() != nil {
		return
	}
	_ = w.controller.SetWriteDeadline(w.transfer.WriteDeadline())
	if w.ctx.Err() != nil {
		return
	}
	w.ResponseWriter.Flush()
}
