package apidserver

// Outbound webhook CRUD + deliveries handlers (issue #476 / ADR-076).
//
// Surface under /v1/apps/{slug}/webhooks:
//   GET    /v1/apps/{slug}/webhooks                       — listAppWebhooks
//   POST   /v1/apps/{slug}/webhooks                       — createAppWebhook
//   GET    /v1/apps/{slug}/webhooks/{id}                  — getAppWebhook
//   PATCH  /v1/apps/{slug}/webhooks/{id}                  — updateAppWebhook
//   DELETE /v1/apps/{slug}/webhooks/{id}                  — deleteAppWebhook
//   POST   /v1/apps/{slug}/webhooks/{id}/rotate-secret    — rotateAppWebhookSecret
//   GET    /v1/apps/{slug}/webhooks/{id}/deliveries       — listAppWebhookDeliveries
//   GET    /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/attempts — listAppWebhookDeliveryAttempts
//   POST   /v1/apps/{slug}/webhooks/{id}/deliveries/{did}/retry — retryAppWebhookDelivery
//
// Mirrors cmd/apid/handlers_alerts.go phase order:
//   decode → trim → plan-tier gate → loadApp → validate body
//   → SSRF guard → seal → quota → persist → audit → respond
//
// The sealed-secret write/read + masked response pattern is verbatim
// from handlers_alerts.go:601-650 (alertRuleResponse). The
// deliveries endpoint reuses the pageToken shape from
// handlers_ext.go (ListCronRunsResponse).

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapievents"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// appWebhookSecretSealLabel is the secretbox namespace for outbound
// webhook secrets. Must match the dispatcher's namespace check
// (pkg/webhook/dispatcher.go:376). The key shape mirrors
// the SecretKeyPattern contract (api.SecretKeyPattern =
// `^[A-Za-z][A-Za-z0-9_]*$`).
const appWebhookSecretSealLabel = api.AppWebhookSecretNamespace

// sealAppWebhookSecret seals a webhook signing secret for schedd's
// dispatcher, to the delivery seal domain's write recipients (ADR
// 20261022111812). The caller validates the secret first.
func sealAppWebhookSecret(plaintext string) ([]byte, *api.Problem) {
	recipients, err := deliveryValueRecipients()
	if err != nil {
		return nil, api.ErrCapacity("webhook secret recipient not loaded — refusing to seal webhook secret")
	}
	sealed, err := secretbox.SealBytesTo(recipients, appWebhookSecretSealLabel, []byte(plaintext), api.AppWebhookSecretMaxBytes)
	if err != nil {
		if prob := api.AsProblem(err); prob != nil {
			return nil, prob
		}
		return nil, api.ErrCapacity("could not seal webhook secret")
	}
	return sealed, nil
}

// defaultAppWebhookEnabled defaults to true when the customer
// omits `enabled` on create. Mirrors alert-rule default.
const defaultAppWebhookEnabled = true

// defaultAppWebhookRetryPolicy mirrors pkg/state's empty-string
// → 'default' fill-in (memstore_app_webhooks.go:36-38). The handler
// applies the same fill before persisting so the response shape
// always reflects the closed set.
const defaultAppWebhookRetryPolicy = "default"

// defaultAppWebhookDeliveryFormat preserves the historical JSON envelope
// unless a customer explicitly opts into CloudEvents structured mode.
const defaultAppWebhookDeliveryFormat = "json"

// defaultAppWebhookEventFilter is the empty filter (every event)
// the customer gets when they omit event_filter. Mirrors the
// alert-rule default (empty failure_source).
func defaultAppWebhookEventFilter() []string { return []string{} }

// validateWebhookEventFilter rejects entries outside vocabulary
// (s.appWebhookEvents) before persist. Returns an
// ErrAppWebhookInvalid problem on failure.
func validateWebhookEventFilter(events, vocabulary []string) *api.Problem {
	if len(events) == 0 {
		return nil
	}
	if len(events) > api.AppWebhookEventFilterLenMax {
		return api.ErrAppWebhookInvalid(fmt.Sprintf("event_filter has %d entries; max %d",
			len(events), api.AppWebhookEventFilterLenMax))
	}
	allowed := make(map[string]struct{}, len(vocabulary))
	for _, e := range vocabulary {
		allowed[e] = struct{}{}
	}
	for _, e := range events {
		if _, ok := allowed[e]; !ok {
			return api.ErrAppWebhookInvalid(fmt.Sprintf("event %q is not in the closed vocabulary; allowed: %s",
				e, strings.Join(vocabulary, ", ")))
		}
	}
	return nil
}

