package outreach

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// What a preview shows for the links, which are made when it is sent.
const (
	previewLink = "[link to the customer's plan page]"
	previewStop = "[stop link]"
)

var messageStatuses = []string{state.CustomerOutreachStatusDraft, state.CustomerOutreachStatusQueued, state.CustomerOutreachStatusSending,
	state.CustomerOutreachStatusSent, state.CustomerOutreachStatusFailed, state.CustomerOutreachStatusDismissed,
	state.CustomerOutreachStatusExpired, state.CustomerOutreachStatusCanceled}

// openStore returns the store, or writes the problem.
func (s *Service) openStore(w http.ResponseWriter, acct state.Account) (state.CustomerOutreachStore, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, false
	}
	store, ok := s.Host.Store().(state.CustomerOutreachStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("customer outreach is unavailable"))
	}
	return store, ok
}

// fail logs err and writes the problem; missing names what was not found.
func (s *Service) fail(w http.ResponseWriter, r *http.Request, err error, missing string) {
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, missing)
		return
	}
	s.Host.Log().ErrorContext(r.Context(), "customer outreach", "err", err)
	api.WriteProblem(w, api.ErrInternal("customer outreach is unavailable; retry in a moment"))
}

func (s *Service) triggerJSON(acct state.Account, setting state.CustomerOutreachSetting) api.CustomerOutreachTrigger {
	out := api.CustomerOutreachTrigger{Trigger: setting.Trigger, Mode: setting.Mode, Available: s.triggerAvailable(acct, setting.Trigger),
		Title: setting.Title, Body: setting.Body, Variables: Variables(setting.Trigger)}
	out.DefaultTitle, out.DefaultBody = Builtin(setting.Trigger)
	if !setting.UpdatedAt.IsZero() {
		out.UpdatedAt = &setting.UpdatedAt
	}
	return out
}

// Get handles GET /v1/account/customer-outreach.
func (s *Service) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	settings, err := store.CustomerOutreachSettings(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	keys, err := store.CustomerOutreachKeys(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	out := api.CustomerOutreachResponse{Triggers: []api.CustomerOutreachTrigger{}, Keys: []api.CustomerOutreachKey{}}
	for _, setting := range settings {
		out.Triggers = append(out.Triggers, s.triggerJSON(acct, setting))
	}
	for _, k := range keys {
		out.Keys = append(out.Keys, api.CustomerOutreachKey{AppID: k.AppID, App: k.AppSlug, UpdatedAt: k.UpdatedAt})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutTrigger handles PUT /v1/account/customer-outreach/triggers/{trigger}.
func (s *Service) PutTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	trigger := r.PathValue("trigger")
	if !slices.Contains(state.CustomerOutreachTriggers, trigger) {
		httpkit.NotFound(w, "the triggers are "+strings.Join(state.CustomerOutreachTriggers, ", "))
		return
	}
	var req api.CustomerOutreachTriggerRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, httpkit.DefaultJSONBodyMaxBytes) {
		return
	}
	if req.Mode == "" {
		req.Mode = state.CustomerOutreachDraft
	}
	if !slices.Contains([]string{state.CustomerOutreachOff, state.CustomerOutreachDraft, state.CustomerOutreachAuto}, req.Mode) {
		api.WriteProblem(w, api.ErrValidation("mode must be off, draft or auto"))
		return
	}
	if err := CheckText(trigger, req.Title, req.Body); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	setting := state.CustomerOutreachSetting{Trigger: trigger, Mode: req.Mode, Title: req.Title, Body: req.Body, UpdatedAt: time.Now().UTC()}
	if err := store.SaveCustomerOutreachSetting(r.Context(), acct.ID, setting, setting.UpdatedAt); err != nil {
		s.fail(w, r, err, "")
		return
	}
	s.Host.Audit(r.Context(), "customer_outreach.trigger_saved", acct.ID, map[string]any{"trigger": trigger, "mode": req.Mode,
		"own_title": req.Title != "", "own_body": req.Body != ""})
	httpkit.WriteJSON(w, http.StatusOK, s.triggerJSON(acct, setting))
}

// PutKey handles PUT /v1/account/customer-outreach/keys/{app}.
func (s *Service) PutKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	var req api.CustomerOutreachKeyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, 4*api.CustomerOutreachMaxKeyBytes) {
		return
	}
	key := strings.TrimSpace(req.Key)
	if key == "" || len(key) > api.CustomerOutreachMaxKeyBytes || strings.ContainsFunc(key, func(c rune) bool { return c <= ' ' || c > '~' }) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("key must be an admin key of the Auth app, at most %d characters", api.CustomerOutreachMaxKeyBytes)))
		return
	}
	app, ok := s.Host.LoadApp(w, r, acct, r.PathValue("app"))
	if !ok {
		return
	}
	if prob := s.linkedApp(r.Context(), acct, app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sealed, err := s.SealKey(app.ID, key)
	if err != nil {
		s.fail(w, r, fmt.Errorf("seal the Auth key: %w", err), "")
		return
	}
	if err := store.SaveCustomerOutreachKey(r.Context(), acct.ID, app.ID, sealed, time.Now()); err != nil {
		s.fail(w, r, err, "no such app")
		return
	}
	s.Host.Audit(r.Context(), "customer_outreach.key_saved", acct.ID, map[string]any{"app_id": app.ID})
	w.WriteHeader(http.StatusNoContent)
}

