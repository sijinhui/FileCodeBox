package service

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"filecodebox/internal/config"
	"filecodebox/internal/model"

	"gorm.io/gorm"
)

const (
	MaxChunkRequests    = 8
	MaxChunkBufferBytes = 32 * 1024 * 1024
	ChunkWriteTimeout   = 2 * time.Minute
	chunkDrainTimeout   = 30 * time.Second
)

var (
	ErrUploadBusy     = errors.New("上传请求繁忙，请稍后重试")
	ErrChunkTempQuota = errors.New("分片暂存空间预留已达到上限，请稍后重试或联系管理员")
)

type chunkCoordinatorKey struct {
	db *sql.DB
	id string
}

type chunkCoordinator struct {
	mu        sync.Mutex
	writers   map[int]*ChunkWrite
	exclusive bool
	drained   chan struct{}
	users     int // guarded by chunkCoordinators, not mu
}

var chunkCoordinators = struct {
	sync.Mutex
	entries map[chunkCoordinatorKey]*chunkCoordinator
}{entries: make(map[chunkCoordinatorKey]*chunkCoordinator)}

var chunkBuffers = struct {
	sync.Mutex
	requests int
	bytes    int64
}{}

func retainChunkCoordinator(db *gorm.DB, id string) (*chunkCoordinator, func(), error) {
	conn, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	key := chunkCoordinatorKey{conn, id}
	chunkCoordinators.Lock()
	entry := chunkCoordinators.entries[key]
	if entry == nil {
		entry = &chunkCoordinator{writers: make(map[int]*ChunkWrite), drained: make(chan struct{})}
		close(entry.drained)
		chunkCoordinators.entries[key] = entry
	}
	entry.users++
	chunkCoordinators.Unlock()
	return entry, func() {
		chunkCoordinators.Lock()
		defer chunkCoordinators.Unlock()
		entry.users--
		if entry.users == 0 {
			delete(chunkCoordinators.entries, key)
		}
	}, nil
}

func chunkParallelism(value int) int {
	if value == 2 || value == 4 {
		return value
	}
	return 1
}

// ChunkWrite owns admission from before request-body reads through durable
// confirmation. Different indices may write together; the same index cannot.
// Callers must Close after every outcome, including malformed HTTP bodies.
type ChunkWrite struct {
	ctx          context.Context
	cancel       context.CancelFunc
	db           *gorm.DB
	cfg          config.DynamicConfig
	session      *model.UploadChunk
	index        int
	expected     int64
	entry        *chunkCoordinator
	drop         func()
	stopDelivery func()
	once         sync.Once
}

func (w *ChunkWrite) Context() context.Context { return w.ctx }
func (w *ChunkWrite) ExpectedSize() int64      { return w.expected }

func BeginChunkWrite(ctx context.Context, db *gorm.DB, cfg config.DynamicConfig, id string, index int) (*ChunkWrite, error) {
	ctx, stopDelivery := BeginDeliveryOperation(ctx, db)
	entry, drop, err := retainChunkCoordinator(db, id)
	if err != nil {
		stopDelivery()
		return nil, err
	}
	accepted := false
	defer func() {
		if !accepted {
			stopDelivery()
			drop()
		}
	}()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	state, session, current, expected, err := checkChunkUpload(ctx, db, cfg, id, index)
	if err != nil {
		return nil, err
	}
	if entry.exclusive || entry.writers[index] != nil || len(entry.writers) >= chunkParallelism(state.MaxParallelism) {
		return nil, ErrUploadBusy
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	chunkBuffers.Lock()
	if chunkBuffers.requests >= MaxChunkRequests || expected+1 > MaxChunkBufferBytes-chunkBuffers.bytes {
		chunkBuffers.Unlock()
		return nil, ErrUploadBusy
	}
	chunkBuffers.requests++
	chunkBuffers.bytes += expected + 1
	chunkBuffers.Unlock()
	deadline := minTime(time.Now().Add(ChunkWriteTimeout), state.IdleExpiresAt, state.AbsoluteExpiresAt)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	write := &ChunkWrite{ctx: ctx, cancel: cancel, db: db, cfg: current, session: session,
		index: index, expected: expected, entry: entry, drop: drop, stopDelivery: stopDelivery}
	if len(entry.writers) == 0 {
		entry.drained = make(chan struct{})
	}
	entry.writers[index] = write
	accepted = true
	return write, nil
}

func minTime(first time.Time, rest ...time.Time) time.Time {
	for _, value := range rest {
		if value.Before(first) {
			first = value
		}
	}
	return first
}

func (w *ChunkWrite) Close() {
	w.once.Do(func() {
		w.cancel()
		w.stopDelivery()
		w.entry.mu.Lock()
		delete(w.entry.writers, w.index)
		if len(w.entry.writers) == 0 {
			close(w.entry.drained)
		}
		w.entry.mu.Unlock()
		chunkBuffers.Lock()
		chunkBuffers.requests--
		chunkBuffers.bytes -= w.expected + 1
		chunkBuffers.Unlock()
		w.drop()
	})
}

type chunkBarrier struct {
	entry   *chunkCoordinator
	drop    func()
	drained <-chan struct{}
}

// Control operations already hold lockUpload. Writers never acquire that lock.
// Revocation must be persisted before calling with abort=true. Late writers
// then fail the durable state check even if cleanup has to wait for them.
func blockChunkWrites(db *gorm.DB, id string, abort bool) (*chunkBarrier, error) {
	entry, drop, err := retainChunkCoordinator(db, id)
	if err != nil {
		return nil, err
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if entry.exclusive || (!abort && len(entry.writers) != 0) {
		drop()
		return nil, ErrUploadBusy
	}
	entry.exclusive = true
	if abort {
		for _, writer := range entry.writers {
			writer.cancel()
		}
	}
	return &chunkBarrier{entry: entry, drop: drop, drained: entry.drained}, nil
}

func (b *chunkBarrier) close() {
	b.entry.mu.Lock()
	b.entry.exclusive = false
	b.entry.mu.Unlock()
	b.drop()
}

func (b *chunkBarrier) wait(ctx context.Context) bool {
	select {
	case <-b.drained:
		return true
	default:
	}
	ctx, cancel := context.WithTimeout(ctx, chunkDrainTimeout)
	defer cancel()
	select {
	case <-b.drained:
		return true
	case <-ctx.Done():
		return false
	}
}

// This budget is independent of the published-file quota. A session reserves
// all its fragments plus a possible merge output before any bytes are accepted.
// The session metadata is also the cleanup authority for pre-v2 uploads.
func reserveChunkTemp(tx *gorm.DB, size, configuredLimit int64) error {
	limit := configuredLimit
	if limit <= 0 {
		limit = config.DefaultDynamicConfig().ChunkTempLimit
	}
	var used int64
	if err := tx.Model(&model.UploadChunk{}).Where("chunk_index = -1").
		Select("COALESCE(SUM(temp_reserved_bytes), 0)").Scan(&used).Error; err != nil {
		return err
	}
	if used > limit || size > (limit-used)/2 {
		return ErrChunkTempQuota
	}
	return nil
}
