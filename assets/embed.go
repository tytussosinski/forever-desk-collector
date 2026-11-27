package assets

import (
	"embed"
)

//go:embed forever_catalog.json.gz ui/index.html
var FS embed.FS
