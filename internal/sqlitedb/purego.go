//go:build !sqlite_native

package sqlitedb

import (
	"database/sql/driver"
	"net/url"
	"strings"

	gosqlite "github.com/glebarez/go-sqlite"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

const Implementation = "glebarez/modernc"

func init() {
	gosqlite.MustRegisterDeterministicScalarFunction("fcb_lower", 1, func(_ *gosqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return lower(args[0]), nil
	})
}

// Open applies connection-local settings through the DSN, including connections
// created later by database/sql after an idle connection is closed.
func Open(dsn string) gorm.Dialector {
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	suffix := separator +
		"_pragma=" + url.QueryEscape("busy_timeout(5000)") +
		"&_pragma=" + url.QueryEscape("synchronous(NORMAL)") +
		"&_pragma=" + url.QueryEscape("cache_size(-4096)")
	return sqlite.Open(dsn + suffix)
}