// validateWebhookRetryPolicy rejects retry_policy values outside
// the closed set.
func validateWebhookRetryPolicy(p string) *api.Problem {
	if p == "" {
		return nil // caller applies the default
	}
	for _, allowed := range api.AllowedAppWebhookRetryPolicies {
		if p == allowed {
			return nil
		}
	}
	return api.ErrAppWebhookInvalid(fmt.Sprintf("retry_policy %q is not in the closed vocabulary; allowed: %s",
		p, strings.Join(api.AllowedAppWebhookRetryPolicies, ", ")))
}

// validateWebhookDeliveryFormat rejects wire envelopes outside the closed
// API vocabulary. Omission is handled by the caller so an explicitly supplied
// empty value cannot sneak through as an invalid stored format.
func validateWebhookDeliveryFormat(format string) *api.Problem {
	for _, allowed := range api.AllowedAppWebhookDeliveryFormats {
		if format == allowed {
			return nil
		}
	}
	return api.ErrAppWebhookInvalid(fmt.Sprintf("delivery_format %q is not in the closed vocabulary; allowed: %s",
		format, strings.Join(api.AllowedAppWebhookDeliveryFormats, ", ")))
}

// validateAppWebhookDeliveryFormat accepts the shared formats plus datadog,
// which only app webhooks support (ADR-752).
func validateAppWebhookDeliveryFormat(format string) *api.Problem {
	if format == api.AppWebhookDeliveryFormatDatadog {
		return nil
	}
	return validateWebhookDeliveryFormat(format)
}

// validateDatadogAppWebhook enforces ADR-752 on a webhook's effective state:
// a datadog webhook sends its secret as a Datadog API key, so it may only
// target a supported Events API endpoint, must carry a non-empty key, and may
// only subscribe to the deployment and rollout events Datadog events model.
// secret is nil when the request keeps the stored secret; requireSecret is
// set on create and when an update switches a webhook to datadog, whose old
// secret is an HMAC key rather than a Datadog API key.
func validateDatadogAppWebhook(format, target string, events []string, secret *string, requireSecret bool) *api.Problem {
	if format != api.AppWebhookDeliveryFormatDatadog {
		return nil
	}
	if !api.IsDatadogEventsURL(target) {
		return api.ErrAppWebhookInvalid(fmt.Sprintf("a datadog webhook must target a Datadog Events API endpoint for one of the sites %s", strings.Join(api.DatadogSiteNames(), ", ")))
	}
	if (secret == nil && requireSecret) || (secret != nil && strings.TrimSpace(*secret) == "") {
		return api.ErrAppWebhookInvalid("a datadog webhook requires webhook_secret set to the Datadog API key")
	}
	allowed := make(map[string]bool, len(api.DatadogWebhookEvents))
	for _, e := range api.DatadogWebhookEvents {
		allowed[e] = true
	}
	for _, e := range events {
		if !allowed[e] {
			return api.ErrAppWebhookInvalid(fmt.Sprintf("a datadog webhook can only subscribe to %s", strings.Join(api.DatadogWebhookEvents, ", ")))
		}
	}
	return nil
}

// validateUpdatedDatadogAppWebhook applies validateDatadogAppWebhook to the
// webhook as it will be after the patch.
func validateUpdatedDatadogAppWebhook(existing state.AppWebhook, params state.UpdateAppWebhookParams, secret *string) *api.Problem {
	format, target, events := string(existing.DeliveryFormat), existing.TargetURL, existing.EventFilter
	if params.DeliveryFormat != nil {
		format = string(*params.DeliveryFormat)
	}
	if params.TargetURL != nil {
		target = *params.TargetURL
	}
	if params.EventFilter != nil {
		events = *params.EventFilter
	}
	switching := string(existing.DeliveryFormat) != api.AppWebhookDeliveryFormatDatadog
	return validateDatadogAppWebhook(format, target, events, secret, switching)
}

