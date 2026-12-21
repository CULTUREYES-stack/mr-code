// Package web embeds the Nod phone web app (index.html, app.css, app.js,
// manifest.webmanifest, the home-screen icons and the self-hosted fonts)
// into Mr. Code's binary and hands the files to the Nod daemon's HTTP layer.
//
// The files live beside this file in internal/nod/web so the package embeds
// its own directory and the daemon imports one stable path:
// github.com/CULTUREYES-stack/mr-code/internal/nod/web.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.css app.js manifest.webmanifest icons fonts
var embedded embed.FS

// FS returns the phone web app files rooted at this folder: "index.html",
// "app.js", "app.css", "manifest.webmanifest", "icons/icon-192.png",
// "icons/icon-512.png", "icons/icon-maskable-512.png",
// "icons/apple-touch-icon.png", "icons/cultureyes-mark-96.png",
// "fonts/instrument-sans.woff2" and "fonts/geist-mono.woff2".
func FS() fs.FS { return embedded }
