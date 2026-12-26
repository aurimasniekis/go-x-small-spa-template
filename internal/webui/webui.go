// Package webui serves the web interface, which is built from web/ into dist.
package webui

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/aurimasniekis/go-x/spa"
)

//go:embed all:dist
var dist embed.FS

// Handler serves the interface and answers unknown paths below the prefixes
// with 404 instead of the page.
func Handler(apiPrefixes ...string) (http.Handler, error) {
	return handler(spa.Sub(dist, "dist"), apiPrefixes...)
}

func handler(fsys fs.FS, apiPrefixes ...string) (http.Handler, error) {
	return spa.New(fsys,
		spa.WithAPIPrefix(apiPrefixes...),
		spa.WithHidden(".gitkeep"),
		spa.WithETag(),
		// Fixed names: browsers must ask again to find a new version.
		spa.WithRevalidate("sw.js", "manifest.webmanifest"),
		spa.WithNonce(nil, "csp-nonce"),
		spa.WithCSP(spa.NonceCSP),
		spa.WithNotBuilt(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// spa sets the policy only on the interface's own pages.
			w.Header().Set("Content-Security-Policy", spa.StrictCSP)
			http.Error(w, "The web interface is not part of this build. Run make web and build again.", http.StatusServiceUnavailable)
		})),
	)
}