// validateWebhookURL is the body-side length / scheme check. The
// SSRF guard (resolveAndCheckEgress) runs after this. Mirrors
// the alert handler's two-stage check.
func validateWebhookURL(rawURL string) *api.Problem {
	if strings.HasPrefix(rawURL, api.APISandboxWebhookReceiverPrefix) {
		return api.ErrAppWebhookInvalid("this receiver is reserved for sandbox scenario runs")
	}
	if rawURL == "" {
		return api.ErrAppWebhookInvalid("target_url is required")
	}
	if !strings.HasPrefix(rawURL, "https://") && !strings.HasPrefix(rawURL, "http://") {
		// Reject javascript:, data:, ftp://, and the entire non-HTTP
		// family before resolveAndCheckEgress gets a chance. We allow
		// http:// to keep the e2e loopback receiver viable (the
		// egress gate permits loopback only when
		// FAAS_EGRESS_ALLOW_LOOPBACK=1); production customers target
		// https://.
		return api.ErrAppWebhookInvalid("target_url must start with http:// or https://")
	}
	if len(rawURL) < 8 || len(rawURL) > 2048 {
		// Bounds match the DB CHECK on app_webhooks_target_url_len_chk
		// (migrations/00140_app_webhooks.sql:42-46).
		return api.ErrAppWebhookInvalid(fmt.Sprintf("target_url length %d out of bounds [8, 2048]", len(rawURL)))
	}
	// Credentials in the URL were stored, listed and audited in plain text
	// (prod hunt r81). Log drains already refuse them.
	if u, err := url.Parse(rawURL); err == nil && u.User != nil {
		return api.ErrAppWebhookInvalid("target_url must not contain credentials (user:password@); " +
			"verify deliveries with the webhook signing secret, or check a token in the URL path")
	}
	// Gregale app hosts serve only HTTPS to the delivery worker, so an
	// http:// target there failed every delivery on a port-80 timeout
	// (prod hunt r88).
	if u, err := url.Parse(rawURL); err == nil && u.Scheme == "http" {
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if apex := strings.ToLower(strings.TrimSuffix(appsDomainFunc(), ".")); apex != "" && (host == apex || strings.HasSuffix(host, "."+apex)) {
			return api.ErrAppWebhookInvalid("target_url on " + apex + " must use https://; Gregale apps are not reachable over plain HTTP from webhook delivery")
		}
	}
	return nil
}

// webhookTargetProblem re-codes the shared target URL check's malformed-URL
// refusal, which is an alert-rule problem (alert_rule_invalid with the alerts
// docs link), as a webhook problem. The egress denial keeps its stable
// image_egress_denied code.
func webhookTargetProblem(p *api.Problem) *api.Problem {
	if p != nil && p.Code == api.CodeAlertRuleInvalid {
		return api.ErrAppWebhookInvalid(p.Detail)
	}
	return p
}

// validateWebhookSecret caps the plaintext secret length. Mirrors
// the alert handler's pre-seal length check (handlers_alerts.go:165).
func validateWebhookSecret(plaintext string) *api.Problem {
	if plaintext == "" {
		return api.ErrAppWebhookInvalid("webhook_secret is required")
	}
	if len(plaintext) > api.AppWebhookSecretMaxBytes {
		return api.ErrAppWebhookInvalid(fmt.Sprintf("webhook_secret length %d exceeds max %d",
			len(plaintext), api.AppWebhookSecretMaxBytes))
	}
	return nil
}

// listAppWebhooks returns the customer's webhooks for the slug.
// Plan-tier gate fires BEFORE loadApp so a Free customer on a
// non-existent slug gets a clean 402 instead of a 404 that leaks
// the slug's existence. Mirrors listAlertRules.
func (s *server) listAppWebhooks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	rows, err := s.store.ListAppWebhooksForApp(r.Context(), app.ID)
	if err != nil {
		s.log.WarnContext(r.Context(), "list app webhooks", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not list webhooks"))
		return
	}
	out := make([]api.AppWebhookResponse, 0, len(rows))
	reveal := appWebhookTargetVisible(r)
	for _, row := range rows {
		// Defence-in-depth: loadApp already verified app.AccountID,
		// but the per-app store query could in principle return a
		// row from another account if the FK index was stale. Reject
		// such rows silently rather than leak the foreign ID.
		if row.AccountID != acct.ID {
			continue
		}
		out = append(out, maskedAppWebhookResponse(row, reveal))
	}
	writeJSON(w, http.StatusOK, out)
}

