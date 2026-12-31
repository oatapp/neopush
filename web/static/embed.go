// Package static embeds only the local development WebSocket test console bundle.
package static

import (
	"embed"
	"net/http"

	"github.com/oatapp/neopush/web/shared"
)

//go:embed *.html *.js
var FS embed.FS

// Handler serves the local development WebSocket test console (non-production only).
func Handler() http.Handler {
	return shared.NewLayeredHandler(FS)
}
