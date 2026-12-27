// Package ownskills holds the skills that ship with Mr. Code.
package ownskills

import "embed"

//go:embed */*.md
var Files embed.FS
