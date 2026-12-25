// Package ui holds the built web interface.
package ui

import "embed"

// Dist is empty, apart from a marker, until "make ui" has run.
//
//go:embed all:dist
var Dist embed.FS
