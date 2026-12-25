// Package examples holds rule sets to start from.
package examples

import "embed"

// Files are the rule sets.
//
//go:embed *.rules
var Files embed.FS
