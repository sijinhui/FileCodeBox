package repository

import "gorm.io/gorm"

// SQLite table rebuilds temporarily remove file_codes. Drop only our cross-table
// triggers inside the migration transaction, then recreate after all tables exist.
// A failed migration restores both the old schema and its triggers atomically.
func dropPickupRegistry(db *gorm.DB) error {
	for _, name := range []string{"pickup_file_insert", "pickup_file_update", "pickup_reserve_insert"} {
		if err := db.Exec("DROP TRIGGER IF EXISTS " + name).Error; err != nil {
			return err
		}
	}
	return nil
}

// File codes and pending codes form one namespace. Triggers protect all SQL
// writers, including the legacy form/NAS/admin routes, without fake files.
func InstallPickupRegistry(db *gorm.DB) error {
	for _, statement := range []string{
		`CREATE TRIGGER IF NOT EXISTS pickup_file_insert BEFORE INSERT ON file_codes
		 WHEN EXISTS (SELECT 1 FROM pickup_reservations WHERE code=NEW.code AND upload_id != COALESCE(NEW.upload_id,''))
		 BEGIN SELECT RAISE(ABORT,'pickup code is reserved'); END`,
		`CREATE TRIGGER IF NOT EXISTS pickup_file_update BEFORE UPDATE OF code ON file_codes
		 WHEN EXISTS (SELECT 1 FROM pickup_reservations WHERE code=NEW.code AND upload_id != COALESCE(NEW.upload_id,''))
		 BEGIN SELECT RAISE(ABORT,'pickup code is reserved'); END`,
		`CREATE TRIGGER IF NOT EXISTS pickup_reserve_insert BEFORE INSERT ON pickup_reservations
		 WHEN EXISTS (SELECT 1 FROM file_codes WHERE code=NEW.code)
		 BEGIN SELECT RAISE(ABORT,'pickup code is occupied'); END`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			return err
		}
	}
	return nil
}
