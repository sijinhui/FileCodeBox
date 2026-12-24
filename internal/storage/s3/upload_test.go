package s3

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"filecodebox/internal/config"
)

type failedUploadReader struct{}

func (failedUploadReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestS3StreamingUploadBoundsAndFailures(t *testing.T) {
	const partSize = int64(5 * 1024 * 1024)
	for _, version := range []string{"v2", "v4"} {
		for _, scenario := range []string{"small", "empty", "chunk", "multipart", "too_large", "read_error", "cancel", "part_error", "complete_error"} {
			t.Run(version+"/"+scenario, func(t *testing.T) {
				tmp := t.TempDir()
				t.Setenv("TMPDIR", tmp)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var mutex sync.Mutex
				var parts [][]byte
				var object []byte
				created, committed, aborted := 0, 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mutex.Lock()
					defer mutex.Unlock()
					prefix := "AWS4-HMAC-SHA256 "
					if version == "v2" {
						prefix = "AWS "
					}
					if !strings.HasPrefix(r.Header.Get("Authorization"), prefix) {
						t.Errorf("signature version changed: %s", version)
					}
					w.Header().Set("Content-Type", "application/xml")
					fail := func(code string) {
						w.WriteHeader(400)
						_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>injected failure</Message></Error>", code)
					}
					switch {
					case r.Method == "POST" && r.URL.Query().Has("uploads"):
						created++
						_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><Bucket>review-bucket</Bucket><Key>object.bin</Key><UploadId>bounded-upload</UploadId></InitiateMultipartUploadResult>")
					case r.Method == "PUT":
						var source io.Reader = r.Body
						length := r.ContentLength
						if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
							source = httputil.NewChunkedReader(r.Body)
							length, _ = strconv.ParseInt(r.Header.Get("X-Amz-Decoded-Content-Length"), 10, 64)
						}
						if length < 0 || length > 32*1024*1024 {
							fail("InvalidRequest")
							return
						}
						// Use one sized fixture buffer. ReadAll's growing buffers add
						// unrelated heap and race shadow memory to the SDK regression.
						body := make([]byte, int(length))
						_, err := io.ReadFull(source, body)
						var extra [1]byte
						end, endErr := source.Read(extra[:])
						if err != nil || end != 0 || endErr != io.EOF {
							fail("InvalidRequest")
							return
						}
						sum := md5.Sum(body)
						if r.Header.Get("Content-MD5") != base64.StdEncoding.EncodeToString(sum[:]) {
							t.Error("part body does not match its MD5 checksum")
						}
						if scenario == "chunk" && r.Header.Get("X-Amz-Meta-Chunk-Hash") != "fixture-hash" {
							t.Error("known-length upload lost chunk metadata")
						}
						if r.URL.Query().Get("uploadId") == "" {
							object = body
							committed++
						} else {
							if scenario == "part_error" {
								fail("InvalidRequest")
								return
							}
							parts = append(parts, body)
							if scenario == "cancel" {
								cancel()
							}
						}
						w.Header().Set("ETag", `"verified-part"`)
					case r.Method == "POST" && r.URL.Query().Get("uploadId") != "":
						if scenario == "complete_error" {
							fail("InvalidPart")
							return
						}
						var completion struct {
							Parts []struct {
								Number int `xml:"PartNumber"`
							} `xml:"Part"`
						}
						if err := xml.NewDecoder(r.Body).Decode(&completion); err != nil || len(completion.Parts) != len(parts) {
							t.Error("multipart completion lost a part")
						}
						for i, part := range parts {
							if i < len(completion.Parts) && completion.Parts[i].Number != i+1 {
								t.Error("multipart completion reordered data")
							}
							object = append(object, part...)
						}
						parts = nil
						committed++
						_, _ = io.WriteString(w, "<CompleteMultipartUploadResult><Bucket>review-bucket</Bucket><Key>object.bin</Key><ETag>verified</ETag></CompleteMultipartUploadResult>")
					case r.Method == "DELETE" && r.URL.Query().Get("uploadId") != "":
						aborted++
						parts = nil
						w.WriteHeader(204)
					default:
						t.Errorf("unexpected request: %s %s", r.Method, r.URL)
						fail("InvalidRequest")
					}
				}))
				defer server.Close()
				cfg := config.DefaultDynamicConfig()
				cfg.S3EndpointURL, cfg.S3BucketName, cfg.S3RegionName = server.URL, "review-bucket", "us-east-1"
				cfg.S3AccessKeyID, cfg.S3SecretAccessKey = "fixture-access", "fixture-secret"
				cfg.S3SignatureVersion, cfg.S3AddressingStyle = version, "path"
				driver, err := NewDriver(cfg)
				if err != nil {
					t.Fatal(err)
				}
				payload := []byte("payload")
				if scenario == "empty" {
					payload = nil
				} else if scenario == "chunk" {
					payload = bytes.Repeat([]byte("a"), 20*1024*1024)
				} else if scenario != "small" {
					payload = bytes.Repeat([]byte("a"), int(partSize)+19)
				}
				var source io.Reader = bytes.NewReader(payload)
				if scenario == "read_error" {
					source = io.MultiReader(source, failedUploadReader{})
				}
				maxSize := s3MaxObjectSize
				if scenario == "too_large" {
					maxSize = int64(len(payload)) - 1
				}
				var before, after runtime.MemStats
				if scenario == "chunk" {
					runtime.ReadMemStats(&before)
					err = driver.SaveChunk(ctx, "sized-upload", 0, payload, "fixture-hash", "nested/object.bin")
					runtime.ReadMemStats(&after)
					if after.TotalAlloc-before.TotalAlloc > 160*1024*1024 {
						t.Errorf("known-length chunk allocated %d bytes", after.TotalAlloc-before.TotalAlloc)
					}
				} else if scenario == "small" || scenario == "empty" {
					runtime.ReadMemStats(&before)
					err = driver.SaveFile(ctx, source, "object.bin", "")
					runtime.ReadMemStats(&after)
					if after.TotalAlloc-before.TotalAlloc > 32*1024*1024 {
						t.Errorf("tiny S3 upload allocated %d bytes", after.TotalAlloc-before.TotalAlloc)
					}
				} else {
					err = driver.saveStream(ctx, source, "object.bin", "", partSize, maxSize)
				}
				failure := scenario != "small" && scenario != "empty" && scenario != "multipart" && scenario != "chunk"
				if (err != nil) != failure {
					t.Fatalf("upload error: %v; expected failure=%v", err, failure)
				}
				if scenario == "read_error" && !errors.Is(err, io.ErrUnexpectedEOF) || scenario == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatalf("source error was not preserved: %v", err)
				}
				entries, err := os.ReadDir(tmp)
				if err != nil || len(entries) != 0 {
					t.Fatalf("S3 spool was not cleaned up: %v, %v", entries, err)
				}
				mutex.Lock()
				defer mutex.Unlock()
				if failure {
					if created != 1 || committed != 0 || aborted != 1 || len(parts) != 0 {
						t.Fatalf("failed upload retained data: created=%d committed=%d aborted=%d parts=%d", created, committed, aborted, len(parts))
					}
				} else if committed != 1 || aborted != 0 || !bytes.Equal(object, payload) {
					t.Fatal("uploaded object differs or was aborted after success")
				}
			})
		}
	}
}
