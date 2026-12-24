package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/storage"
)

type listedObject struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int    `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

// 本地 HTTP 协议夹具验证真实 MinIO SDK 的 v2/v4、multipart 和错误传播，无云账户。
func TestS3HTTPFileAndChunkLifecycle(t *testing.T) {
	for _, version := range []string{"v2", "v4"} {
		t.Run(version, func(t *testing.T) {
			var lock sync.Mutex
			objects := map[string][]byte{}
			parts := map[string]map[int][]byte{}
			denyRead := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				wantPrefix := "AWS4-HMAC-SHA256 "
				if version == "v2" {
					wantPrefix = "AWS "
				}
				if !strings.HasPrefix(r.Header.Get("Authorization"), wantPrefix) {
					t.Errorf("wrong %s authorization header", version)
					w.WriteHeader(403)
					return
				}
				lock.Lock()
				defer lock.Unlock()
				key := strings.TrimPrefix(r.URL.Path, "/review-bucket/")
				query := r.URL.Query()
				w.Header().Set("Content-Type", "application/xml")
				failure := func(status int, code string) {
					w.WriteHeader(status)
					_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>injected failure</Message></Error>", code)
				}
				if r.Method == "GET" && denyRead && key == "denied.txt" {
					failure(403, "AccessDenied")
					return
				}
				switch {
				case r.Method == "POST" && query.Has("uploads"):
					parts[key] = map[int][]byte{}
					_, _ = fmt.Fprintf(w, "<InitiateMultipartUploadResult><Bucket>review-bucket</Bucket><Key>%s</Key><UploadId>fixture-upload</UploadId></InitiateMultipartUploadResult>", key)
				case r.Method == "PUT":
					var source io.Reader = r.Body
					if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
						source = httputil.NewChunkedReader(r.Body)
					}
					body, err := io.ReadAll(source)
					if err != nil {
						failure(400, "InvalidRequest")
						return
					}
					if query.Get("uploadId") != "" {
						number, _ := strconv.Atoi(query.Get("partNumber"))
						parts[key][number] = body
					} else {
						objects[key] = body
					}
					w.Header().Set("ETag", `"fixture-etag"`)
				case r.Method == "POST" && query.Get("uploadId") != "":
					var indexes []int
					for number := range parts[key] {
						indexes = append(indexes, number)
					}
					sort.Ints(indexes)
					var body []byte
					for _, number := range indexes {
						body = append(body, parts[key][number]...)
					}
					objects[key] = body
					delete(parts, key)
					_, _ = fmt.Fprintf(w, "<CompleteMultipartUploadResult><Location>fixture</Location><Bucket>review-bucket</Bucket><Key>%s</Key><ETag>fixture-etag</ETag></CompleteMultipartUploadResult>", key)
				case r.Method == "GET" && query.Get("list-type") == "2":
					result := struct {
						XMLName     xml.Name       `xml:"ListBucketResult"`
						Name        string         `xml:"Name"`
						Prefix      string         `xml:"Prefix"`
						IsTruncated bool           `xml:"IsTruncated"`
						Contents    []listedObject `xml:"Contents"`
					}{Name: "review-bucket", Prefix: query.Get("prefix")}
					for name, body := range objects {
						if strings.HasPrefix(name, result.Prefix) {
							result.Contents = append(result.Contents, listedObject{Key: name, LastModified: "2026-10-08T00:00:00.000Z", ETag: "fixture-etag", Size: len(body), StorageClass: "STANDARD"})
						}
					}
					_ = xml.NewEncoder(w).Encode(result)
				case r.Method == "HEAD" || r.Method == "GET":
					body, exists := objects[key]
					if !exists {
						failure(404, "NoSuchKey")
						return
					}
					w.Header().Set("Content-Type", "application/octet-stream")
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					w.Header().Set("Last-Modified", time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC).Format(http.TimeFormat))
					w.Header().Set("ETag", `"fixture-etag"`)
					if r.Method == "GET" {
						_, _ = w.Write(body)
					}
				case r.Method == "DELETE":
					if query.Get("uploadId") != "" {
						delete(parts, key)
					} else {
						delete(objects, key)
					}
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected S3 request %s %s", r.Method, r.URL)
					failure(400, "InvalidRequest")
				}
			}))
			defer server.Close()
			cfg := config.DefaultDynamicConfig()
			cfg.S3EndpointURL, cfg.S3BucketName, cfg.S3RegionName = server.URL, "review-bucket", "us-east-1"
			cfg.S3AccessKeyID, cfg.S3SecretAccessKey, cfg.S3AddressingStyle, cfg.S3SignatureVersion = "fixture-access", "fixture-secret", "path", version
			driver, err := NewDriver(cfg)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			for name, body := range map[string]string{"payload.txt": "payload", "empty.txt": "", "denied.txt": "denied"} {
				if err := driver.SaveFile(ctx, strings.NewReader(body), name, "text/plain"); err != nil {
					t.Fatal(err)
				}
				object, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: name})
				if err != nil {
					t.Fatal(err)
				}
				read, readErr := io.ReadAll(object.Stream)
				_ = object.Close()
				if readErr != nil || string(read) != body || object.ContentSize != int64(len(body)) {
					t.Fatalf("S3 upload/download differs: %q %v", read, readErr)
				}
			}
			lock.Lock()
			denyRead = true
			lock.Unlock()
			if _, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: "denied.txt"}); err == nil {
				t.Fatal("GET error deferred until after the caller consumes usage")
			}
			if _, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: "missing.txt"}); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing object error lost its type: %v", err)
			}
			signed, err := driver.GeneratePresignedUploadURL(ctx, "payload.txt", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			parsed, _ := url.Parse(signed)
			if version == "v2" && parsed.Query().Get("AWSAccessKeyId") == "" || version == "v4" && parsed.Query().Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" {
				t.Fatal("presign ignored the signature version")
			}
			records := map[int]string{}
			for i, part := range []string{"abcd", "ef"} {
				hash := sha256.Sum256([]byte(part))
				records[i] = hex.EncodeToString(hash[:])
				if err := driver.SaveChunk(ctx, "s3-upload", i, []byte(part), records[i], "nested/final.txt"); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := driver.MergeChunks(ctx, "s3-upload", 2, 4, "nested/final.txt", records); err != nil {
				t.Fatal(err)
			}
			if err := driver.CleanChunks(ctx, "s3-upload", "nested/final.txt"); err != nil {
				t.Fatal(err)
			}
			if err := driver.DeleteFile(ctx, storage.StoredFile{UUIDFileName: "payload.txt"}); err != nil {
				t.Fatal(err)
			}
			if exists, err := driver.FileExists(ctx, "payload.txt"); err != nil || exists {
				t.Fatalf("delete not observed: %v", err)
			}
			lock.Lock()
			defer lock.Unlock()
			if string(objects["nested/final.txt"]) != "abcdef" || len(parts) != 0 {
				t.Fatal("merge changed data or retained a multipart upload")
			}
			for key := range objects {
				if strings.Contains(key, "/chunks/") {
					t.Fatal("chunk cleanup left objects")
				}
			}
		})
	}
}

func TestS3MergeChunksServerSideCopyAndPathValidation(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	var lock sync.Mutex
	objects := map[string][]byte{}
	parts := map[string]map[int][]byte{}
	copyCalls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lock.Lock()
		defer lock.Unlock()
		key := strings.TrimPrefix(r.URL.Path, "/review-bucket/")
		query := r.URL.Query()
		w.Header().Set("Content-Type", "application/xml")
		switch {
		case r.Method == "POST" && query.Has("uploads"):
			parts[key] = map[int][]byte{}
			_, _ = fmt.Fprintf(w, "<InitiateMultipartUploadResult><Bucket>review-bucket</Bucket><Key>%s</Key><UploadId>copy-upload</UploadId></InitiateMultipartUploadResult>", key)
		case r.Method == "PUT" && query.Get("uploadId") != "" && r.Header.Get("X-Amz-Copy-Source") != "":
			copyCalls++
			if r.Header.Get("X-Amz-Copy-Source-If-Match") == "" {
				t.Error("expected X-Amz-Copy-Source-If-Match header on CopyObjectPart")
			}
			srcPath, err := url.PathUnescape(r.Header.Get("X-Amz-Copy-Source"))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			srcKey := strings.TrimPrefix(strings.TrimPrefix(srcPath, "/"), "review-bucket/")
			srcBody, ok := objects[srcKey]
			if !ok {
				w.WriteHeader(404)
				return
			}
			number, _ := strconv.Atoi(query.Get("partNumber"))
			parts[key][number] = append([]byte(nil), srcBody...)
			_, _ = io.WriteString(w, `<CopyPartResult><ETag>"copied-part-etag"</ETag><LastModified>2026-12-19T00:00:00.000Z</LastModified></CopyPartResult>`)
		case r.Method == "PUT":
			var source io.Reader = r.Body
			if strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") {
				source = httputil.NewChunkedReader(r.Body)
			}
			body, err := io.ReadAll(source)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			objects[key] = body
			w.Header().Set("ETag", `"part-etag-`+strconv.Itoa(len(body))+`"`)
		case r.Method == "POST" && query.Get("uploadId") != "":
			var indexes []int
			for number := range parts[key] {
				indexes = append(indexes, number)
			}
			sort.Ints(indexes)
			var merged []byte
			for _, number := range indexes {
				merged = append(merged, parts[key][number]...)
			}
			objects[key] = merged
			delete(parts, key)
			_, _ = fmt.Fprintf(w, "<CompleteMultipartUploadResult><Location>fixture</Location><Bucket>review-bucket</Bucket><Key>%s</Key><ETag>final-etag</ETag></CompleteMultipartUploadResult>", key)
		case r.Method == "GET":
			body, ok := objects[key]
			if !ok {
				w.WriteHeader(404)
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code><Message>missing</Message></Error>")
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.Header().Set("Last-Modified", time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC).Format(http.TimeFormat))
			w.Header().Set("ETag", `"part-etag-`+strconv.Itoa(len(body))+`"`)
			_, _ = w.Write(body)
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
			w.WriteHeader(400)
		}
	}))
	defer server.Close()

	cfg := config.DefaultDynamicConfig()
	cfg.S3EndpointURL, cfg.S3BucketName, cfg.S3RegionName = server.URL, "review-bucket", "us-east-1"
	cfg.S3AccessKeyID, cfg.S3SecretAccessKey, cfg.S3AddressingStyle, cfg.S3SignatureVersion = "acc", "sec", "path", "v4"
	driver, err := NewDriver(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// 1. ValidatePath / ValidateUploadID enforcement across S3 methods.
	if err := driver.SaveFile(ctx, strings.NewReader("x"), "../escape.txt", ""); err == nil {
		t.Fatal("SaveFile accepted traversal path")
	}
	if err := driver.DeleteFile(ctx, storage.StoredFile{UUIDFileName: "../escape.txt"}); err == nil {
		t.Fatal("DeleteFile accepted traversal path")
	}
	if _, err := driver.GetFileURL(ctx, storage.StoredFile{UUIDFileName: "../escape.txt"}); err == nil {
		t.Fatal("GetFileURL accepted traversal path")
	}
	if _, err := driver.GetFileResponse(ctx, storage.StoredFile{UUIDFileName: "../escape.txt"}); err == nil {
		t.Fatal("GetFileResponse accepted traversal path")
	}
	if _, err := driver.GeneratePresignedUploadURL(ctx, "../escape.txt", time.Minute); err == nil {
		t.Fatal("GeneratePresignedUploadURL accepted traversal path")
	}
	if _, err := driver.FileExists(ctx, "../escape.txt"); err == nil {
		t.Fatal("FileExists accepted traversal path")
	}
	if err := driver.SaveChunk(ctx, "../bad", 0, []byte("a"), "h", "ok/file.bin"); err == nil {
		t.Fatal("SaveChunk accepted invalid uploadID")
	}
	if err := driver.SaveChunk(ctx, "valid-id", 0, []byte("a"), "h", "../escape.bin"); err == nil {
		t.Fatal("SaveChunk accepted invalid savePath")
	}

	// 2. 5 MiB chunks merge via server-side CopyObjectPart with 0 TMPDIR spool files.
	part0 := make([]byte, s3MinMultipartCopySize)
	for i := range part0 {
		part0[i] = byte(i % 251)
	}
	part1 := []byte("s3-server-side-copy-tail")
	sum0 := sha256.Sum256(part0)
	sum1 := sha256.Sum256(part1)
	records := map[int]string{
		0: hex.EncodeToString(sum0[:]),
		1: hex.EncodeToString(sum1[:]),
	}
	if err := driver.SaveChunk(ctx, "s3-copy-id", 0, part0, records[0], "nested/assembled.bin"); err != nil {
		t.Fatal(err)
	}
	if err := driver.SaveChunk(ctx, "s3-copy-id", 1, part1, records[1], "nested/assembled.bin"); err != nil {
		t.Fatal(err)
	}
	_, gotHash, err := driver.MergeChunks(ctx, "s3-copy-id", 2, s3MinMultipartCopySize, "nested/assembled.bin", records)
	if err != nil {
		t.Fatalf("server-side CopyObjectPart merge failed: %v", err)
	}

	whole := sha256.New()
	whole.Write(part0)
	whole.Write(part1)
	wantHash := hex.EncodeToString(whole.Sum(nil))
	if gotHash != wantHash {
		t.Fatalf("whole hash mismatch: got %s, want %s", gotHash, wantHash)
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatalf("server-side merge should not touch TMPDIR: entries=%v err=%v", entries, err)
	}
	lock.Lock()
	defer lock.Unlock()
	if copyCalls != 2 {
		t.Fatalf("expected 2 CopyObjectPart calls, got %d", copyCalls)
	}
	merged := objects["nested/assembled.bin"]
	if len(merged) != len(part0)+len(part1) || !strings.HasSuffix(string(merged), string(part1)) {
		t.Fatalf("merged object length=%d mismatch", len(merged))
	}
}
