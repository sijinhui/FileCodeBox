package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"filecodebox/internal/model"
)

func TestPublicationNoteUnicodeAndLegacyTrust(t *testing.T) {
	for _, value := range []string{"", "  <script>alert(1)</script>\r\n中文\r😀  ", strings.Repeat("😀", 1000)} {
		got, err := NormalizePublicNote(value)
		if err != nil || strings.ContainsRune(got, '\r') {
			t.Fatalf("normalization: %q %v", got, err)
		}
	}
	for _, value := range []string{strings.Repeat("😀", 1001), string([]byte{0xff})} {
		if _, err := NormalizePublicNote(value); !errors.Is(err, ErrPublicNote) {
			t.Fatalf("invalid note accepted: %v", err)
		}
	}
	if string(appendPublicNote([]byte("legacy-hash-input"), "")) != "legacy-hash-input" {
		t.Fatal("empty note changed legacy hash")
	}
	file := model.FileCode{FileHash: strings.Repeat("a", 64)}
	if TrustedFileChecksum(&file) != nil {
		t.Fatal("inferred trust from legacy hex")
	}
	file.HashSource = ServerSHA256Source
	if TrustedFileChecksum(&file) == nil {
		t.Fatal("valid trusted SHA unavailable")
	}
	for _, other := range []model.FileCode{
		{FileHash: file.FileHash, HashSource: ServerSHA256Source, FilePath: LocalRefMarker},
		{FileHash: file.FileHash, HashSource: ServerSHA256Source, Text: new(string)},
		{FileHash: strings.Repeat("A", 64), HashSource: ServerSHA256Source},
		{FileHash: strings.Repeat("x", 64), HashSource: ServerSHA256Source},
	} {
		if TrustedFileChecksum(&other) != nil {
			t.Fatal("untrusted value accepted")
		}
	}
}

func TestPublicationMetadataUploadPathsAndImmutableRetries(t *testing.T) {
	for _, kind := range []string{"form", "managed-form", "proxy", "chunk"} {
		t.Run(kind, func(t *testing.T) {
			db, driver, cfg := safeUploadFixture(t)
			ctx := uploadTestContext(t)
			body := strings.Repeat("abcdef", 180)
			note := " <b>plain text</b>\r\n😀 "
			var code string
			var err error
			switch kind {
			case "form", "managed-form":
				if kind == "managed-form" {
					ctx = WithManagementCredential(ctx, "m1."+strings.Repeat("a", 64))
				}
				code, _, err = CreateFileShare(ctx, db, cfg, driver, "校验 & name.txt", strings.NewReader(body), int64(len(body)), "text/plain", 2, "count", note)
			case "proxy":
				init, e := InitPresignUpload(ctx, db, cfg, driver, "test.txt", int64(len(body)), 2, "count", note)
				if e != nil {
					t.Fatal(e)
				}
				if _, e = InitPresignUpload(ctx, db, cfg, driver, "test.txt", int64(len(body)), 2, "count", "changed"); !errors.Is(e, ErrUploadConflict) {
					t.Fatalf("init changed note: %v", e)
				}
				code, err = CommitProxyUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: init.UploadID}, strings.NewReader(body), int64(len(body)), "text/plain")
				if _, e = ConfirmDirectUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: init.UploadID}, ""); !errors.Is(e, ErrUploadConflict) {
					t.Fatalf("ready changed note: %v", e)
				}
				if replay, e := ConfirmDirectUpload(ctx, db, cfg, driver, &model.PresignUploadSession{UploadID: init.UploadID}); e != nil || replay != code {
					t.Fatalf("omitted replay: %s %v", replay, e)
				}
			case "chunk":
				init, e := InitChunkUpload(ctx, db, cfg, "test.txt", int64(len(body)), 1024, "untrusted-resume-fingerprint", note)
				if e != nil {
					t.Fatal(e)
				}
				replay, e := InitChunkUpload(ctx, db, cfg, "test.txt", int64(len(body)), 1024, "untrusted-resume-fingerprint", strings.ReplaceAll(note, "\r\n", "\n"))
				if e != nil || replay.UploadID != init.UploadID {
					t.Fatalf("normalized replay: %v", e)
				}
				if _, e = InitChunkUpload(ctx, db, cfg, "test.txt", int64(len(body)), 1024, "untrusted-resume-fingerprint", "changed"); !errors.Is(e, ErrUploadConflict) {
					t.Fatalf("init changed note: %v", e)
				}
				for i, start := 0, 0; start < len(body); i, start = i+1, start+1024 {
					if _, _, e := UploadChunk(ctx, db, cfg, driver, init.UploadID, i, strings.NewReader(body[start:min(start+1024, len(body))])); e != nil {
						t.Fatal(e)
					}
				}
				if _, _, e = CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 2, "count", ""); !errors.Is(e, ErrUploadConflict) {
					t.Fatalf("complete changed note: %v", e)
				}
				code, _, err = CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 2, "count", note)
				if _, _, e = CompleteChunkUpload(ctx, db, cfg, driver, init.UploadID, 2, "count", "changed"); !errors.Is(e, ErrUploadConflict) {
					t.Fatalf("ready changed note: %v", e)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			file, err := GetCodeFileByCode(db, code, true)
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256([]byte(body))
			checksum := TrustedFileChecksum(file)
			if checksum == nil || checksum.Value != hex.EncodeToString(sum[:]) || file.PublicNote != " <b>plain text</b>\n😀 " {
				t.Fatalf("wrong publication metadata: %+v %+v", file, checksum)
			}
			for i := 0; i < 3; i++ {
				_ = BuildFileMetadata(file)
			}
			var stored model.FileCode
			if err := db.First(&stored, file.ID).Error; err != nil || stored.UsedCount != 0 || stored.ExpiredCount != 2 {
				t.Fatalf("metadata consumed share: %+v %v", stored, err)
			}
		})
	}
}