// linkedApp is a problem unless the app's organizations are the account's
// customers: a key of any other app would never be used.
func (s *Service) linkedApp(ctx context.Context, acct state.Account, app state.App) *api.Problem {
	links, ok := s.Host.Store().(state.AuthCustomerStore)
	if !ok {
		return api.ErrInternal("customer outreach is unavailable")
	}
	_, err := links.GetAuthCustomerLink(ctx, acct.ID, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Not linked",
			"the organizations of this app are not your customers yet: link them with PUT /v1/apps/"+app.Slug+"/auth-customers")
	}
	if err != nil {
		s.Host.Log().ErrorContext(ctx, "customer outreach: auth link", "app_id", app.ID, "err", err)
		return api.ErrInternal("could not read the app's customer link; retry in a moment")
	}
	return nil
}

// DeleteKey handles DELETE /v1/account/customer-outreach/keys/{app}.
func (s *Service) DeleteKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	keys, err := store.CustomerOutreachKeys(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	name := r.PathValue("app")
	i := slices.IndexFunc(keys, func(k state.CustomerOutreachKey) bool { return k.AppSlug == name || k.AppID == name })
	if i < 0 {
		httpkit.NotFound(w, "no key is stored for this app")
		return
	}
	if _, err := store.DeleteCustomerOutreachKey(r.Context(), acct.ID, keys[i].AppID); err != nil {
		s.fail(w, r, err, "")
		return
	}
	s.Host.Audit(r.Context(), "customer_outreach.key_deleted", acct.ID, map[string]any{"app_id": keys[i].AppID})
	w.WriteHeader(http.StatusNoContent)
}

