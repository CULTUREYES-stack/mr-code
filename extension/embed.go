// Package extension holds Mr. Code's browser extension, so the program can
// put it where the owner's browser loads it from.
package extension

import "embed"

//go:embed manifest.json worker.js icons
var Files embed.FS
