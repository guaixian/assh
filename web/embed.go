// Package web embeds the single-page console so assh ships as one binary.
package web

import "embed"

//go:embed index.html app.css app.js theme.js vendor
var FS embed.FS