// createAppWebhook persists a new subscription. Phase order:
// decode → plan-tier → loadApp → validate body → SSRF guard →
// seal → quota → persist → audit → respond.
//
// CodeQL go/log-injection: every interpolated user string is run
// through slog with structured args, never string concatenation.
// The audit payload is a structured map; the secret is never
// included.
func (s *server) createAppWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateAppWebhookRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeAppWebhookInvalid, "Bad request", err.Error()))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	if prob := validateWebhookURL(req.TargetURL); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateWebhookSecret(req.WebhookSecret); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateWebhookEventFilter(req.EventFilter, s.appWebhookEvents(acct.ID)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := dataapievents.DataChangeProblem(req.EventFilter, req.DataChange); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateWebhookRetryPolicy(req.RetryPolicy); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.DeliveryFormat != "" {
		if prob := validateAppWebhookDeliveryFormat(req.DeliveryFormat); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := s.datadogIntegrationProblem(flagSubject(r, acct), req.DeliveryFormat == api.AppWebhookDeliveryFormatDatadog); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateDatadogAppWebhook(req.DeliveryFormat, req.TargetURL, req.EventFilter, &req.WebhookSecret, true); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.DeliveryFormat == api.AppWebhookDeliveryFormatDatadog && len(req.EventFilter) == 0 {
		// "Every event" would include events Datadog does not model.
		req.EventFilter = append([]string(nil), api.DatadogWebhookEvents...)
	}
	if prob := webhookTargetProblem(resolveAndCheckEgress(r.Context(), req.TargetURL)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sealed, prob := sealAppWebhookSecret(req.WebhookSecret)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	retryPolicy := req.RetryPolicy
	if retryPolicy == "" {
		retryPolicy = defaultAppWebhookRetryPolicy
	}
	deliveryFormat := req.DeliveryFormat
	if deliveryFormat == "" {
		deliveryFormat = defaultAppWebhookDeliveryFormat
	}
	enabled := defaultAppWebhookEnabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	eventFilter := req.EventFilter
	if eventFilter == nil {
		eventFilter = defaultAppWebhookEventFilter()
	}
	row, err := s.store.CreateAppWebhookIfUnderQuota(r.Context(), state.AppWebhook{
		AccountID:          acct.ID,
		AppID:              app.ID,
		CreatedByAccountID: actorAccount(r, acct).ID,
		TargetURL:          req.TargetURL,
		SecretSealed:       sealed,
		EventFilter:        eventFilter,
		RetryPolicy:        state.AppWebhookRetryPolicy(retryPolicy),
		DeliveryFormat:     state.AppWebhookDeliveryFormat(deliveryFormat),
		Enabled:            enabled,
		DataChange:         req.DataChange,
	}, limits)
	if err != nil {
		var quotaErr *state.AppWebhookQuotaError
		if errors.As(err, &quotaErr) {
			api.WriteProblem(w, api.ErrPlanWebhookQuota(acct.Plan, string(quotaErr.Scope), quotaErr.Limit, quotaErr.Observed))
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrAppWebhookInvalid("a webhook for this app already targets this URL"))
			return
		}
		s.log.WarnContext(r.Context(), "create app webhook", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not create webhook"))
		return
	}
	s.audit.Emit(r.Context(), "app.webhook_created", &acct.ID, map[string]any{
		"webhook_id":      row.ID,
		"app_id":          app.ID,
		"target_url":      api.RedactURLUserinfo(row.TargetURL),
		"retry_policy":    string(row.RetryPolicy),
		"delivery_format": string(row.DeliveryFormat),
		"enabled":         row.Enabled,
	})
	writeJSON(w, http.StatusCreated, appWebhookResponse(row))
}

// appWebhookOutboxFullProblem names the outbox cap that refused a delivery.
func appWebhookOutboxFullProblem(full *state.AppWebhookOutboxFullError) *api.Problem {
	which := api.WebhookBacklogCapCount
	if full.Bytes {
		which = api.WebhookBacklogCapBytes
	}
	return api.ErrWebhookOutboxFull(which, full.Limit, full.Observed)
}

// deliverAppEvent is the application-outbox facade. The destination must be a
// webhook already registered on this app so the existing subscription remains
// the single source of truth for its signing secret, retry curve, wire format,
// and enable/disable state. Explicit delivery bypasses the subscription's
// platform-event filter by design.
func (s *server) deliverAppEvent(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.DeliverAppEventRequest
	if !decodeJSONLimit(w, r, &req, int64(limits.MaxSourceBytesPerInvocation)) {
		return
	}
	req.Destination = strings.TrimSpace(req.Destination)
	req.Type = strings.TrimSpace(req.Type)
	if req.Destination == "" || len(req.Destination) > 2048 {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("destination is required and must be at most 2048 characters"))
		return
	}
	if req.Type == "" || len(req.Type) > 256 || strings.IndexFunc(req.Type, unicode.IsControl) >= 0 {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("type is required, must be at most 256 characters, and must not contain control characters"))
		return
	}
	if api.ReservedAppWebhookEvent(req.Type) {
		api.WriteProblem(w, api.ErrAppWebhookInvalid(fmt.Sprintf("type %q is a Gregale platform event; choose your own event type (for example order.paid)", req.Type)))
		return
	}
	if len(req.Data) == 0 || !json.Valid(req.Data) {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("data must be valid JSON"))
		return
	}
	hooks, err := s.store.ListAppWebhooksForApp(r.Context(), app.ID)
	if err != nil {
		s.log.WarnContext(r.Context(), "list application outbox destinations", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not resolve outbox destination"))
		return
	}
	var destination *state.AppWebhook
	var redacted []*state.AppWebhook
	for i := range hooks {
		if hooks[i].AccountID != acct.ID {
			continue
		}
		if hooks[i].ID == req.Destination || hooks[i].TargetURL == req.Destination {
			destination = &hooks[i]
			break
		}
		// Lists show legacy credentialed targets as redacted@; accept that
		// spelling when it names exactly one webhook.
		if api.RedactURLUserinfo(hooks[i].TargetURL) == req.Destination {
			redacted = append(redacted, &hooks[i])
		}
	}
	if destination == nil && len(redacted) == 1 {
		destination = redacted[0]
	}
	if destination == nil {
		// production-us hunt #4: a URL that was never registered answered
		// only "outbox destination not found". Name what was looked up and
		// how to register it, since deliver only targets registered webhooks.
		s.notFound(w, fmt.Sprintf("no webhook registered on app %q matches %q; deliver targets a registered webhook by id or target URL — register it first with `gregale webhooks add --app %s --target-url <URL>`", app.Slug, req.Destination, app.Slug))
		return
	}
	if !destination.Enabled {
		api.WriteProblem(w, api.ErrAppWebhookInvalid("destination is disabled"))
		return
	}
	now := timeNow().UTC()
	delivery, err := s.store.RecordAppWebhookDelivery(r.Context(), state.AppWebhookDelivery{
		WebhookID:     destination.ID,
		AppID:         app.ID,
		AccountID:     acct.ID,
		Event:         state.AppWebhookEvent(req.Type),
		Payload:       req.Data,
		Status:        state.AppWebhookDeliveryPending,
		NextAttemptAt: now,
		CreatedAt:     now,
		// ADR-20261101093517: the account's undelivered backlog is capped.
		AdmissionMaxPending:      limits.WebhookOutboxMaxPending,
		AdmissionMaxBacklogBytes: limits.WebhookOutboxMaxBacklogBytes,
	})
	var full *state.AppWebhookOutboxFullError
	if errors.As(err, &full) {
		api.WriteProblem(w, appWebhookOutboxFullProblem(full))
		return
	}
	if err != nil {
		s.log.WarnContext(r.Context(), "enqueue application outbox delivery", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not enqueue outbox delivery"))
		return
	}
	s.audit.Emit(r.Context(), "app.outbox_delivery_queued", &acct.ID, map[string]any{
		"app_id":      app.ID,
		"webhook_id":  destination.ID,
		"delivery_id": delivery.ID,
		"event":       req.Type,
	})
	writeJSON(w, http.StatusAccepted, api.DeliverAppEventResponse{
		ID:          delivery.ID,
		WebhookID:   destination.ID,
		Destination: api.RedactURLUserinfo(destination.TargetURL),
		Event:       string(delivery.Event),
		Status:      string(delivery.Status),
		StatusURL:   "/v1/apps/" + app.Slug + "/webhooks/" + destination.ID + "/deliveries",
	})
}

// getAppWebhook returns the row if it belongs to the caller's
// account. IDOR-safe: loadApp → store.AppWebhookByID with
// AppID + AccountID filter.
func (s *server) getAppWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	row, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if row.AppID != app.ID || row.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	writeJSON(w, http.StatusOK, maskedAppWebhookResponse(row, appWebhookTargetVisible(r)))
}

