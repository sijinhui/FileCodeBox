package repository

import (
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"filecodebox/internal/passkey"
	"gorm.io/gorm"
)

func TestEmergencyAtomicConsumption(t *testing.T) {
	db, err := InitDB(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	conn, _ := db.DB()
	defer conn.Close()
	issue := func() string {
		code, err := IssueEmergency(db)
		if err != nil {
			t.Fatal(err)
		}
		return passkey.CodeHash(code)
	}
	first, current := issue(), issue()
	if CheckEmergency(db, first) || !CheckEmergency(db, current) || ConsumeEmergency(db, first) == nil {
		t.Fatal("reissue did not replace code")
	}
	rollback := errors.New("simulated persistence failure")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := ConsumeEmergency(tx, current); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) || !CheckEmergency(db, current) {
		t.Fatal("failed registration consumed code")
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if db.Transaction(func(tx *gorm.DB) error { return ConsumeEmergency(tx, current) }) == nil {
				wins.Add(1)
			}
		})
	}
	wg.Wait()
	if wins.Load() != 1 || CheckEmergency(db, current) {
		t.Fatal("code must succeed exactly once")
	}
	expired := issue()
	if err := db.Exec("UPDATE key_values SET value=json_set(value,'$.expires',0) WHERE key=?", emergencyKey).Error; err != nil {
		t.Fatal(err)
	}
	if CheckEmergency(db, expired) || ConsumeEmergency(db, expired) == nil {
		t.Fatal("expired code accepted")
	}
}
