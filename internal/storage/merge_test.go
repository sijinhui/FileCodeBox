package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type trackedReader struct {
	io.Reader
	closed *atomic.Int32
}

func (r trackedReader) Close() error { r.closed.Add(1); return nil }

func TestMergeReceiverFailureClosesSourceAndReturns(t *testing.T) {
	var closed atomic.Int32
	started := make(chan struct{})
	done := make(chan error, 1)
	want := errors.New("receiver rejected upload")
	hash := sha256.Sum256([]byte("abcdef"))
	go func() {
		_, err := MergeStream(context.Background(), 1, 6, map[int]string{0: hex.EncodeToString(hash[:])}, func(int) (io.ReadCloser, error) {
			close(started)
			return trackedReader{Reader: strings.NewReader("abcdef"), closed: &closed}, nil
		}, func(io.Reader) error {
			<-started
			return want
		})
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, want) || closed.Load() != 1 {
			t.Fatalf("error=%v closed=%d", err, closed.Load())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("merge producer remained blocked after receiver failure")
	}
}

func TestMergeIntegrityErrorReachesReceiverBeforeEOF(t *testing.T) {
	var receiverError error
	_, err := MergeStream(context.Background(), 1, 4, map[int]string{0: strings.Repeat("0", 64)}, func(int) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("data")), nil
	}, func(reader io.Reader) error {
		_, receiverError = io.Copy(io.Discard, reader)
		return receiverError
	})
	if err == nil || receiverError == nil || !strings.Contains(receiverError.Error(), "hash mismatch") {
		t.Fatalf("invalid data committed at EOF: result=%v receiver=%v", err, receiverError)
	}
}