// updateAppWebhook partial-updates the row. Same phase order as
// create; the body may carry any subset of the editable fields.
// The audit row is emitted only on actual change — same shape as
// the eviction-priority PATCH in handlers_apps.go.
func (s *server) updateAppWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.UpdateAppWebhookRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeAppWebhookInvalid, "Bad request", err.Error()))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if existing.AppID != app.ID || existing.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	params := state.UpdateAppWebhookParams{}
	if req.TargetURL != nil {
		if prob := validateWebhookURL(*req.TargetURL); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		if prob := webhookTargetProblem(resolveAndCheckEgress(r.Context(), *req.TargetURL)); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		params.TargetURL = req.TargetURL
	}
	if req.EventFilter != nil {
		if prob := validateWebhookEventFilter(*req.EventFilter, s.appWebhookEvents(acct.ID)); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		params.EventFilter = req.EventFilter
	}
	if req.RetryPolicy != nil {
		if prob := validateWebhookRetryPolicy(*req.RetryPolicy); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		params.RetryPolicy = (*state.AppWebhookRetryPolicy)(req.RetryPolicy)
	}
	if req.DeliveryFormat != nil {
		if prob := validateAppWebhookDeliveryFormat(*req.DeliveryFormat); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		params.DeliveryFormat = (*state.AppWebhookDeliveryFormat)(req.DeliveryFormat)
	}
	if req.Enabled != nil {
		params.Enabled = req.Enabled
	}
	if prob := dataapievents.UpdatedDataChange(existing, req, &params); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	switching := params.DeliveryFormat != nil && string(*params.DeliveryFormat) == api.AppWebhookDeliveryFormatDatadog &&
		string(existing.DeliveryFormat) != api.AppWebhookDeliveryFormatDatadog
	if prob := s.datadogIntegrationProblem(flagSubject(r, acct), switching); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateUpdatedDatadogAppWebhook(existing, params, req.WebhookSecret); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.WebhookSecret != nil {
		if prob := validateWebhookSecret(*req.WebhookSecret); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		sealed, prob := sealAppWebhookSecret(*req.WebhookSecret)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		params.WebhookSecretSealed = &sealed
		params.PreviousSecretUntil = webhookSecretOverlapUntil()
	}
	row, err := s.store.UpdateAppWebhook(r.Context(), id, params)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "webhook not found")
			return
		}
		s.log.WarnContext(r.Context(), "update app webhook", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not update webhook"))
		return
	}
	s.audit.Emit(r.Context(), "app.webhook_updated", &acct.ID, map[string]any{
		"webhook_id":      row.ID,
		"app_id":          app.ID,
		"target_url":      api.RedactURLUserinfo(row.TargetURL),
		"enabled":         row.Enabled,
		"retry_policy":    string(row.RetryPolicy),
		"delivery_format": string(row.DeliveryFormat),
	})
	writeJSON(w, http.StatusOK, appWebhookResponse(row))
}

