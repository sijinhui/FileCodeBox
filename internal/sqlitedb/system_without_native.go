//go:build libsqlite3 && !sqlite_native

package sqlitedb

// A system-library tag must never silently keep the pure-Go driver.
var _ = libsqlite3_requires_sqlite_native
