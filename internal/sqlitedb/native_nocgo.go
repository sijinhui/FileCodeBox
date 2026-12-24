//go:build sqlite_native && !cgo

package sqlitedb

// Fail during compilation instead of shipping mattn's runtime stub.
var _ = sqlite_native_requires_CGO_ENABLED_1