// deleteAppWebhook removes the row + cascades deliveries (FK).
// Mirrors deleteAlertRule.
func (s *server) deleteAppWebhook(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if existing.AppID != app.ID || existing.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	if err := s.store.DeleteAppWebhook(r.Context(), id); err != nil {
		s.log.WarnContext(r.Context(), "delete app webhook", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not delete webhook"))
		return
	}
	s.audit.Emit(r.Context(), "app.webhook_deleted", &acct.ID, map[string]any{
		"webhook_id": id,
		"app_id":     app.ID,
		"target_url": api.RedactURLUserinfo(existing.TargetURL),
	})
	w.WriteHeader(http.StatusNoContent)
}

// webhookSecretOverlapUntil is when a secret replaced now stops being valid
// (ADR-20261101093517): until then deliveries carry a second signature made
// with it, so a receiver can switch secrets after the rotation.
func webhookSecretOverlapUntil() *time.Time {
	until := timeNow().UTC().Add(api.WebhookSecretRotationOverlap)
	return &until
}

// rotateAppWebhookSecret seals a caller-supplied replacement and overwrites
// the row in place. The replaced secret keeps signing deliveries beside the
// new one for api.WebhookSecretRotationOverlap. The caller can install the
// same value in its receiver; reads and responses still expose only the
// masked constant.
func (s *server) rotateAppWebhookSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.RotateAppWebhookSecretRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeAppWebhookInvalid, "Bad request", err.Error()))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if existing.AppID != app.ID || existing.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	if prob := validateWebhookSecret(req.WebhookSecret); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	sealed, prob := sealAppWebhookSecret(req.WebhookSecret)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	row, err := s.store.UpdateAppWebhook(r.Context(), id, state.UpdateAppWebhookParams{
		WebhookSecretSealed: &sealed, PreviousSecretUntil: webhookSecretOverlapUntil(),
	})
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "webhook not found")
			return
		}
		s.log.WarnContext(r.Context(), "rotate app webhook secret", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not rotate webhook secret"))
		return
	}
	s.audit.Emit(r.Context(), "app.webhook_secret_rotated", &acct.ID, map[string]any{
		"webhook_id": row.ID,
		"app_id":     app.ID,
		"rotated_at": row.UpdatedAt,
	})
	writeJSON(w, http.StatusOK, api.RotateAppWebhookSecretResponse{
		RotatedAt:                 api.FormatAlertTime(row.UpdatedAt),
		WebhookSecretSealedMasked: api.AppWebhookSecretMasked,
	})
}

// listAppWebhookDeliveries returns the recent deliveries for the
// webhook. pageSize is bounded by api.PageSizeMax; the pageToken
// is a synthetic cursor in MemStore, a real cursor in PgStore.
func (s *server) listAppWebhookDeliveries(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if existing.AppID != app.ID || existing.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	pageSize := 50
	if raw := r.URL.Query().Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = n
		}
	}
	rows, next, err := s.store.ListAppWebhookDeliveries(r.Context(), app.ID, id, pageSize, r.URL.Query().Get("page_token"))
	if err != nil {
		s.log.WarnContext(r.Context(), "list app webhook deliveries", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not list deliveries"))
		return
	}
	out := api.AppWebhookDeliveryListResponse{
		Deliveries: make([]api.AppWebhookDeliveryResponse, 0, len(rows)),
		NextToken:  next,
	}
	for _, row := range rows {
		out.Deliveries = append(out.Deliveries, appWebhookDeliveryResponse(row))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) listAppWebhookDeliveryAttempts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	webhookID, deliveryID := r.PathValue("id"), r.PathValue("did")
	hook, err := s.store.AppWebhookByID(r.Context(), webhookID)
	if err != nil || hook.AppID != app.ID || hook.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	delivery, err := s.store.AppWebhookDeliveryByID(r.Context(), deliveryID)
	if err != nil || delivery.WebhookID != webhookID || delivery.AppID != app.ID || delivery.AccountID != acct.ID {
		s.notFound(w, "delivery not found")
		return
	}
	s.writeAppWebhookAttemptPage(w, r, acct.ID, delivery)
}

