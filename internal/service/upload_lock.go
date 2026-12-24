package service

import (
	"context"
	"sync"
)

type uploadLock struct {
	mu    sync.Mutex
	users int
}

type initLockHeldKey struct{}

var uploads = struct {
	sync.Mutex
	locks map[string]*uploadLock
}{locks: make(map[string]*uploadLock)}

// withInitLockHeld marks that the caller already owns lockUpload("init:"+identity)
// outside any database transaction (for example InitCollection pre-locking sorted
// member identities before opening SQLite).
func withInitLockHeld(ctx context.Context, identity string) context.Context {
	return context.WithValue(ctx, initLockHeldKey{}, identity)
}

func lockUploadInit(ctx context.Context, identity string) func() {
	if held, _ := ctx.Value(initLockHeldKey{}).(string); held == identity {
		return func() {}
	}
	return lockUpload("init:" + identity)
}

// lockUpload 串行化初始化与控制操作。分片写入由独立协调器控制，
// 不在读取正文或存储 I/O 期间占用此锁。释放最后一个使用者时回收锁。
func lockUpload(id string) func() {
	uploads.Lock()
	lock := uploads.locks[id]
	if lock == nil {
		lock = &uploadLock{}
		uploads.locks[id] = lock
	}
	lock.users++
	uploads.Unlock()
	lock.mu.Lock()
	return func() {
		lock.mu.Unlock()
		uploads.Lock()
		defer uploads.Unlock()
		lock.users--
		if lock.users == 0 {
			delete(uploads.locks, id)
		}
	}
}
