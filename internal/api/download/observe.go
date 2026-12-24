package download

import (
	"context"
	"net/http"
	"strconv"

	"filecodebox/internal/api/httpx"
	"filecodebox/internal/service"
)

// Defer this before Wrap: Wrap must flush the final buffered bytes first.
// A flush failure propagates as a panic and is recorded as interruption.
func Observe(c *httpx.Context, ctx context.Context, observation *service.TransferObservation) func() {
	original := c.Writer
	writer := &eventWriter{ResponseWriter: original, observation: observation, head: c.Request.Method == http.MethodHead}
	c.Writer = writer
	return func() {
		interrupted := recover()
		failed, _ := c.Get("download.send-failed")
		complete := interrupted == nil && !writer.failed && failed != true && ctx.Err() == nil
		if length, err := strconv.ParseInt(original.Header().Get("Content-Length"), 10, 64); err == nil && length >= 0 && writer.bytes != length {
			complete = false
		}
		observation.Finish(writer.bytes, complete)
		c.Writer = original
		if interrupted != nil {
			panic(interrupted)
		}
	}
}

type eventWriter struct {
	httpx.ResponseWriter
	observation *service.TransferObservation
	head        bool
	bytes       int64
	failed      bool
}

func (w *eventWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *eventWriter) start(status int) {
	if !w.head && (status == 200 || status == 206) {
		w.observation.Start(status)
	}
}
func (w *eventWriter) WriteHeader(status int) {
	w.start(status)
	w.ResponseWriter.WriteHeader(status)
}
func (w *eventWriter) Write(data []byte) (int, error) {
	w.start(w.Status())
	n, err := w.ResponseWriter.Write(data)
	w.bytes += int64(n)
	if err != nil || n != len(data) {
		w.failed = true
	}
	return n, err
}
func (w *eventWriter) WriteString(data string) (int, error) { return w.Write([]byte(data)) }
