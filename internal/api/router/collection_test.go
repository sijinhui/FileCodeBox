package router_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"filecodebox/internal/storage"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"filecodebox/internal/service"
)

func TestCollectionHTTPZipNamesRangeAndRevocation(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			parent := uploadHTTPCapability(t)
			manager := "m1." + strings.Repeat("e", 64)
			input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []service.CollectionFileInput{
				{Name: "../same.txt", Size: 4, Fingerprint: "a", Capability: uploadHTTPCapability(t)},
				{Name: "../same.txt", Size: 4, Fingerprint: "b", Capability: uploadHTTPCapability(t)},
			}}
			body, _ := json.Marshal(input)
			req := httptest.NewRequest("POST", base+"api/ext/collections", bytes.NewReader(body))
			req.RemoteAddr = a.ip
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Upload-Protocol", "2")
			req.Header.Set("X-Upload-Token", parent)
			req.Header.Set("X-Management-Token", manager)
			out := httptest.NewRecorder()
			a.engine.ServeHTTP(out, req)
			if out.Code != 200 {
				t.Fatal(out.Body.String())
			}
			var result struct {
				Detail service.CollectionStatus `json:"detail"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			collection := result.Detail
			management := func(method, state string, claims int) {
				t.Helper()
				response := deliveryCall(a, method, base+"api/ext/collections/manage", "", nil, map[string]string{"X-Management-Token": manager})
				var payload struct {
					Detail struct {
						ID        string `json:"id"`
						State     string `json:"state"`
						UsedCount int    `json:"used_count"`
					} `json:"detail"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || response.Code != 200 {
					t.Fatalf("collection management HTTP %d: %v", response.Code, err)
				}
				if payload.Detail.ID != collection.ID || payload.Detail.State != state || payload.Detail.UsedCount != claims {
					t.Fatalf("collection management identity/state/count mismatch: %+v", payload.Detail)
				}
			}
			management("GET", "uploading", 0)
			zipPath := base + "api/ext/collections/zip?code=" + collection.Code + "&publication_id=" + collection.ID
			if before := a.call("GET", zipPath, "", "", nil); before.Code == 200 {
				t.Fatal("pending ZIP exposed")
			}
			for i, member := range collection.Members {
				ctx := service.WithUploadCredential(context.Background(), input.Files[i].Capability)
				if _, _, err := service.UploadChunk(ctx, a.db, a.cfg.Get(), a.driver, member.UploadID, 0, strings.NewReader("data")); err != nil {
					t.Fatal(err)
				}
				if _, _, err := service.CompleteChunkUpload(ctx, a.db, a.cfg.Get(), a.driver, member.UploadID, 1, "day"); err != nil {
					t.Fatal(err)
				}
			}
			ctx := service.WithUploadCredential(context.Background(), parent)
			if _, err := service.PublishCollection(ctx, a.db, a.cfg.Get()); err != nil {
				t.Fatal(err)
			}
			management("GET", "ready", 0)
			out = a.call("GET", zipPath, "", "", nil)
			if out.Code != 200 {
				t.Fatal(out.Body.String())
			}
			archive, err := zip.NewReader(bytes.NewReader(out.Body.Bytes()), int64(out.Body.Len()))
			if err != nil {
				t.Fatal(err)
			}
			if len(archive.File) != 2 || archive.File[0].Name == archive.File[1].Name {
				t.Fatal("missing or duplicate ZIP entries")
			}
			for _, file := range archive.File {
				if strings.ContainsAny(file.Name, "/\\") || file.Method != zip.Store {
					t.Fatalf("unsafe ZIP entry %s", file.Name)
				}
				reader, err := file.Open()
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(reader)
				reader.Close()
				if err != nil || string(data) != "data" {
					t.Fatalf("ZIP data %q %v", data, err)
				}
			}
			req = httptest.NewRequest("GET", zipPath, nil)
			req.Header.Set("Range", "bytes=0-3")
			req.RemoteAddr = a.ip
			out = httptest.NewRecorder()
			a.engine.ServeHTTP(out, req)
			if out.Code != 416 {
				t.Fatalf("ZIP range %d", out.Code)
			}
			management("DELETE", "revoked", 2)
			management("GET", "revoked", 2)
			if after := a.call("GET", zipPath, "", "", nil); after.Code == 200 {
				t.Fatal("revoked ZIP exposed")
			}
		})
	}
}

type collectionFailingRead struct {
	storage.Driver
	opens, failAt int
}

func (d *collectionFailingRead) GetFileResponse(ctx context.Context, file storage.StoredFile) (*storage.StoredDownload, error) {
	d.opens++
	if d.opens == d.failAt {
		return nil, errors.New("injected collection source failure")
	}
	return d.Driver.GetFileResponse(ctx, file)
}

func TestCollectionZIPSourceFailureAbortsAndReleasesSlots(t *testing.T) {
	var source *collectionFailingRead
	a := newUploadHTTPAppAt(t, "/", func(driver storage.Driver) storage.Driver {
		source = &collectionFailingRead{Driver: driver}
		return source
	})
	ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), "m1."+strings.Repeat("f", 64))
	input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []service.CollectionFileInput{
		{Name: "a.txt", Size: 4, Capability: uploadHTTPCapability(t)}, {Name: "b.txt", Size: 4, Capability: uploadHTTPCapability(t)},
	}}
	collection, err := service.InitCollection(ctx, a.db, a.cfg.Get(), a.driver, input)
	if err != nil {
		t.Fatal(err)
	}
	for i, member := range collection.Members {
		child := service.WithUploadCredential(context.Background(), input.Files[i].Capability)
		if _, _, err := service.UploadChunk(child, a.db, a.cfg.Get(), a.driver, member.UploadID, 0, strings.NewReader("data")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := service.CompleteChunkUpload(child, a.db, a.cfg.Get(), a.driver, member.UploadID, 1, "day"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := service.PublishCollection(ctx, a.db, a.cfg.Get()); err != nil {
		t.Fatal(err)
	}
	url := "/api/ext/collections/zip?code=" + collection.Code + "&publication_id=" + collection.ID
	for attempt := 0; attempt < 3; attempt++ {
		source.opens = 0
		// Admission stats both members first; fail the second streaming open.
		source.failAt = 4
		out := httptest.NewRecorder()
		func() {
			defer func() {
				if recovered := recover(); recovered != http.ErrAbortHandler {
					t.Fatalf("partial ZIP did not abort: %v", recovered)
				}
			}()
			req := httptest.NewRequest("GET", url, nil)
			req.RemoteAddr = a.ip
			a.engine.ServeHTTP(out, req)
		}()
		if _, err := zip.NewReader(bytes.NewReader(out.Body.Bytes()), int64(out.Body.Len())); err == nil {
			t.Fatal("failed source produced a complete ZIP")
		}
	}
	source.opens = 0
	source.failAt = 0
	out := a.call("GET", url, "", "", nil)
	if out.Code != 200 {
		t.Fatalf("failed ZIP leaked slots: %d %s", out.Code, out.Body.String())
	}
	if _, err := zip.NewReader(bytes.NewReader(out.Body.Bytes()), int64(out.Body.Len())); err != nil {
		t.Fatal(err)
	}
}
