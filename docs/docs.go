// Package docs holds the texts that both people and models read.
package docs

import _ "embed" // for the guide

// Language describes the rule language.
//
//go:embed language.md
var Language string
