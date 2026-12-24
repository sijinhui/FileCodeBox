package service

import (
	"context"
	"database/sql"
	"sync"

	"gorm.io/gorm"
)

type deliveryOperation struct {
	db     *sql.DB
	id     uint
	cancel context.CancelFunc
}

var deliveryOperations = struct {
	sync.Mutex
	active map[*deliveryOperation]struct{}
}{active: make(map[*deliveryOperation]struct{})}

// Register before reading a request body. Revocation does not wait for the
// upload control mutex: its transaction wins first, then this interrupts I/O.
func BeginDeliveryOperation(ctx context.Context, db *gorm.DB) (context.Context, func()) {
	auth, present := DeliveryAuthorizationFrom(ctx)
	if !present {
		return ctx, func() {}
	}
	conn, err := db.DB()
	if err != nil {
		return ctx, func() {}
	}
	ctx, cancel := context.WithDeadline(ctx, auth.Deadline)
	op := &deliveryOperation{db: conn, id: auth.ID, cancel: cancel}
	deliveryOperations.Lock()
	deliveryOperations.active[op] = struct{}{}
	deliveryOperations.Unlock()
	return ctx, func() {
		cancel()
		deliveryOperations.Lock()
		delete(deliveryOperations.active, op)
		deliveryOperations.Unlock()
	}
}

func cancelDeliveryOperations(db *gorm.DB, id uint) {
	conn, err := db.DB()
	if err != nil {
		return
	}
	deliveryOperations.Lock()
	defer deliveryOperations.Unlock()
	for operation := range deliveryOperations.active {
		if operation.db == conn && operation.id == id {
			operation.cancel()
		}
	}
}