func (s *server) getAppWebhookDeliveryHealth(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	hook, err := s.store.AppWebhookByID(r.Context(), r.PathValue("id"))
	if err != nil || hook.AppID != app.ID || hook.AccountID != acct.ID || hook.Scope != state.AppWebhookScopeApp {
		s.notFound(w, "webhook not found")
		return
	}
	s.writeAppWebhookDeliveryHealth(w, r, acct.ID, hook.ID)
}

func (s *server) writeAppWebhookDeliveryHealth(w http.ResponseWriter, r *http.Request, accountID, webhookID string) {
	now := time.Now().UTC()
	health, err := s.store.AppWebhookDeliveryHealth(r.Context(), webhookID, accountID, now)
	if err != nil {
		s.log.WarnContext(r.Context(), "webhook delivery health", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not read webhook delivery health"))
		return
	}
	writeJSON(w, http.StatusOK, appWebhookDeliveryHealthResponse(health, now))
}

func appWebhookDeliveryHealthResponse(health state.AppWebhookDeliveryHealth, now time.Time) api.AppWebhookDeliveryHealthResponse {
	receiverState := health.ReceiverState
	if receiverState == "" {
		receiverState = state.AppWebhookReceiverReady
	}
	out := api.AppWebhookDeliveryHealthResponse{
		WebhookID: health.WebhookID, SnapshotAt: api.FormatAlertTime(now),
		PendingCount: health.PendingCount, InFlightCount: health.InFlightCount, DeadCount: health.DeadCount,
		ReceiverState:        string(receiverState),
		RecentSucceededCount: health.RecentSucceededCount, RecentDeadCount: health.RecentDeadCount,
	}
	if health.ReceiverCooldownUntil != nil {
		out.ReceiverCooldownUntil = api.FormatAlertTime(*health.ReceiverCooldownUntil)
	}
	if health.OldestOverdueAt != nil {
		out.OldestOverdueAt = api.FormatAlertTime(*health.OldestOverdueAt)
		age := int64(now.Sub(*health.OldestOverdueAt).Seconds())
		if age < 0 {
			age = 0
		}
		out.OldestOverdueSeconds = &age
	}
	if terminal := health.RecentSucceededCount + health.RecentDeadCount; terminal > 0 {
		rate := float64(health.RecentSucceededCount) / float64(terminal)
		out.RecentSuccessRate = &rate
	}
	return out
}

func (s *server) writeAppWebhookAttemptPage(w http.ResponseWriter, r *http.Request, accountID string, delivery state.AppWebhookDelivery) {
	pageSize := 50
	if raw := r.URL.Query().Get("page_size"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 100 {
			pageSize = n
		}
	}
	rows, next, err := s.store.ListAppWebhookDeliveryAttempts(r.Context(), delivery.ID, delivery.WebhookID, accountID, pageSize, r.URL.Query().Get("page_token"))
	if errors.Is(err, state.ErrInvalidAppWebhookAttemptPageToken) {
		api.WriteProblem(w, api.ErrValidation("invalid page_token"))
		return
	}
	if err != nil {
		s.log.WarnContext(r.Context(), "list app webhook delivery attempts", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not list delivery attempts"))
		return
	}
	out := api.AppWebhookDeliveryAttemptListResponse{
		Attempts: make([]api.AppWebhookDeliveryAttemptResponse, 0, len(rows)), NextToken: next,
	}
	for _, row := range rows {
		out.Attempts = append(out.Attempts, appWebhookAttemptResponse(row))
	}
	writeJSON(w, http.StatusOK, out)
}

func appWebhookAttemptResponse(row state.AppWebhookDeliveryAttempt) api.AppWebhookDeliveryAttemptResponse {
	out := api.AppWebhookDeliveryAttemptResponse{
		ID: row.ID, DeliveryID: row.DeliveryID, ReplayGeneration: row.ReplayGeneration,
		AttemptNumber: row.AttemptNumber, Outcome: row.Outcome,
		ResponseCode: row.ResponseCode, Error: row.Error,
		StartedAt: api.FormatAlertTime(row.StartedAt), FinishedAt: api.FormatAlertTime(row.FinishedAt),
		DurationMS: row.FinishedAt.Sub(row.StartedAt).Milliseconds(),
	}
	if row.NextAttemptAt != nil {
		out.NextAttemptAt = api.FormatAlertTime(*row.NextAttemptAt)
	}
	return out
}

// retryAppWebhookDelivery resets a dead row to pending with
// attempt=0 + next_attempt_at=now. Mirrors the alert retry path
// (handlers_alerts.go:587-595). Manual retry is the customer's
// escape hatch when the dispatcher DLQ'd a row at attempt 7.
func (s *server) retryAppWebhookDelivery(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.WebhookPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanWebhooksNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	id := r.PathValue("id")
	existing, err := s.store.AppWebhookByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "webhook not found")
		return
	}
	if existing.AppID != app.ID || existing.AccountID != acct.ID {
		s.notFound(w, "webhook not found")
		return
	}
	did := r.PathValue("did")
	// Pass webhookID + accountID so the store's SQL-level IDOR guard
	// returns ErrNotFound for deliveries that belong to a different
	// webhook or account (see pkg/state ResetAppWebhookDeliveryFromDead).
	if err := s.store.ResetAppWebhookDeliveryFromDead(r.Context(), did, id, acct.ID, timeNow()); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "delivery not found")
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrAppWebhookInvalid("delivery is not in 'dead' state; only dead deliveries can be retried"))
			return
		}
		s.log.WarnContext(r.Context(), "retry app webhook delivery", slog.String("err", err.Error()))
		api.WriteProblem(w, api.ErrCapacity("could not retry delivery"))
		return
	}
	row, err := s.store.AppWebhookDeliveryByID(r.Context(), did)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load delivery after retry"))
		return
	}
	s.audit.Emit(r.Context(), "app.webhook_delivery_retried", &acct.ID, map[string]any{
		"webhook_id":  existing.ID,
		"delivery_id": did,
		"app_id":      app.ID,
	})
	writeJSON(w, http.StatusOK, api.AppWebhookRetryDeliveryResponse{
		Delivery: appWebhookDeliveryResponse(row),
	})
}