func TestPublicationCollectionMetadataWaitsForEntireSet(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	ctx := WithManagementCredential(uploadTestContext(t), "m1."+strings.Repeat("b", 64))
	input := collectionInput(t)
	input.PublicNote = "parent only\r\n😀"
	status, err := InitCollection(ctx, db, cfg, driver, input)
	if err != nil {
		t.Fatal(err)
	}
	changed := input
	changed.PublicNote = "changed"
	if _, err := InitCollection(ctx, db, cfg, driver, changed); !errors.Is(err, ErrUploadConflict) {
		t.Fatal(err)
	}
	for i := range input.Files {
		finishCollectionMember(t, ctx, db, driver, cfg, input, status, i)
		waiting, err := PublicCollection(db, status.Code, status.ID)
		if err != nil {
			t.Fatal(err)
		}
		encoded, _ := json.Marshal(waiting)
		if strings.Contains(string(encoded), "public_note") || strings.Contains(string(encoded), "checksum") {
			t.Fatalf("unpublished metadata leak: %s", encoded)
		}
	}
	if _, err := PublishCollection(ctx, db, cfg, ""); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("changed publish: %v", err)
	}
	ready, err := PublishCollection(ctx, db, cfg, input.PublicNote)
	if err != nil || ready.PublicNote != "parent only\n😀" {
		t.Fatalf("ready note: %+v %v", ready, err)
	}
	if _, err := PublishCollection(ctx, db, cfg, "changed"); !errors.Is(err, ErrUploadConflict) {
		t.Fatalf("ready changed publish: %v", err)
	}
	ready, err = PublicCollection(db, status.Code, status.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range ready.Members {
		file, err := GetCodeFileByCode(db, member.Code, true)
		if err != nil || file.PublicNote != "" || member.Checksum == nil || member.Checksum.Value != "3a6eb0790f39ac87c94f3856b2dd2c5d110e6811602261a9a923d3bb23adc8b7" {
			t.Fatalf("member metadata: %+v %v", member, err)
		}
	}
}

func TestPublicationEmptyNotePreservesOriginalInitHash(t *testing.T) {
	db, driver, cfg := safeUploadFixture(t)
	for _, kind := range []string{"chunk", "proxy"} {
		ctx := uploadTestContext(t)
		var params []byte
		var id string
		if kind == "chunk" {
			init, err := InitChunkUpload(ctx, db, cfg, "test.txt", 4, 1024, "fingerprint")
			if err != nil {
				t.Fatal(err)
			}
			id = init.UploadID
			params, _ = json.Marshal([]interface{}{"test.txt", int64(4), 1024, "fingerprint"})
		} else {
			init, err := InitPresignUpload(ctx, db, cfg, driver, "test.txt", 4, 1, "day")
			if err != nil {
				t.Fatal(err)
			}
			id = init.UploadID
			params, _ = json.Marshal([]interface{}{"test.txt", int64(4), 1, "day"})
		}
		var state model.UploadSession
		if err := db.WithContext(context.Background()).Where("upload_id = ?", id).Take(&state).Error; err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(params)
		if state.InitHash != hex.EncodeToString(digest[:]) {
			t.Fatal("legacy no-note hash changed")
		}
	}
}
