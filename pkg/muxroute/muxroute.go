// Package muxroute routes requests around http.ServeMux's path cleaning.
package muxroute

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// KeepPath serves mux, but hands a request whose path holds a duplicate slash
// or a dot segment to root instead of letting mux answer it with a 307 to the
// cleaned path. That redirect ran before edge rules and the app and broke
// clients that do not follow one on POST (prod hunt r166). root is the handler
// mux registers for "/"; the gateway normalizes the path itself
// (ADR-20261108100000).
//
// A path that cleans to any other registered pattern still goes to mux, so
// //v1/synthesize never reaches an app as an ordinary request.
func KeepPath(mux *http.ServeMux, root http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL == nil || r.Method == http.MethodConnect {
			mux.ServeHTTP(w, r)
			return
		}
		cleaned := api.NormalizeEdgeRequestPath(r.URL.Path)
		if cleaned == r.URL.Path {
			mux.ServeHTTP(w, r)
			return
		}
		probe := *r
		target := *r.URL
		target.Path, target.RawPath = cleaned, ""
		probe.URL = &target
		if _, pattern := mux.Handler(&probe); pattern != "/" {
			mux.ServeHTTP(w, r)
			return
		}
		root.ServeHTTP(w, r)
	})
}
