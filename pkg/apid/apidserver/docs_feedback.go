package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/docsfeedback"
	"github.com/onebox-faas/faas/pkg/state"
)

// docsFeedback mounts one pkg/apid/docsfeedback route.
func (s *server) docsFeedback(method func(docsfeedback.HTTP, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, ok := s.store.(state.DocsFeedbackStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("docs feedback is not available on this store"))
			return
		}
		method(docsfeedback.HTTP{Store: store, Now: timeNow, Log: s.log}, w, r, acct)
	}
}
