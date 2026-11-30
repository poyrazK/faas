package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/apid/emailprefs"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// registerEmailPrefs mounts the idle-savings email's one-click unsubscribe
// and its way back (ADR-20261107122928 amendment 10). The link's token is
// the credential; the routes are rate-limited like other unauthenticated
// ones and stay out of OpenAPI.
func (s *server) registerEmailPrefs(mux *http.ServeMux) {
	store, ok := s.store.(state.IdleSavingDigestStore)
	if !ok {
		return
	}
	h := &emailprefs.IdleSavings{Store: store, Log: s.log}
	limited := func(next http.HandlerFunc) http.HandlerFunc {
		return middleware.AuthLimitWithLimiter(middleware.AuthLimitConfig{Log: s.log}, s.apiAuthLimiter)(next).ServeHTTP
	}
	mux.HandleFunc("GET "+emailprefs.UnsubscribePath, limited(h.Confirm))
	mux.HandleFunc("POST "+emailprefs.UnsubscribePath, limited(h.Unsubscribe))
	mux.HandleFunc("POST "+emailprefs.ResubscribePath, limited(h.Resubscribe))
}
