//go:build embedwebui

package webui

import (
	"embed"
	"io/fs"
)

// dist is the built SPA. `make webui` writes it; `make build` compiles it in
// with the embedwebui tag.
//
//go:embed all:dist
var dist embed.FS

func files() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
