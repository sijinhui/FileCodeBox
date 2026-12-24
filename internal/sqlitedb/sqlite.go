// Package sqlitedb selects the SQLite implementation explicitly at build time.
// Plain builds use glebarez/modernc; sqlite_native selects mattn with CGO.
package sqlitedb

import "strings"

// lower keeps the existing search semantics, including empty text for SQL NULL,
// numbers and blobs. SQLite's built-in lower only converts ASCII.
func lower(value any) string {
	text, _ := value.(string)
	return strings.ToLower(text)
}
