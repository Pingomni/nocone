// Package web embeds the built frontend into the Go binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

// UI returns the built web app.
func UI() (fs.FS, error) {
	return fs.Sub(dist, "dist")
}
