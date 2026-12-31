// Package portal embeds only the multi-tenant Tenant Portal UI bundle.
package portal

import (
	"embed"
	"net/http"

	"github.com/oatapp/neopush/web/shared"
)

//go:embed *.html *.js
var FS embed.FS

// Handler serves the multi-tenant Tenant Portal UI.
func Handler() http.Handler {
	return shared.NewLayeredHandler(FS)
}