// appWebhookResponse maps a state row to the wire DTO. The
// sealed secret is dropped; webhook_secret_sealed_masked is the
// masked constant. EventFilter is copied verbatim (the JSON
// shape is a list, not a string).
func appWebhookResponse(r state.AppWebhook) api.AppWebhookResponse {
	return api.AppWebhookResponseFromRow(api.AppWebhookRow{
		ID:             r.ID,
		AppID:          r.AppID,
		AccountID:      r.AccountID,
		TargetURL:      r.TargetURL,
		EventFilter:    r.EventFilter,
		RetryPolicy:    string(r.RetryPolicy),
		DeliveryFormat: string(r.DeliveryFormat),
		Enabled:        r.Enabled,
		CreatedAt:      r.CreatedAt,
		UpdatedAt:      r.UpdatedAt,
		DataChange:     r.DataChange,
	})
}

// appWebhookTargetVisible reports whether the caller sees webhook targets in
// full. Receivers such as Zapier catch hooks carry their credential in the
// URL path, so the rule is the log drains' one: only a caller who may change
// the webhook sees it, and viewers, developers and read-only keys get the
// scheme and host (bug hunt 36; logs audit 2026-10-31 D9).
func appWebhookTargetVisible(r *http.Request) bool { return appLogDrainTargetVisible(r) }

// maskedAppWebhookResponse is appWebhookResponse with the target masked
// unless reveal.
func maskedAppWebhookResponse(row state.AppWebhook, reveal bool) api.AppWebhookResponse {
	out := appWebhookResponse(row)
	if !reveal {
		out.TargetURL = api.MaskAppLogDrainTargetURL(out.TargetURL)
	}
	return out
}

// appWebhookDeliveryResponse maps a delivery row to the wire DTO.
// Payload is dropped when empty (already-delivered retries drop
// the body to keep the wire small).
func appWebhookDeliveryResponse(r state.AppWebhookDelivery) api.AppWebhookDeliveryResponse {
	return api.AppWebhookDeliveryResponseFromRow(api.AppWebhookDeliveryRow{
		ID:               r.ID,
		WebhookID:        r.WebhookID,
		AppID:            r.AppID,
		AccountID:        r.AccountID,
		Event:            string(r.Event),
		Payload:          r.Payload,
		Attempt:          r.Attempt,
		Status:           string(r.Status),
		LastError:        r.LastError,
		LastResponseCode: r.LastResponseCode,
		NextAttemptAt:    r.NextAttemptAt,
		DeliveredAt:      r.DeliveredAt,
		CreatedAt:        r.CreatedAt,
		UpdatedAt:        r.UpdatedAt,
	})
}

// timeNow is the time.Now seam for the deliveries handler's
// retry path. Production value is time.Now; tests override.
var timeNow = time.Now