// ListMessages handles GET /v1/account/customer-outreach/messages.
func (s *Service) ListMessages(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	filter, prob := s.messageFilter(r, store, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limit := filter.Limit
	filter.Limit++ // one more tells whether there is a next page
	messages, err := store.ListCustomerOutreachMessages(r.Context(), acct.ID, filter)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	out := api.CustomerOutreachMessageList{Messages: []api.CustomerOutreachMessage{}}
	if len(messages) > limit {
		messages = messages[:limit]
		out.NextBefore = messages[limit-1].ID
	}
	names := map[string]state.CustomerOutreachTarget{}
	if len(messages) > 0 {
		if names, err = store.CustomerOutreachTargets(r.Context(), acct.ID, filter.TenantID, ""); err != nil {
			s.fail(w, r, err, "")
			return
		}
	}
	for _, m := range messages {
		out.Messages = append(out.Messages, customers.OutreachMessage(m, names[m.TenantID].CustomerName))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) messageFilter(r *http.Request, store state.CustomerOutreachStore, acct state.Account) (state.CustomerOutreachFilter, *api.Problem) {
	q := r.URL.Query()
	f := state.CustomerOutreachFilter{TenantID: q.Get("tenant_id"), Status: q.Get("status"), Limit: api.CustomerOutreachPageDefault}
	if f.TenantID != "" && uuid.Validate(f.TenantID) != nil {
		return f, api.ErrValidation("tenant_id must be a platform tenant UUID")
	}
	if f.Status != "" && !slices.Contains(messageStatuses, f.Status) {
		return f, api.ErrValidation("status must be one of " + strings.Join(messageStatuses, ", "))
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.CustomerOutreachPageMax {
			return f, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", api.CustomerOutreachPageMax))
		}
		f.Limit = n
	}
	if before := q.Get("before"); before != "" {
		at, err := message(r.Context(), store, acct, before)
		if errors.Is(err, state.ErrNotFound) {
			return f, api.ErrValidation("before must be a next_before value from this list")
		}
		if err != nil {
			s.Host.Log().ErrorContext(r.Context(), "customer outreach: page", "err", err)
			return f, api.ErrInternal("could not read the messages; retry in a moment")
		}
		f.BeforeAt, f.BeforeID = at.CreatedAt, at.ID
	}
	return f, nil
}

// message reads one message; an ID that is not a UUID is not found.
func message(ctx context.Context, store state.CustomerOutreachStore, acct state.Account, id string) (state.CustomerOutreachMessage, error) {
	if uuid.Validate(id) != nil {
		return state.CustomerOutreachMessage{}, state.ErrNotFound
	}
	return store.CustomerOutreachMessage(ctx, acct.ID, id)
}

// GetMessage handles GET /v1/account/customer-outreach/messages/{message_id}.
// A message not yet tried comes with the text it would be sent with.
func (s *Service) GetMessage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	msg, err := message(r.Context(), store, acct, r.PathValue("message_id"))
	if err != nil {
		s.fail(w, r, err, "no such message")
		return
	}
	targets, err := store.CustomerOutreachTargets(r.Context(), acct.ID, msg.TenantID, msg.AppID)
	if err != nil {
		s.fail(w, r, err, "")
		return
	}
	target, linked := targets[msg.TenantID]
	out := api.CustomerOutreachMessageDetail{CustomerOutreachMessage: customers.OutreachMessage(msg, target.CustomerName)}
	waiting := msg.Status == state.CustomerOutreachStatusDraft || msg.Status == state.CustomerOutreachStatusQueued
	if waiting && msg.Attempts == 0 {
		if out.Blocked = customers.OutreachBlocked(target, linked); out.Blocked == "" {
			if out.Preview, err = s.preview(r.Context(), store, acct, msg, target); err != nil {
				s.fail(w, r, err, "")
				return
			}
			if out.Preview == nil {
				out.Blocked = state.CustomerOutreachReasonCauseGone
			}
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// preview is the text the message would be sent with now; nil when its cause
// is gone.
func (s *Service) preview(ctx context.Context, store state.CustomerOutreachStore, acct state.Account, msg state.CustomerOutreachMessage,
	target state.CustomerOutreachTarget) (*api.CustomerOutreachPreview, error) {
	c, err := s.currentCause(ctx, acct, msg, target, time.Now())
	if err != nil || c == nil {
		return nil, err
	}
	facts, err := s.facts(ctx, acct, msg, target, c)
	if err != nil {
		return nil, err
	}
	if facts.Link != "" {
		facts.Link = previewLink // the real one works for whoever has it
	}
	facts.StopURL = previewStop
	title, body, err := text(ctx, store, acct.ID, msg.Trigger, facts)
	if err != nil {
		return nil, err
	}
	return &api.CustomerOutreachPreview{Title: title, Body: body}, nil
}

// Approve handles POST .../messages/{message_id}/approve: the draft is
// queued, and mailed within a minute if its cause still holds.
func (s *Service) Approve(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := s.openStore(w, acct); ok {
		s.decide(w, r, acct, store, "customer_outreach.approved", store.ApproveCustomerOutreach)
	}
}

// Dismiss handles POST .../messages/{message_id}/dismiss.
func (s *Service) Dismiss(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := s.openStore(w, acct); ok {
		s.decide(w, r, acct, store, "customer_outreach.dismissed", store.DismissCustomerOutreach)
	}
}

func (s *Service) decide(w http.ResponseWriter, r *http.Request, acct state.Account, store state.CustomerOutreachStore, event string,
	do func(context.Context, string, string, time.Time) (state.CustomerOutreachMessage, error)) {
	msg, err := message(r.Context(), store, acct, r.PathValue("message_id"))
	if err == nil {
		msg, err = do(r.Context(), acct.ID, msg.ID, time.Now())
	}
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Not a draft", "the message is no longer an open draft"))
		return
	}
	if err != nil {
		s.fail(w, r, err, "no such message")
		return
	}
	s.Host.Audit(r.Context(), event, acct.ID, map[string]any{"message_id": msg.ID, "tenant_id": msg.TenantID, "trigger": msg.Trigger})
	httpkit.WriteJSON(w, http.StatusOK, customers.OutreachMessage(msg, ""))
}

// PutStop and DeleteStop handle PUT and DELETE
// /v1/account/platform-tenants/{id}/outreach-stop: the owner stops the
// customer's emails or allows them again, also after the customer stopped
// them (§5).
func (s *Service) PutStop(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.setStop(w, r, acct, true, "platform_tenant.outreach_stopped")
}

func (s *Service) DeleteStop(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.setStop(w, r, acct, false, "platform_tenant.outreach_allowed")
}

func (s *Service) setStop(w http.ResponseWriter, r *http.Request, acct state.Account, stopped bool, event string) {
	store, ok := s.openStore(w, acct)
	if !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	if err := store.SetCustomerOutreachOptOut(r.Context(), acct.ID, tenant.ID, stopped, time.Now()); err != nil {
		s.fail(w, r, err, "no such platform tenant")
		return
	}
	s.Host.Audit(r.Context(), event, acct.ID, map[string]any{"tenant_id": tenant.ID, "source": state.CustomerOutreachStopOwner})
	w.WriteHeader(http.StatusNoContent)
}
