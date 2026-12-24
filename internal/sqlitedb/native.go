//go:build sqlite_native && cgo

package sqlitedb

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"strings"

	"github.com/mattn/go-sqlite3"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const Implementation = "mattn/go-sqlite3"
const driverName = "filecodebox_sqlite_native"

func init() {
	sql.Register(driverName, nativeDriver{})
}

func Open(dsn string) gorm.Dialector {
	return sqlite.New(sqlite.Config{DriverName: driverName, DSN: dsn})
}

type nativeDriver struct{}

func (nativeDriver) Open(dsn string) (driver.Conn, error) {
	name, query, hasQuery := strings.Cut(dsn, "?")
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, fmt.Errorf("SQLite DSN: %w", err)
	}
	// Keep the existing portable DSN options. Native-only options must not
	// silently change behavior when switching implementations.
	for key := range params {
		if strings.HasPrefix(key, "_") && key != "_pragma" && key != "_time_format" && key != "_txlock" {
			return nil, fmt.Errorf("SQLite DSN option %q is not portable; use _pragma for connection settings", key)
		}
	}
	if format := params.Get("_time_format"); format != "" && format != "sqlite" {
		return nil, fmt.Errorf("unsupported SQLite _time_format %q", format)
	}
	pragmas := params["_pragma"]
	params.Del("_pragma")
	params.Del("_time_format")
	if hasQuery {
		name += "?" + params.Encode()
	}
	native := sqlite3.SQLiteDriver{ConnectHook: func(conn *sqlite3.SQLiteConn) error {
		if err := conn.RegisterFunc("fcb_lower", lower, true); err != nil {
			return err
		}
		for _, pragma := range pragmas {
			if _, err := conn.Exec("PRAGMA "+pragma, nil); err != nil {
				return err
			}
		}
		for _, enforced := range []string{
			"PRAGMA busy_timeout = 5000",
			"PRAGMA synchronous = NORMAL",
			"PRAGMA cache_size = -4096",
		} {
			if _, err := conn.Exec(enforced, nil); err != nil {
				return err
			}
		}
		return nil
	}}
	return native.Open(name)
}
