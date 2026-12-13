// Package blipwatch holds the files both versions share: the page (HTML, CSS, JavaScript) and
// the coastline, in shared/. They are built into the Go binary from there, and the Python
// version reads the same folder, so there is one copy (docs/DECISIONS.md D58).
package blipwatch

import (
	"embed"
	"io/fs"
)

//go:embed shared/page
var files embed.FS

// Coastline is the packaged coastline, as the page reads it from /api/coastline.
//
//go:embed shared/coastline_nordic.json
var Coastline []byte

// Static returns the page's files: index.html, the scripts and the style sheet.
func Static() (fs.FS, error) {
	return fs.Sub(files, "shared/page")
}
