// Package assets contains the release version and the built Vue themes.
package assets

import (
	"embed"
	"strings"
)

//go:embed VERSION
var version string

var Version = strings.TrimSpace(version)

// all: includes Vite's underscore-prefixed helper modules.
//
//go:embed all:themes
var Themes embed.FS
