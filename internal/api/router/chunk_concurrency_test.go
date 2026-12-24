package router_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/service"
)

type notifiedChunkBody struct {
	io.ReadCloser
	started chan struct{}
	once    sync.Once
}

func (body *notifiedChunkBody) Read(p []byte) (int, error) {
	body.once.Do(func() { close(body.started) })
	return body.ReadCloser.Read(p)
}

func TestChunkHTTPCancellationInterruptsAStalledRequestBody(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.init(t, owner)
	if result := a.part(t, init.UploadID, owner, 0, "abcd"); result.Code != 200 {
		t.Fatal(result.Body.String())
	}
	reading := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = &notifiedChunkBody{ReadCloser: r.Body, started: reading}
		a.engine.ServeHTTP(w, r)
	}))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", server.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	prefix := "--stall\r\nContent-Disposition: form-data; name=\"chunk\"; filename=\"part\"\r\n\r\n"
	ending := "\r\n--stall--\r\n"
	request := fmt.Sprintf("POST /chunk/upload/chunk/%s/1 HTTP/1.1\r\nHost: test\r\nContent-Type: multipart/form-data; boundary=stall\r\nContent-Length: %d\r\nX-Upload-Protocol: 2\r\nX-Upload-Token: %s\r\n\r\n", init.UploadID, len(prefix)+2+len(ending), owner)
	if _, err := io.WriteString(conn, request+prefix+"e"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reading:
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP body was not admitted")
	}
	ctx, cancel := context.WithTimeout(service.WithUploadCredential(t.Context(), owner), 2*time.Second)
	defer cancel()
	if err := service.CancelUpload(ctx, a.db, a.driver, init.UploadID); err != nil {
		t.Fatal(err)
	}
	state, err := service.GetUploadStatus(ctx, a.db, init.UploadID)
	if err != nil || state.State != service.UploadCancelled || state.CleanupPending {
		t.Fatalf("stalled HTTP body kept cancellation blocked: %+v %v", state, err)
	}
}

func TestChunkHTTPRejectsBusyBeforeReadingMultipart(t *testing.T) {
	a := newUploadHTTPApp(t)
	if _, err := a.cfg.Update(map[string]interface{}{"chunk_parallelism": 1}); err != nil {
		t.Fatal(err)
	}
	owner := uploadHTTPCapability(t)
	init := a.init(t, owner)
	ctx := service.WithUploadCredential(t.Context(), owner)
	permit, err := service.BeginChunkWrite(ctx, a.db, a.cfg.Get(), init.UploadID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer permit.Close()
	body := &observedUploadBody{}
	response := a.call("POST", "/chunk/upload/chunk/"+init.UploadID+"/0", owner, "multipart/form-data; boundary=x", body)
	if response.Code != 429 || response.Header().Get("Retry-After") == "" || body.reads != 0 || !strings.Contains(response.Body.String(), "UPLOAD_BUSY") {
		t.Fatalf("read before admission: status=%d reads=%d body=%s", response.Code, body.reads, response.Body.String())
	}
}

func TestChunkHTTPValidatesCompleteMultipartBeforeConfirmation(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	init := a.init(t, owner)
	for _, malformed := range []string{"extra-part", "truncated-boundary", "short", "long", "wrong-field"} {
		t.Run(malformed, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			field := "chunk"
			if malformed == "wrong-field" {
				field = "other"
			}
			part, err := writer.CreateFormFile(field, "part")
			if err != nil {
				t.Fatal(err)
			}
			data := "abcd"
			if malformed == "short" {
				data = "abc"
			}
			if malformed == "long" {
				data = "abcde"
			}
			if _, err := io.WriteString(part, data); err != nil {
				t.Fatal(err)
			}
			if malformed == "extra-part" {
				if err := writer.WriteField("ignored", "x"); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			payload := body.Bytes()
			if malformed == "truncated-boundary" {
				payload = payload[:len(payload)-8]
			}
			response := a.call("POST", fmt.Sprintf("/chunk/upload/chunk/%s/0", init.UploadID), owner, writer.FormDataContentType(), bytes.NewReader(payload))
			if response.Code != 400 {
				t.Fatalf("malformed multipart accepted: %d %s", response.Code, response.Body.String())
			}
			state := uploadHTTPStatus(t, a.call("GET", "/chunk/upload/status/"+init.UploadID, owner, "", nil))
			if len(state.ConfirmedChunks) != 0 {
				t.Fatal("malformed body confirmed a part")
			}
		})
	}
	if response := a.part(t, init.UploadID, owner, 0, "abcd"); response.Code != 200 {
		t.Fatalf("failure leaked permit: %d %s", response.Code, response.Body.String())
	}
}

type countedChunkInput struct {
	io.Reader
	bytes int
}

func (r *countedChunkInput) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.bytes += n
	return n, err
}

func TestChunkHTTPBoundsMultipartHeadersIndependentlyOfFileSize(t *testing.T) {
	a := newUploadHTTPApp(t)
	owner := uploadHTTPCapability(t)
	plan := uploadHTTPStatus(t, a.call("POST", "/chunk/upload/init/", owner, "application/json", strings.NewReader(
		fmt.Sprintf(`{"file_name":"headers.bin","file_size":%d,"chunk_size":%d}`, service.MaxChunkSize, service.MaxChunkSize))))
	payload := "--headers\r\nContent-Disposition: form-data; name=\"chunk\"; filename=\"part\"\r\nX-Padding: " + strings.Repeat("x", 512*1024) + "\r\n\r\nx\r\n--headers--\r\n"
	body := &countedChunkInput{Reader: strings.NewReader(payload)}
	response := a.call("POST", "/chunk/upload/chunk/"+plan.UploadID+"/0", owner, "multipart/form-data; boundary=headers", body)
	if response.Code != 400 || body.bytes > 64*1024 {
		t.Fatalf("oversized MIME headers escaped their budget: status=%d bytes=%d", response.Code, body.bytes)
	}
}
