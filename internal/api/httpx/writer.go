package httpx

import (
	"io"
	"net/http"
)

const noWritten = -1

// ResponseWriter wraps http.ResponseWriter with status and byte-count tracking
// while preserving Unwrap() for net/http.ResponseController.
type ResponseWriter interface {
	http.ResponseWriter
	Status() int
	Size() int
	Written() bool
	WriteHeaderNow()
	WriteString(string) (int, error)
	Flush()
	Unwrap() http.ResponseWriter
}

type responseWriter struct {
	http.ResponseWriter
	size   int
	status int
}

func newResponseWriter(w http.ResponseWriter) *responseWriter {
	return &responseWriter{
		ResponseWriter: w,
		size:           noWritten,
		status:         http.StatusOK,
	}
}

func (w *responseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *responseWriter) Status() int {
	return w.status
}

func (w *responseWriter) Size() int {
	return w.size
}

func (w *responseWriter) Written() bool {
	return w.size != noWritten
}

func (w *responseWriter) WriteHeader(code int) {
	if code <= 0 {
		return
	}
	if w.Written() {
		return
	}
	w.status = code
	w.size = 0
	w.ResponseWriter.WriteHeader(code)
}

func (w *responseWriter) WriteHeaderNow() {
	if !w.Written() {
		w.size = 0
		w.ResponseWriter.WriteHeader(w.status)
	}
}

func (w *responseWriter) Write(data []byte) (int, error) {
	w.WriteHeaderNow()
	n, err := w.ResponseWriter.Write(data)
	w.size += n
	return n, err
}

func (w *responseWriter) WriteString(s string) (int, error) {
	w.WriteHeaderNow()
	n, err := io.WriteString(w.ResponseWriter, s)
	w.size += n
	return n, err
}

func (w *responseWriter) Flush() {
	w.WriteHeaderNow()
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}
