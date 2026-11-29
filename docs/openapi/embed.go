package openapi

import (
	"embed"
	"io/fs"
)

//go:embed swagger.json
var spec embed.FS

func FS() fs.FS {
	return spec
}
