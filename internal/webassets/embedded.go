//go:build embedweb

package webassets

import (
	"io/fs"

	"cf-tunnel-panel/web"
)

var FS = frontend()

func frontend() fs.FS {
	assets, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		panic(err)
	}
	return assets
}
