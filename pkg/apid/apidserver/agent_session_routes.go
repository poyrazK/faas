package apidserver

import (
	"net/http"
	"sort"
	"strings"
)

// muxFallthrough answers a request that reached the catch-all registered as
// self but none of its routes: 405 with an Allow header when mux serves the
// path for another method, else 404, as ServeMux would without self.
func muxFallthrough(w http.ResponseWriter, r *http.Request, mux *http.ServeMux, self string) {
	var allow []string
	for _, m := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		probe := r.Clone(r.Context())
		probe.Method = m
		if _, pattern := mux.Handler(probe); pattern != "" && pattern != self {
			allow = append(allow, m)
		}
	}
	if len(allow) == 0 {
		http.NotFound(w, r)
		return
	}
	sort.Strings(allow)
	w.Header().Set("Allow", strings.Join(allow, ", "))
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}
