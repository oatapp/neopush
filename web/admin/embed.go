// Package admin embeds only the isolated platform Admin Dashboard UI bundle.
package admin

import (
	"embed"
	"net/http"

	"github.com/oatapp/neopush/web/shared"
)

//go:embed *.html *.js
var FS embed.FS

// Handler serves the isolated platform Admin Dashboard UI.
func Handler() http.Handler {
	return shared.NewLayeredHandler(FS)
}
