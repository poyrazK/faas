package consumercreds

import (
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ListFields answers GET /v1/apps/{slug}/consumer-credential-fields: the
// app's fields with how many consumers set each. It works with the flag off,
// so a seller can always see and remove what it declared.
func (s *Service) ListFields(w http.ResponseWriter, r *http.Request, acct state.Account) {
	st, ok := s.store(w)
	if !ok {
		return
	}
	app, ok := s.Host.AppRoute(w, r, acct)
	if !ok {
		return
	}
	fields, err := st.ListConsumerCredentialFields(r.Context(), acct.ID, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list the credential fields"))
		return
	}
	counts, err := st.CountConsumerCredentials(r.Context(), acct.ID, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not count the stored credentials"))
		return
	}
	out := api.ConsumerCredentialFieldsResponse{Fields: make([]api.ConsumerCredentialField, 0, len(fields))}
	for _, f := range fields {
		af := toAPIField(f)
		af.SetCount = counts[f.Name]
		out.Fields = append(out.Fields, af)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutField answers PUT /v1/apps/{slug}/consumer-credential-fields/{name}.
func (s *Service) PutField(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.Host.Released(acct) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeCapabilityNotReleased, "Feature not available",
			"consumer credentials are not released to this account yet"))
		return
	}
	st, ok := s.store(w)
	if !ok {
		return
	}
	var req api.PutConsumerCredentialFieldRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	field, err := api.NormalizeConsumerCredentialField(r.PathValue("name"), req)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Invalid credential field", err.Error()))
		return
	}
	app, ok := s.Host.AppRoute(w, r, acct)
	if !ok {
		return
	}
	stored, err := st.PutConsumerCredentialField(r.Context(), state.ConsumerCredentialField{AccountID: acct.ID, AppID: app.ID,
		Name: field.Name, Label: field.Label, HelpURL: field.HelpURL, Pattern: field.Pattern, Required: field.Required, Delivery: field.Delivery})
	var quota *state.QuotaError
	if errors.As(err, &quota) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeConsumerCredentialFieldLimit, "Too many credential fields",
			"an app declares at most 8 consumer credential fields").WithLimit(int64(quota.Limit), int64(quota.Observed+1)))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not store the credential field"))
		return
	}
	s.Host.Audit(r.Context(), "app.consumer_credential_field_put", acct.ID, map[string]any{"app_id": app.ID, "name": field.Name,
		"required": field.Required, "delivery": field.Delivery})
	httpkit.WriteJSON(w, http.StatusOK, toAPIField(stored))
}

// DeleteField answers DELETE /v1/apps/{slug}/consumer-credential-fields/{name}:
// every consumer's value for the field goes with it.
func (s *Service) DeleteField(w http.ResponseWriter, r *http.Request, acct state.Account) {
	st, ok := s.store(w)
	if !ok {
		return
	}
	app, ok := s.Host.AppRoute(w, r, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	err := st.DeleteConsumerCredentialField(r.Context(), acct.ID, app.ID, name)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "No such credential field", "the app declares no field named "+name))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not remove the credential field"))
		return
	}
	s.Host.Audit(r.Context(), "app.consumer_credential_field_deleted", acct.ID, map[string]any{"app_id": app.ID, "name": name})
	w.WriteHeader(http.StatusNoContent)
}
