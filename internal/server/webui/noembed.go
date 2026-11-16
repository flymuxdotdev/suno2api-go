//go:build !embedwebui

package webui

import "io/fs"

// Without the embedwebui tag the binary carries no frontend: in development
// the browser talks to Vite, which proxies /api/ here.
func files() fs.FS { return nil }
