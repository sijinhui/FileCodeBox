package opendal

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"testing"

	"filecodebox/internal/storage"
)

func TestOpenDALRoundTrip(t *testing.T) {
	root, _ := json.Marshal(t.TempDir())
	d, err := NewDriver(map[string]json.RawMessage{"opendal_scheme": json.RawMessage(`"fs"`), "opendal_fs_root": root})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := t.Context()
	const key = "share/data/id/test.txt"
	records := map[int]string{}
	for i, data := range []string{"abc", "de"} {
		records[i] = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		if err := d.SaveChunk(ctx, "sample", i, []byte(data), records[i], key); err != nil {
			t.Fatal(err)
		}
	}
	_, sum, err := d.MergeChunks(ctx, "sample", 2, 3, key, records)
	if err != nil || sum != fmt.Sprintf("%x", sha256.Sum256([]byte("abcde"))) {
		t.Fatalf("merge: %s %v", sum, err)
	}
	if err := d.CleanChunks(ctx, "sample", key); err != nil {
		t.Fatal(err)
	}
	f := storage.StoredFile{UUIDFileName: key}
	obj, err := d.GetFileResponse(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(obj.Stream)
	obj.Close()
	if err != nil || string(data) != "abcde" {
		t.Fatal(string(data), err)
	}
	if err := d.DeleteFile(ctx, f); err != nil {
		t.Fatal(err)
	}
	if ok, err := d.FileExists(ctx, key); ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := d.DeleteFile(ctx, storage.StoredFile{UUIDFileName: "../escape"}); err == nil {
		t.Fatal("accepted invalid path")
	}
}
