package webui

import "embed"

// FS holds the built React frontend copied by `make desktop-web`.
//
//go:embed all:dist
var FS embed.FS
