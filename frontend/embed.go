package frontend

import "embed"

// DistFS embeds the built Vite SPA assets for single-binary serving.
//
//go:embed all:dist
var DistFS embed.FS
