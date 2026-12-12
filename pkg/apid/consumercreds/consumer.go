package consumercreds

import (
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// caller is the app and consumer a request resolved to.
type caller struct {
	app      state.App
	consumer state.APIConsumer
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="consumer-credentials"`)
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Unauthorized",
		"send a valid consumer key for this API as a Bearer token"))
}

// authenticate resolves the request's consumer key: any live key of an
// active consumer of the route's app, whatever its scopes, since a consumer
// manages its own credentials. Every failure is the same 401.
func (s *Service) authenticate(w http.ResponseWriter, r *http.Request) (caller, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !api.ValidConsumerKeyFormat(token) {
		unauthorized(w)
		return caller{}, false
	}
	prefix, _, _ := strings.Cut(strings.TrimPrefix(token, api.ConsumerKeyPrefix), "_")
	if !s.allow("key:" + prefix) {
		rateLimited(w)
		return caller{}, false
	}
	ctx := r.Context()
	app, err := s.Host.Store().AppBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		unauthorized(w)
		return caller{}, false
	}
	key, err := s.Host.Store().ConsumerKeyByAppAndPrefix(ctx, app.AccountID, app.ID, prefix)
	if err != nil || !state.CredentialMatches(state.CredentialColumnConsumerKey, api.HashConsumerKey(token), key.Hash) || key.RevokedAt != nil ||
		(key.ExpiresAt != nil && !key.ExpiresAt.After(s.now())) || key.ConsumerID == "" {
		unauthorized(w)
		return caller{}, false
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, app.AccountID, key.ConsumerID)
	if err != nil || consumer.AppID != app.ID || !consumer.Active() {
		unauthorized(w)
		return caller{}, false
	}
	return caller{app: app, consumer: consumer}, true
}

// List answers GET /v1/consumer-credentials/{slug}: the app's fields and
// which ones the consumer set. Never a value.
func (s *Service) List(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	s.writeStatuses(w, r, c, true)
}

// writeStatuses answers the consumer's view, with the page link when asked.
func (s *Service) writeStatuses(w http.ResponseWriter, r *http.Request, c caller, withLink bool) {
	st, ok := s.store(w)
	if !ok {
		return
	}
	ctx := r.Context()
	fields, err := st.ListConsumerCredentialFields(ctx, c.app.AccountID, c.app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the credential fields"))
		return
	}
	values, err := st.ListConsumerCredentials(ctx, c.app.AccountID, c.app.ID, c.consumer.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the stored credentials"))
		return
	}
	out := api.ConsumerCredentialsResponse{Credentials: statuses(fields, values)}
	if withLink && len(fields) > 0 {
		out.SetupURL, _, _ = s.link(c.app, c.consumer.ID)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Put answers PUT /v1/consumer-credentials/{slug}/{name}.
func (s *Service) Put(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	st, ok := s.store(w)
	if !ok {
		return
	}
	var req api.PutConsumerCredentialRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send {\"value\": \"…\"}"))
		return
	}
	if !s.putValue(r.Context(), w, st, c.app, c.consumer, r.PathValue("name"), req.Value) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Delete answers DELETE /v1/consumer-credentials/{slug}/{name}.
func (s *Service) Delete(w http.ResponseWriter, r *http.Request) {
	c, ok := s.authenticate(w, r)
	if !ok {
		return
	}
	st, ok := s.store(w)
	if !ok {
		return
	}
	if !s.deleteValue(r.Context(), w, st, c.app, c.consumer, r.PathValue("name")) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
