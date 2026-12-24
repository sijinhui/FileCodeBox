package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"filecodebox/internal/model"
	"filecodebox/internal/service"
	"filecodebox/pkg/token"
)

func TestShareEventsHTTPPrivateAuthority(t *testing.T) {
	for _, base := range []string{"/", "/box/"} {
		t.Run(base, func(t *testing.T) {
			a := newUploadHTTPAppAt(t, base, nil)
			key := "m1." + strings.Repeat("d", 64)
			ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), key)
			code, err := service.CreateTextShare(ctx, a.db, a.cfg.Get(), "private", 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			access, err := service.CreateDownloadClaim(ctx, a.db, code, "")
			if err != nil {
				t.Fatal(err)
			}
			read, err := service.OpenClaimDownload(ctx, a.db, a.driver, code, access.Token, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := read.Activate(); err != nil {
				t.Fatal(err)
			}
			read.Close()
			call := func(path, management, admin string) *httptest.ResponseRecorder {
				req := httptest.NewRequest("GET", base+path, nil)
				req.RemoteAddr = a.ip
				req.Header.Set("X-Management-Token", management)
				if admin != "" {
					req.Header.Set("Authorization", "Bearer "+admin)
				}
				out := httptest.NewRecorder()
				a.engine.ServeHTTP(out, req)
				return out
			}
			for _, foreign := range []string{"", code, access.Token, "m1." + strings.Repeat("b", 64)} {
				if out := call("api/ext/shares/current/events", foreign, ""); out.Code != 404 {
					t.Fatalf("foreign: %d", out.Code)
				}
			}
			out := call("api/ext/shares/current/events", key, "")
			var result struct{ Detail service.ShareEventPage }
			if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || out.Code != 200 || len(result.Detail.Events) != 1 || out.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("private events %d %s %v", out.Code, out.Body.String(), err)
			}
			if strings.Contains(out.Body.String(), key) || strings.Contains(out.Body.String(), access.Token) {
				t.Fatal("leaked credential")
			}
			if out := call("api/ext/collections/manage/events", key, ""); out.Code != 404 {
				t.Fatal("single credential crossed to collection")
			}
			if out := call("api/ext/shares/current/events?before=invalid", key, ""); out.Code != 400 {
				t.Fatal("invalid cursor accepted")
			}
			path := "admin/file/events?id=" + strconv.Itoa(int(access.File.ID))
			if out := call(path, key, ""); out.Code != 401 {
				t.Fatalf("management credential gained admin: %d", out.Code)
			}
			admin, _, err := token.CreateAdminToken(a.cfg.Get().JWTSecret, 3600)
			if err != nil {
				t.Fatal(err)
			}
			if out := call(path, "", admin); out.Code != 200 {
				t.Fatalf("admin %d %s", out.Code, out.Body.String())
			}
			if out := call(path+"&collection_id=foreign", "", admin); out.Code != 400 {
				t.Fatal("ambiguous subject accepted")
			}
		})
	}
}

// Reject only the central directory, after member bytes have been accepted.
type centralDirectoryFailure struct{ *httptest.ResponseRecorder }

func (w *centralDirectoryFailure) Write(data []byte) (int, error) {
	if index := bytes.Index(data, []byte{'P', 'K', 1, 2}); index >= 0 {
		n, _ := w.ResponseRecorder.Write(data[:index])
		return n, errors.New("injected central directory failure")
	}
	return w.ResponseRecorder.Write(data)
}

func TestShareEventsZIPCentralDirectoryFailureAndSuccessfulRetry(t *testing.T) {
	a := newUploadHTTPAppAt(t, "/", nil)
	key := "m1." + strings.Repeat("e", 64)
	ctx := service.WithManagementCredential(service.WithUploadCredential(context.Background(), uploadHTTPCapability(t)), key)
	input := service.CollectionInput{ExpireValue: 1, ExpireStyle: "day", Files: []service.CollectionFileInput{
		{Name: "a.txt", Size: 4, Capability: uploadHTTPCapability(t)},
		{Name: "b.txt", Size: 4, Capability: uploadHTTPCapability(t)},
	}}
	collection, err := service.InitCollection(ctx, a.db, a.cfg.Get(), a.driver, input)
	if err != nil {
		t.Fatal(err)
	}
	for index, member := range collection.Members {
		child := service.WithUploadCredential(context.Background(), input.Files[index].Capability)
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
	path := "/api/ext/collections/zip?code=" + collection.Code + "&publication_id=" + collection.ID
	func() {
		defer func() {
			if recovered := recover(); recovered != http.ErrAbortHandler {
				t.Fatalf("central directory did not abort: %v", recovered)
			}
		}()
		req := httptest.NewRequest("GET", path, nil)
		req.RemoteAddr = a.ip
		a.engine.ServeHTTP(&centralDirectoryFailure{httptest.NewRecorder()}, req)
	}()
	page, err := service.ManagedShareEvents(a.db, key, true, 0)
	if err != nil || len(page.Events) != 4 || page.Events[0].Kind != "transfer_interrupted" || page.Events[0].Mode != "zip" {
		t.Fatalf("failed archive events: %+v %v", page, err)
	}
	for _, event := range page.Events {
		if event.Kind == "transfer_completed" {
			t.Fatal("incomplete ZIP reported success")
		}
	}
	if out := a.call("GET", path, "", "", nil); out.Code != 200 {
		t.Fatal(out.Body.String())
	}
	page, err = service.ManagedShareEvents(a.db, key, true, 0)
	if err != nil || page.Events[0].Kind != "transfer_completed" {
		t.Fatalf("successful retry events: %+v %v", page, err)
	}
	var file model.FileCode
	if err := a.db.First(&file, "collection_id = ?", collection.ID).Error; err != nil {
		t.Fatal(err)
	}
	member, err := service.AdminShareEvents(a.db, file.ID, "", 0)
	if err != nil || len(member.Events) != 2 || member.Events[0].Kind != "claim_activated" {
		t.Fatalf("member claims: %+v %v", member, err)
	}
}
