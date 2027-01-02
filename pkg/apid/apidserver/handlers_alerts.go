// handlers_alerts.go — apid handlers for customer-configurable alert
// rules (issue #396, ADR-045 PR 3).
//
// Routes (registered in server.go::handler):
//
//	GET    /v1/apps/{slug}/alerts                     → listAlertRules
//	POST   /v1/apps/{slug}/alerts                     → createAlertRule
//	GET    /v1/apps/{slug}/alerts/{id}                → getAlertRule
//	PATCH  /v1/apps/{slug}/alerts/{id}                → updateAlertRule
//	DELETE /v1/apps/{slug}/alerts/{id}                → deleteAlertRule
//	POST   /v1/apps/{slug}/alerts/{id}/rotate-secret  → rotateAlertRuleSecret
//
// Trust model
//
//   - Plaintext webhook_secret arrives in the request body and lives
//     transiently in this handler. It is sealed by pkg/secretbox.SealOne
//     against the host age recipient (setSecretRecipient, reused from
//     handlers_secrets.go:49) before it lands in PG. The plaintext NEVER
//     appears in a response, audit row, or log line — same posture as
//     pkg/api/secrets.go for app secrets.
//   - webhook_url is SSRF-guarded at write time via oci.EgressIPAllowed
//     (pkg/oci/egress.go:322). This is the first apid call site for
//     the egress guard; meterd (PR 4) re-validates on dispatch.
//   - Account-wide rules (AppID == "") appear in every per-app list
//     alongside app-scoped rules — same idempotent-visible surface as
//     the cron block at handlers_ext.go:758.
//   - Metric-family swaps (e.g. error_rate_pct → failed_invocations)
//     are rejected with 400 ErrAlertRuleInvalid because the xor_chk
//     constraint forbids rotating the failure_source half alone. The
//     customer-facing copy is "metric family cannot change; delete
//     and recreate".

package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/alerts"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/apid/logsearch"
	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// alertRuleSecretSealLabel is the namespace string passed as the
// `key` argument to secretbox.SealOne so the age/X25519 footer is
// namespaced (not the same footer the app-secrets path uses — a
// rotated alert-rule secret and a rotated app secret must not be
// interchangeable if a future migration ever refactors the on-disk
// format). The label is never logged. It is the evaluator's constant so the
// seal and the open cannot drift apart again.
const alertRuleSecretSealLabel = alerts.AlertSecretNamespace

// alertRuleMetricFailedInvocations is the wire-level name of the
// `failed_invocations` metric family (the only metric in the alert
// vocabulary that carries a failure_source sibling — every other
// metric must have failure_source empty per the xor_chk DB
// constraint). Lifted out of the user-facing error messages and
// alertRuleFamily so the literal has a single source of truth and
// goconst stays happy.
const alertRuleMetricFailedInvocations = "failed_invocations"

// docsTypeBase is the canonical docs path prefix for problem
// `type:` URLs emitted by the apid alert handlers. Sourced from
// wire.DocsBaseURL so a rotation only edits pkg/wire/docs.go.
var docsTypeBase = wire.DocsBaseURL + "/problems"

// --- list -------------------------------------------------------------------

// listAlertRules returns the rules visible to (acct, app). Per-app
// rules AND account-wide rules (AppID == "") are both included —
// account-wide rules apply to every app on the account, so the
// per-app listing carries them. Mirrors the per-app custom-domain
// surface (handlers_ext.go:758).
//
// 403/404 contract: missing app → 404 "no such app" (loadApp
// handles the IDOR-safe lookup). Unknown plan → 402 via
// ErrPlanAlertRulesNotAllowed (matches createAlertRule).
//
// Plan-tier gate fires BEFORE loadApp so a Free customer posting to
// a non-existent slug gets a clean 402 instead of a 404 (and the
// reverse — a Free customer on a real slug gets 402, not a 404
// masquerading as plan-gating). PR review finding F4: the gate
// ordering matters because the slug existence is itself a small
// information leak.
func (s *server) listAlertRules(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if limits, ok := api.LimitsFor(acct.Plan); !ok || limits.AlertRuleLimitPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanAlertRulesNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	environmentID, ok := s.alertRuleEnvironment(w, r, app)
	if !ok {
		return
	}
	rows, err := s.store.ListAlertRulesForAccount(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list alert rules"))
		return
	}
	out := make([]api.AlertRuleResponse, 0, len(rows))
	creator := creatorView(r, acct)
	for _, row := range rows {
		if row.AppID != "" && row.AppID != app.ID || row.AppID == "" && !creator || row.EnvironmentID != environmentID {
			continue
		}
		out = append(out, s.alertRuleResponseWithChannels(r.Context(), row))
	}
	writeJSON(w, http.StatusOK, out)
}

// --- create -----------------------------------------------------------------

// createAlertRule validates the body, SSRF-guards the webhook URL,
// seals the plaintext secret, and persists via
// CreateAlertRuleIfUnderQuota (atomic per-app + per-account cap).
//
// Phase order (validate → plan gate → load app → validate body →
// SSRF guard → family check → seal → quota → persist → audit → log
// → respond) matches createCron (handlers_ext.go:688) and setSecret
// (handlers_secrets.go:91). Each phase returns a ready-to-write
// *api.Problem so the handler itself reads as a sequence of guards.
//
// CodeQL go/log-injection (alert #117): every interpolated user
// string is run through logsanitize.RedactValue + a two-call
// strings.ReplaceAll(CR) / ReplaceAll(LF) pattern before reaching
// slog. Audit payloads are structured maps, never strings.
func (s *server) createAlertRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateAlertRuleRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	// Trim the name BEFORE plan/AppID resolution so the validator
	// sees the trimmed value AND the persisted row doesn't carry a
	// leading/trailing-whitespace variant of the same string. PR
	// review finding F3.
	trimmed, ok := api.TrimNonEmpty(req.Name)
	if !ok {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("name must be non-empty"))
		return
	}
	req.Name = trimmed
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.AlertRuleLimitPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanAlertRulesNotAllowed(acct.Plan))
		return
	}
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	environmentID, ok := s.alertRuleEnvironment(w, r, app)
	if !ok {
		return
	}
	if prob := validateAlertRuleBody(req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	env, prob := s.resolveAlertEnvironmentScope(r.Context(), app, req.EnvironmentScope)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateRouteInsightAlert(req.Metric, req.WindowSpec, app.ID); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateRouteAlert(req.Metric, req.WindowSpec, app.ID); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateSandboxRefusalAlert(req.Metric, req.Comparison, req.WindowSpec, req.Threshold); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.managedCacheAlertProblem(r.Context(), app.ID, app.Slug, req.Metric); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateCronMissedRunsAlert(req.Metric, req.Comparison, req.Threshold, app.ID, environmentID); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateAgentAlert(req.Metric, req.Comparison, req.Threshold, app.ID, environmentID); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.anomalyAlertsGate(appFlagSubject(acct, app), req.Comparison); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// FailureSource family check: failed_invocations needs a
	// non-empty failure_source; every other metric needs empty.
	// Mirrors the DB alert_rules_failure_source_xor_chk constraint.
	if prob := validateFailureSourceFamily(req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.EdgeRuleID != "" && api.IsEdgeRuleAlertMetric(req.Metric) {
		id, prob := s.edgeRules.ResolveActivityAlertRule(r.Context(), app.ID, req.EdgeRuleID, req.Metric)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		req.EdgeRuleID = id
	}
	if prob := s.alertMetricCapabilityProblem(appFlagSubject(acct, app), req.Metric); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.alertActionCapabilityProblem(appFlagSubject(acct, app), string(alertRuleActionFrom(req.Action))); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateCustomMetricAlert(req.Metric, req.CustomMetricName, req.WindowSpec, req.Action, s.customMetricHistoryEnabled); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateCustomMetricAlertLabels(req.Metric, req.CustomMetricLabels); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.validateSyntheticCheckAlert(r.Context(), app.ID, req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	logQuery, prob := logsearch.ValidateAlertQuery(req.Metric, req.LogQuery, req.WindowSpec, req.Action, s.logSearch.Enabled)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.validateSLOAlert(r.Context(), app.ID, req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateAlertFailureFilter(r.Context(), s.store, state.AlertRule{AccountID: acct.ID, AppID: app.ID, EnvironmentID: environmentID,
		Metric: state.AlertMetric(req.Metric), FailureSource: state.AlertFailureSource(req.FailureSource), JobName: req.JobName, CronID: req.CronID, AgentName: req.AgentName, AgentScoreName: req.AgentScoreName}, true); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if !s.appEvents.CheckEventConsumerAlertTarget(w, r, acct.ID, app.ID, req) {
		return
	}
	if len(req.ChannelIDs) > 0 && !creatorView(r, acct) {
		api.WriteProblem(w, creatorChannelsProblem())
		return
	}
	channelIDs, prob := s.validateRuleChannels(r.Context(), acct.ID, req.ChannelIDs)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if !s.checkNewStageAlertRule(w, state.AlertRule{EnvironmentID: environmentID, AppID: app.ID, Enabled: alertRuleEnabledFrom(req.Enabled),
		Metric: state.AlertMetric(req.Metric), Comparison: state.AlertComparison(req.Comparison), Action: alertRuleActionFrom(req.Action)}) {
		return
	}
	sealed, prob := sealCreateWebhook(r.Context(), req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	minCalls, forMinutes := api.MCPProtocolAlertDefaults(req.Metric, req.MCPMinCalls, req.MCPForMinutes)
	if api.IsMCPProtocolMetric(req.Metric) && app.ID == "" {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("MCP performance alerts require an app"))
		return
	}
	writeCtx := state.WithAlertEnvironmentBinding(r.Context(), env)
	row, err := s.store.CreateAlertRuleIfUnderQuota(writeCtx, state.AlertRule{MCPReadinessScope: req.MCPReadinessScope, MCPMinCalls: minCalls, MCPForMinutes: forMinutes,
		EnvironmentID:                   environmentID,
		AccountID:                       acct.ID,
		CreatedByAccountID:              actorAccount(r, acct).ID,
		AppID:                           app.ID,
		Name:                            req.Name,
		Enabled:                         alertRuleEnabledFrom(req.Enabled),
		ObserveOnly:                     req.ObserveOnly,
		EnvironmentScope:                req.EnvironmentScope,
		Metric:                          state.AlertMetric(req.Metric),
		Comparison:                      state.AlertComparison(req.Comparison),
		Threshold:                       req.Threshold,
		WindowSpec:                      state.AlertWindowSpec(req.WindowSpec),
		EventSubscriptionID:             req.EventSubscriptionID,
		EdgeRuleID:                      req.EdgeRuleID,
		FailureSource:                   state.AlertFailureSource(req.FailureSource),
		CustomMetricName:                req.CustomMetricName,
		CustomMetricLabels:              req.CustomMetricLabels,
		LogQuery:                        logQuery,
		SLOID:                           req.SLOID,
		SyntheticCheckID:                req.SyntheticCheckID,
		JobName:                         req.JobName,
		CronID:                          req.CronID,
		AgentName:                       req.AgentName,
		AgentScoreName:                  req.AgentScoreName,
		Action:                          alertRuleActionFrom(req.Action),
		WebhookURL:                      req.WebhookURL,
		WebhookSecretSealed:             sealed,
		NotifyResolved:                  req.NotifyResolved,
		CooldownMinutes:                 alertRuleCooldownFrom(req.CooldownMinutes),
		RecoveryConfirmationChecks:      alertRecoveryChecksFrom(req.RecoveryConfirmationChecks),
		PostDeployRollbackWindowSeconds: alertRollbackWindowFrom(req.PostDeployRollbackWindowSeconds),
	}, limits)
	if err != nil {
		var qe *state.AlertRuleQuotaError
		switch {
		case errors.As(err, &qe):
			api.WriteProblem(w, api.ErrPlanAlertRuleQuota(acct.Plan, string(qe.Scope), qe.Limit, qe.Observed))
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such app")
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation, "Rule name already exists", "an alert rule with this name already exists for this app; pick a unique name"))
		case errors.Is(err, state.ErrInvalidArgument) && env.ID != "":
			api.WriteProblem(w, api.ErrAlertRuleInvalid("the alert environment changed; choose the current environment and retry"))
		default:
			api.WriteProblem(w, api.ErrCapacity("could not create alert rule"))
		}
		return
	}
	s.log.Info("alert rule created",
		"rule", logsanitize.Field(row.ID),
		"app", app.Slug,
		"account", acct.ID,
		// CodeQL go/log-injection (alert #126): row.Metric is closed-set
		// validated before insert (validateAlertRuleBody calls
		// api.AllowedAlertRuleMetric), so it can never contain CR/LF,
		// but the static analyser can't see the closed-set guard.
		// Sanitise anyway so the log line stays one-line-per-event and
		// the alert gets dismissed without a // codeql[go/log-injection]
		// suppression comment (precedent: pkg/logsanitize.Field on
		// every user-influenced attribute).
		"metric", logsanitize.Field(string(row.Metric)),
	)
	// IAM-4 (ADR-035): audit the rule creation. Mirrors
	// cron.created (handlers_ext.go:748). NEVER carry the plaintext
	// secret or its sealed ciphertext — both would leak the same
	// material (the sealed value is decryptable by anyone with the
	// host key) and only the masked constant is safe.
	s.audit.Emit(r.Context(), "alert_rule.created", &acct.ID, map[string]any{
		"rule_id":                             row.ID,
		"app_id":                              row.AppID,
		"environment_id":                      row.EnvironmentID,
		"name":                                row.Name,
		"metric":                              row.Metric,
		"comparison":                          row.Comparison,
		"threshold":                           row.Threshold,
		"window_spec":                         row.WindowSpec,
		"failure_source":                      row.FailureSource,
		"custom_metric_name":                  row.CustomMetricName,
		"custom_metric_labels":                row.CustomMetricLabels,
		"log_query":                           row.LogQuery,
		"slo_id":                              row.SLOID,
		"synthetic_check_id":                  row.SyntheticCheckID,
		"job_name":                            row.JobName,
		"cron_id":                             row.CronID,
		"agent_name":                          row.AgentName,
		"agent_score_name":                    row.AgentScoreName,
		"edge_rule_id":                        row.EdgeRuleID,
		"webhook_url":                         row.WebhookURL,
		"enabled":                             row.Enabled,
		"cooldown_minutes":                    row.CooldownMinutes,
		"post_deploy_rollback_window_seconds": row.PostDeployRollbackWindowSeconds,
	})
	if prob := s.bindRuleChannels(r.Context(), row, channelIDs); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	writeJSON(w, http.StatusCreated, s.alertRuleResponseWithChannels(r.Context(), row))
}

// --- get --------------------------------------------------------------------

// alertRuleForSlug loads rule id as the {slug} app sees it: its own rules
// and the account-wide ones its list shows. AlertRuleByID does NOT filter by
// account, so the account check stops a stolen key reading a foreign
// account's rule by id. The app check matters inside one account: an
// organization's company apps and their creator's personal apps share
// AccountID, and appaccess authorized the caller for {slug} only, so a
// removed creator or an app-bound key must not reach another app's rule
// through it.
func (s *server) alertRuleForSlug(w http.ResponseWriter, r *http.Request, acct state.Account, id string) (state.AlertRule, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return state.AlertRule{}, false
	}
	row, err := s.store.AlertRuleByID(r.Context(), id)
	if err != nil || row.AccountID != acct.ID || row.AppID != "" && row.AppID != app.ID || row.AppID == "" && !creatorView(r, acct) {
		s.notFound(w, "no such alert rule")
		return state.AlertRule{}, false
	}
	return row, true
}

// creatorView reports whether the caller is the account an app's rows
// belong to. Company apps share their creator's AccountID, so an
// organization owner or admin working on a company app (ADR-20261026151103)
// acts on rows under the creator's account: the creator's account-wide
// alert rules and notification channels are that person's own, and stay
// out of their reach.
func creatorView(r *http.Request, acct state.Account) bool {
	return actorAccount(r, acct).ID == acct.ID
}

// creatorChannelsProblem refuses an organization member who is not the app's
// creator binding notification channels, which are the creator's own.
func creatorChannelsProblem() *api.Problem {
	return api.ErrOrgRoleForbidden("binding the app creator's notification channels (give the rule a webhook_url instead)")
}

// getAlertRule returns the rule if the {slug} app may see it.
func (s *server) getAlertRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	row, ok := s.alertRuleForSlug(w, r, acct, r.PathValue("id"))
	if !ok {
		return
	}
	response := s.alertRuleResponseWithChannels(r.Context(), row)
	response.ObservedIncidents = row.ObservedIncidents
	if store, ok := s.store.(state.AlertObservationCoverageStore); ok && row.ObserveOnly {
		coverage, err := store.AlertObservationCoverage(r.Context(), row, time.Now().UTC())
		if err != nil {
			s.log.Warn("could not read alert observation coverage", "rule", logsanitize.Field(row.ID), "err", err)
		} else {
			response.ObservationCoverage = &coverage
		}
	}
	evidence := row.AnomalyEvaluation
	cooldownIsCurrent := evidence.Reason != api.AlertAnomalyNotificationCooldown || row.State == state.AlertStateFiring
	if row.Enabled && api.IsAnomalyAlertComparison(string(row.Comparison)) &&
		evidence.Reason != "" && evidence.EvaluatedAt.Equal(row.LastEvaluatedAt) && cooldownIsCurrent {
		response.AnomalyEvaluation = &evidence
	}
	writeJSON(w, http.StatusOK, response)
}

// --- list deliveries -------------------------------------------------------

// listAlertRuleDeliveries (ADR-123 PR-D) returns the recent
// alert_deliveries rows for one rule, newest-first, capped at
// limit (default 50, max 100 — matches the dashboard's
// fetchDashboardAlerts limit clamp).
//
// ?include_test=true (default false): when true, surfaces the rows
// written by Dispatcher.DispatchTest. The default hides them so
// the customer's recent-deliveries pane is not polluted by every
// "send test alert" click. Operators can flip the toggle on for
// post-mortems; the production hot path stays index-only via the
// partial index alert_deliveries_rule_fired_production_idx
// (migrations/00528).
//
// Auth: same scope as getAlertRule (read surface), and the same
// alertRuleForSlug check, so a caller cannot probe another account's
// or another app's delivery ledger by guessing rule IDs.
func (s *server) listAlertRuleDeliveries(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if _, ok := s.alertRuleForSlug(w, r, acct, id); !ok {
		return
	}
	includeTest, _ := strconv.ParseBool(r.URL.Query().Get("include_test"))
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid limit", "limit must be a positive integer"))
			return
		}
		if n > 100 {
			n = 100
		}
		limit = n
	}
	rows, err := s.store.ListAlertDeliveriesForRule(r.Context(), id, limit, includeTest)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list alert deliveries"))
		return
	}
	out := make([]api.AlertDeliveryResponse, 0, len(rows))
	for _, d := range rows {
		out = append(out, alertDeliveryResponse(d))
	}
	writeJSON(w, http.StatusOK, out)
}

// --- update -----------------------------------------------------------------

// updateAlertRule applies a partial update. Pointer-everything
// optionals let the handler distinguish "omitted" from "zero" —
// the partial-update contract is the same shape as
// state.UpdateAlertRuleParams (pkg/state/types.go:519).
//
// Metric-family swap is rejected with 400 ErrAlertRuleInvalid:
// rotating the metric from error_rate_pct to failed_invocations
// would silently clear failure_source (xor_chk) and the customer
// would see "firing" for the wrong metric. Force them to delete
// and recreate.
func (s *server) updateAlertRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.UpdateAlertRuleRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	id := r.PathValue("id")
	row, ok := s.alertRuleForSlug(w, r, acct, id)
	if !ok {
		return
	}
	if req.MCPReadinessScope != nil && *req.MCPReadinessScope != row.MCPReadinessScope {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("readiness alert environment cannot change; create a new rule"))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.AlertRuleLimitPerApp == 0 {
		api.WriteProblem(w, api.ErrPlanAlertRulesNotAllowed(acct.Plan))
		return
	}
	// Build the merged state row for body validation so the
	// closed-set + threshold + cooldown checks see the post-patch
	// shape, not just the partial request.
	if req.Metric != nil && api.IsMCPProtocolMetric(*req.Metric) != api.IsMCPProtocolMetric(string(row.Metric)) {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("MCP metric family cannot change; delete and recreate"))
		return
	}
	merged := alertRuleRowForValidation(row, req)
	if prob := validateAlertRuleRowUpdate(merged); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if merged.AppID != "" {
		if prob := s.managedCacheAlertProblem(r.Context(), merged.AppID, r.PathValue("slug"), string(merged.Metric)); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := alertTriggerUnreachableOnUpdate(row, merged); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := validateAlertFailureFilter(r.Context(), s.store, merged, alertFailureFilterChanged(req)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if !s.checkUpdatedStageAlertRule(w, merged) {
		return
	}
	namedScope := merged.EnvironmentScope != "" && merged.EnvironmentScope != api.DefaultEnvScope
	rebind := namedScope && req.EnvironmentScope != nil && row.EnvironmentScopeID == ""
	scopeChanged := merged.EnvironmentScope != row.EnvironmentScope || rebind
	if scopeChanged && !row.ObserveOnly && !merged.ObserveOnly {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("switch to Observe only to change the environment"))
		return
	}
	if namedScope && row.EnvironmentScopeID == "" && merged.Enabled && !scopeChanged {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("select the environment again in Observe only before enabling the rule"))
		return
	}
	var environment state.ProjectEnvironment
	if namedScope && (scopeChanged || row.ObserveOnly && !merged.ObserveOnly) {
		app, err := s.store.AppByID(r.Context(), row.AppID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not resolve the alert app"))
			return
		}
		var prob *api.Problem
		environment, prob = s.resolveAlertEnvironmentScope(r.Context(), app, merged.EnvironmentScope)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := s.anomalyAlertsGate(flagSubject(r, acct), string(merged.Comparison)); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if req.Metric != nil {
		if prob := s.alertMetricCapabilityProblem(flagSubject(r, acct), *req.Metric); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if req.Action != nil {
		if prob := s.alertActionCapabilityProblem(flagSubject(r, acct), *req.Action); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	// Metric-family swap rejection. "Family" = the xor_chk partition:
	// failed_invocations needs failure_source set; everything else
	// needs it empty. Crossing that line in PATCH silently drops
	// either the source selector or the source itself; refuse.
	if req.Metric != nil {
		newMetric := state.AlertMetric(*req.Metric)
		oldFamily := alertRuleFamily(row.Metric)
		newFamily := alertRuleFamily(newMetric)
		if oldFamily != newFamily {
			api.WriteProblem(w, api.ErrAlertRuleInvalid("metric family cannot change; delete and recreate"))
			return
		}
	}
	// Optional URL re-guard.
	if req.WebhookURL != nil && *req.WebhookURL != "" {
		if prob := resolveAndCheckEgress(r.Context(), *req.WebhookURL); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if req.ChannelIDs != nil && len(*req.ChannelIDs) > 0 && !creatorView(r, acct) {
		api.WriteProblem(w, creatorChannelsProblem())
		return
	}
	newChannels, prob := s.updatedRuleChannels(r.Context(), acct.ID, row, merged, req.ChannelIDs)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if row.ObserveOnly && !merged.ObserveOnly && merged.WebhookURL != "" && len(row.WebhookSecretSealed) == 0 &&
		(req.WebhookSecret == nil || *req.WebhookSecret == "") {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("add a webhook_secret before switching to Notify"))
		return
	}
	// Optional secret re-seal.
	var sealedPtr *[]byte
	if req.WebhookSecret != nil {
		recipients, recipientErr := alertingCredentialRecipients()
		if recipientErr != nil {
			api.WriteProblem(w, api.ErrCapacity("alerting recipient not loaded — refusing to seal webhook secret"))
			return
		}
		sealed, err := secretbox.SealBytesTo(recipients, alertRuleSecretSealLabel, []byte(*req.WebhookSecret), api.AlertRuleWebhookSecretMaxBytes)
		if err != nil {
			if prob := api.AsProblem(err); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
			api.WriteProblem(w, api.ErrCapacity("could not seal webhook secret"))
			return
		}
		sealedPtr = &sealed
	}
	writeCtx := state.WithAlertEnvironmentBinding(r.Context(), environment)
	updated, err := s.store.UpdateAlertRule(writeCtx, id, state.UpdateAlertRuleParams{MCPMinCalls: req.MCPMinCalls, MCPForMinutes: req.MCPForMinutes,
		Name:                            req.Name,
		Enabled:                         req.Enabled,
		ObserveOnly:                     req.ObserveOnly,
		EnvironmentScope:                req.EnvironmentScope,
		ChannelIDs:                      newChannels,
		Metric:                          ptrAlertMetric(req.Metric),
		Comparison:                      ptrAlertComparison(req.Comparison),
		Threshold:                       req.Threshold,
		WindowSpec:                      ptrAlertWindowSpec(req.WindowSpec),
		Action:                          req.Action,
		WebhookURL:                      req.WebhookURL,
		WebhookSecretSealed:             sealedPtr,
		CooldownMinutes:                 req.CooldownMinutes,
		RecoveryConfirmationChecks:      req.RecoveryConfirmationChecks,
		PostDeployRollbackWindowSeconds: req.PostDeployRollbackWindowSeconds,
		NotifyResolved:                  req.NotifyResolved,
		JobName:                         req.JobName,
		CronID:                          req.CronID,
		AgentName:                       req.AgentName,
		AgentScoreName:                  req.AgentScoreName,
	})
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such alert rule")
			return
		}
		if errors.Is(err, state.ErrInvalidArgument) {
			api.WriteProblem(w, api.ErrAlertRuleInvalid("the alert rule changed or the updated settings are invalid"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not update alert rule"))
		return
	}
	s.log.Info("alert rule updated",
		"rule", logsanitize.Field(updated.ID),
		"app", updated.AppID,
		"account", acct.ID,
	)
	// IAM-4 (ADR-035): audit what the customer altered and to what.
	// Only the fields actually sent (req.X != nil) appear in the
	// old/new maps so a name-only patch does not carry
	// `threshold` on either side.
	oldMap := map[string]any{}
	newMap := map[string]any{}
	if req.ObserveOnly != nil {
		oldMap["observe_only"], newMap["observe_only"] = row.ObserveOnly, updated.ObserveOnly
	}
	if req.EnvironmentScope != nil {
		oldMap["environment_scope"], newMap["environment_scope"] = row.EnvironmentScope, updated.EnvironmentScope
	}
	if req.PostDeployRollbackWindowSeconds != nil {
		oldMap["post_deploy_rollback_window_seconds"] = row.PostDeployRollbackWindowSeconds
		newMap["post_deploy_rollback_window_seconds"] = updated.PostDeployRollbackWindowSeconds
	}
	if req.Name != nil {
		oldMap["name"] = row.Name
		newMap["name"] = updated.Name
	}
	if req.Enabled != nil {
		oldMap["enabled"] = row.Enabled
		newMap["enabled"] = updated.Enabled
	}
	if req.Metric != nil {
		oldMap["metric"] = row.Metric
		newMap["metric"] = updated.Metric
	}
	if req.Comparison != nil {
		oldMap["comparison"] = row.Comparison
		newMap["comparison"] = updated.Comparison
	}
	if req.Threshold != nil {
		oldMap["threshold"] = row.Threshold
		newMap["threshold"] = updated.Threshold
	}
	if req.WindowSpec != nil {
		oldMap["window_spec"] = row.WindowSpec
		newMap["window_spec"] = updated.WindowSpec
	}
	if req.WebhookURL != nil {
		oldMap["webhook_url"] = row.WebhookURL
		newMap["webhook_url"] = updated.WebhookURL
	}
	if req.WebhookSecret != nil {
		// We never log or audit the plaintext. The audit row only
		// records the fact that a rotation occurred (matching the
		// separate rotate-secret audit kind, which is reserved for
		// server-minted rotations).
		oldMap["webhook_secret_sealed"] = "rotated"
		newMap["webhook_secret_sealed"] = "rotated"
	}
	if req.CooldownMinutes != nil {
		oldMap["cooldown_minutes"] = row.CooldownMinutes
		newMap["cooldown_minutes"] = updated.CooldownMinutes
	}
	if req.RecoveryConfirmationChecks != nil {
		oldMap["recovery_confirmation_checks"] = row.RecoveryConfirmationChecks
		newMap["recovery_confirmation_checks"] = updated.RecoveryConfirmationChecks
	}
	s.audit.Emit(r.Context(), "alert_rule.updated", &acct.ID, map[string]any{
		"rule_id": updated.ID,
		"app_id":  updated.AppID,
		"old":     oldMap,
		"new":     newMap,
	})
	writeJSON(w, http.StatusOK, s.alertRuleResponseWithChannels(r.Context(), updated))
}

// --- delete -----------------------------------------------------------------

// deleteAlertRule removes the row after the same IDOR + cross-app
// checks as get / update. The handler captures the rule's name +
// app id BEFORE the delete so the audit row carries something
// useful — after the row is gone, AlertRuleByID returns 404 and the
// audit row would be empty.
func (s *server) deleteAlertRule(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	row, ok := s.alertRuleForSlug(w, r, acct, id)
	if !ok {
		return
	}
	if err := s.store.DeleteAlertRule(r.Context(), id); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such alert rule")
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not delete alert rule"))
		return
	}
	s.log.Info("alert rule deleted",
		"rule", logsanitize.Field(id),
		"app", row.AppID,
		"account", acct.ID,
	)
	// IAM-4 (ADR-035): record the rule deletion. Pair of
	// .created + .deleted, matching the cron family at
	// handlers_ext.go:855.
	s.audit.Emit(r.Context(), "alert_rule.deleted", &acct.ID, map[string]any{
		"rule_id": id,
		"app_id":  row.AppID,
		"name":    row.Name,
	})
	w.WriteHeader(http.StatusNoContent)
}

// --- rotate-secret ----------------------------------------------------------

// rotateAlertRuleSecret seals a caller-supplied replacement and overwrites the
// row in place. Cutover is immediate with no old-key overlap, so customers can
// install the key in their receiver first and then call this endpoint. The
// plaintext NEVER appears in the response, audit row, or log line.
//
// The plaintext lives for the duration of the handler call: decode → seal →
// overwrite → return masked constant. At no point is it logged, persisted as
// plaintext, or included in a response.
func (s *server) rotateAlertRuleSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.RotateAlertRuleSecretRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("webhook_secret is required"))
		return
	}
	if req.WebhookSecret == "" {
		api.WriteProblem(w, api.ErrAlertRuleInvalid("webhook_secret is required"))
		return
	}
	if len(req.WebhookSecret) > api.AlertRuleWebhookSecretMaxBytes {
		api.WriteProblem(w, api.ErrAlertRuleInvalid(fmt.Sprintf("webhook_secret length %d exceeds max %d", len(req.WebhookSecret), api.AlertRuleWebhookSecretMaxBytes)))
		return
	}
	id := r.PathValue("id")
	row, ok := s.alertRuleForSlug(w, r, acct, id)
	if !ok {
		return
	}
	plaintext := []byte(req.WebhookSecret)
	recipients, recipientErr := alertingCredentialRecipients()
	if recipientErr != nil {
		api.WriteProblem(w, api.ErrCapacity("alerting recipient not loaded — refusing to seal webhook secret"))
		return
	}
	sealed, err := secretbox.SealBytesTo(recipients, alertRuleSecretSealLabel, plaintext, api.AlertRuleWebhookSecretMaxBytes)
	if err != nil {
		if prob := api.AsProblem(err); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not seal webhook secret"))
		return
	}
	if _, err := s.store.UpdateAlertRule(r.Context(), id, state.UpdateAlertRuleParams{
		WebhookSecretSealed: &sealed,
	}); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such alert rule")
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not rotate webhook secret"))
		return
	}
	now := time.Now().UTC()
	s.log.Info("alert rule secret rotated",
		"rule", logsanitize.Field(id),
		"app", row.AppID,
		"account", acct.ID,
	)
	// IAM-4 (ADR-035): audit the rotation event. Mirror of
	// secret.rotated — the audit row carries the rule id, the
	// rotated_at timestamp, and the fact that a rotation occurred.
	// NO plaintext, no secret_version (the column does not exist),
	// no sealed ciphertext (decryptable by anyone with the host
	// key). PR review finding F11: audit row now carries the
	// timestamp so the dashboard can render "last rotated 6h ago"
	// without a separate query.
	s.audit.Emit(r.Context(), "alert_rule.secret_rotated", &acct.ID, map[string]any{
		"rule_id":    id,
		"app_id":     row.AppID,
		"rotated_at": now.Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, api.RotateAlertRuleSecretResponse{
		RotatedAt:                 now.Format(time.RFC3339),
		WebhookSecretSealedMasked: api.AlertRuleWebhookSecretMasked,
	})
	// Defensive wipe: scrub the plaintext from the local stack
	// frame as soon as the handler returns. Go's escape analysis
	// usually allocates on the heap, but the explicit zero-byte
	// loop costs nothing and removes one ambiguity from a future
	// reviewer wondering whether the plaintext survived into a
	// closure capture.
	for i := range plaintext {
		plaintext[i] = 0
	}
}

// --- helpers ----------------------------------------------------------------

// alertRuleResponse maps a state.AlertRule to the wire DTO. Drops
// the sealed ciphertext; renders the masked constant. The
// conversion from typed state.* enums to plain strings happens
// here at the pkg/api ↔ pkg/state boundary so pkg/api/alerts.go
// stays free of the import cycle.
func alertRuleResponse(r state.AlertRule) api.AlertRuleResponse {
	resp := alertRuleResponseFromRow(r)
	resp.EnvironmentID = r.EnvironmentID
	return resp
}

func alertRuleResponseFromRow(r state.AlertRule) api.AlertRuleResponse {
	return api.AlertRuleResponseFromRow(api.AlertRuleRow{MCPReadinessScope: r.MCPReadinessScope, MCPMinCalls: r.MCPMinCalls, MCPForMinutes: r.MCPForMinutes,
		ID:                              r.ID,
		AppID:                           r.AppID,
		Name:                            r.Name,
		Enabled:                         r.Enabled,
		ObserveOnly:                     r.ObserveOnly,
		EnvironmentScope:                r.EnvironmentScope,
		Metric:                          string(r.Metric),
		Comparison:                      string(r.Comparison),
		Threshold:                       r.Threshold,
		WindowSpec:                      string(r.WindowSpec),
		EventSubscriptionID:             r.EventSubscriptionID,
		EdgeRuleID:                      r.EdgeRuleID,
		FailureSource:                   string(r.FailureSource),
		CustomMetricName:                r.CustomMetricName,
		CustomMetricLabels:              r.CustomMetricLabels,
		LogQuery:                        r.LogQuery,
		SLOID:                           r.SLOID,
		SyntheticCheckID:                r.SyntheticCheckID,
		JobName:                         r.JobName,
		CronID:                          r.CronID,
		AgentName:                       r.AgentName,
		AgentScoreName:                  r.AgentScoreName,
		Action:                          string(r.Action),
		WebhookURL:                      r.WebhookURL,
		NotifyResolved:                  r.NotifyResolved,
		CooldownMinutes:                 r.CooldownMinutes,
		RecoveryConfirmationChecks:      r.RecoveryConfirmationChecks,
		PostDeployRollbackWindowSeconds: r.PostDeployRollbackWindowSeconds,
		State:                           string(r.State),
		LastFiredAt:                     r.LastFiredAt,
		LastEvaluatedAt:                 r.LastEvaluatedAt,
		CreatedAt:                       r.CreatedAt,
		UpdatedAt:                       r.UpdatedAt,
	})
}

// alertDeliveryResponse maps a state.AlertDelivery row onto the
// public api.AlertDeliveryResponse. Truncates LastError via the
// dashboard's formatter so the response is log-injection-safe —
// same precedent as handlers_dashboard.go:756-763.
func alertDeliveryResponse(d state.AlertDelivery) api.AlertDeliveryResponse {
	lastErr := d.LastError
	if lastErr != "" {
		lastErr = dashboard.FormatAlertError(lastErr)
	}
	return api.AlertDeliveryResponse{
		Anomaly:          alertDeliveryAnomalyEvidence(d),
		ReadinessEventID: d.ReadinessEventID, ReadinessDestination: d.ReadinessDestination, ReadinessFailoverReason: d.ReadinessFailoverReason,
		ID:             d.ID,
		RuleID:         d.RuleID,
		AccountID:      d.AccountID,
		AppID:          d.AppID,
		IdempotencyKey: d.IdempotencyKey,
		Status:         string(d.Status),
		AttemptCount:   d.AttemptCount,
		LastStatusCode: d.LastStatusCode,
		LastError:      lastErr,
		ObservedValue:  d.ObservedValue,
		FiredAt:        d.FiredAt,
		DeliveredAt:    d.DeliveredAt,
		IsTest:         d.IsTest,
	}
}

func alertDeliveryAnomalyEvidence(d state.AlertDelivery) *api.AlertDeliveryAnomalyEvidence {
	if d.IsTest || len(d.Payload) == 0 {
		return nil
	}
	var saved struct {
		api.AlertDeliveryAnomalyEvidence
		Event string   `json:"event"`
		Ratio *float64 `json:"ratio"` // A measured zero is valid.
	}
	if err := json.Unmarshal(d.Payload, &saved); err != nil || saved.Event != "alert.fired" {
		return nil
	}
	if !api.IsAnomalyAlertComparison(saved.Comparison) ||
		api.ValidateAnomalyAlertRule(saved.Metric, saved.Comparison, saved.Threshold, true) != "" ||
		!slices.Contains(api.AllowedAlertRuleWindowSpecs, saved.Window) ||
		saved.Baseline <= 0 || saved.BaselineDays <= 0 || saved.Ratio == nil || *saved.Ratio < 0 {
		return nil
	}
	evidence := saved.AlertDeliveryAnomalyEvidence
	evidence.Ratio = *saved.Ratio
	return &evidence
}

// alertRuleEnabledFrom returns the create-request's enabled flag
// or true (default) when omitted.
func alertRuleEnabledFrom(p *bool) bool {
	if p == nil {
		return true
	}
	return *p
}

// alertRuleCooldownFrom returns the create-request's cooldown or
// the public default (AlertRuleDefaultCooldownMinutes = 15) when
// omitted. Same default as the DB-side fallback if the column
// defaults to 15 (issue #396 plan).
func alertRuleCooldownFrom(p *int) int {
	if p == nil {
		return api.AlertRuleDefaultCooldownMinutes
	}
	return *p
}

// alertRuleActionFrom returns the create-request's action or
// AlertActionWebhook (the legacy Dispatcher fan-out) when omitted.
// Issue #976 / ADR-122 / SAFE-RELEASES-B. Validator (above) has
// already enforced pkg/api.AllowedAlertRuleActions membership on
// non-nil values, so this helper never has to.
func alertRuleActionFrom(p *string) state.AlertAction {
	if p == nil {
		return state.AlertActionWebhook
	}
	return state.AlertAction(*p)
}

// validateAlertRuleBody is the create-side validator. Closed-vocab
// checks (metric / comparison / window_spec / failure_source) +
// threshold finite + cooldown band + secret size + URL parse.
// SSRF-resolve is handled separately by resolveAndCheckEgress so the
// caller can run the body check BEFORE the network lookup. Returns
// nil on success, a ready-to-write *api.Problem on failure.
//
// The caller (createAlertRule) is responsible for trimming the name
// before calling this validator; the validator assumes a non-empty
// trimmed name. The same trim-non-empty check is mirrored on the
// update path via state.AlertRule.Name (the DB schema enforces
// non-empty via CHECK).
// alertMetricCapabilityProblem refuses an alert on a metric whose capability
// is not released to the subject, so an operator switch turned on to test one
// account does not open the feature to every account.
func (s *server) alertMetricCapabilityProblem(subject platformflags.Subject, metric string) *api.Problem {
	// Fleet signals the catalog hides (ADR-20261109153000): a customer
	// rule on one reads an operator gauge it cannot see, stays degraded
	// for good and takes a slot of the plan's rule limit.
	if isOperatorOnlyAlertPreset(metric) {
		return api.ErrAlertRuleInvalid("metric " + metric + " is an operator signal and is not available to alert rules")
	}
	capability, ok := api.AlertMetricCapability(metric)
	if !ok || s.capGate == nil || s.capGate.Enabled(capability, subject) {
		return nil
	}
	return api.ErrCapabilityNotReleased("alert metric "+metric, s.capGate.Name(capability))
}

// alertRollbacksCapability owns alert rules that roll a release back.
const alertRollbacksCapability = "alert-rollbacks"

// alertActionCapabilityProblem refuses the rollback action to an account the
// alert-rollbacks capability is not released to. Its receipts were already
// hidden from them, so such a rule acted with no way to see what it did.
func (s *server) alertActionCapabilityProblem(subject platformflags.Subject, action string) *api.Problem {
	if action != string(state.AlertActionRollback) || s.capGate == nil || s.capGate.Enabled(alertRollbacksCapability, subject) {
		return nil
	}
	return api.ErrCapabilityNotReleased("alert action "+action, s.capGate.Name(alertRollbacksCapability))
}

// anomalyAlertsGate keeps baseline comparisons (ADR-744) dark until the
// operator enables FAAS_ANOMALY_ALERTS_ENABLED, or releases the
// anomaly_alerts platform flag (ADR-1700) to the account.
func (s *server) anomalyAlertsGate(subject platformflags.Subject, comparison string) *api.Problem {
	if api.IsAnomalyAlertComparison(comparison) && !s.platformFlagOr(platformflags.AnomalyAlerts, subject, s.anomalyAlertsEnabled) {
		return api.NewProblem(http.StatusServiceUnavailable, "anomaly_alerts_unavailable",
			"Anomaly alerts unavailable", "baseline comparisons are not enabled for this deployment")
	}
	return nil
}

func alertRecoveryChecksFrom(value *int) int {
	if value == nil {
		return 1
	}
	return *value
}

func validateAlertRecoveryChecks(checks int, comparison string) *api.Problem {
	if checks != 1 && checks != api.AnomalyReplayRecoveryChecks {
		return api.ErrAlertRuleInvalid("recovery_confirmation_checks must be 1 or 2")
	}
	if checks == api.AnomalyReplayRecoveryChecks && !api.IsAnomalyAlertComparison(comparison) {
		return api.ErrAlertRuleInvalid("two-check recovery requires a baseline comparison")
	}
	return nil
}

func validateAlertRuleBody(req api.CreateAlertRuleRequest) *api.Problem {
	if p := validateAlertRecoveryChecks(alertRecoveryChecksFrom(req.RecoveryConfirmationChecks), req.Comparison); p != nil {
		return p
	}
	if req.ObserveOnly && !api.IsAnomalyAlertComparison(req.Comparison) {
		return api.ErrAlertRuleInvalid("observe_only requires a baseline comparison")
	}
	if p := validateAlertEnvironmentMode(req.EnvironmentScope, req.Metric, req.Comparison, req.ObserveOnly, alertRuleActionFrom(req.Action)); p != nil {
		return p
	}
	if p := api.ValidateMCPReadinessAlertScope(req.Metric, req.MCPReadinessScope); p != nil {
		return p
	}
	minCalls, forMinutes := api.MCPProtocolAlertDefaults(req.Metric, req.MCPMinCalls, req.MCPForMinutes)
	if p := api.ValidateMCPProtocolAlert(req.Metric, req.Comparison, req.WindowSpec, req.Threshold, minCalls, forMinutes); p != nil {
		return p
	}

	if p := appevents.ValidateEventConsumerAlert(req.Metric, req.EventSubscriptionID, req.WindowSpec); p != nil {
		return p
	}
	if p := edgerules.ValidateActivityAlert(req.Metric, req.EdgeRuleID, req.WindowSpec); p != nil {
		return p
	}
	if p := edgerules.ValidateCacheRefreshWakeThreshold(req.Metric, req.Comparison, req.Threshold); p != nil {
		return p
	}
	if p := validateAlertRollbackWindow(alertRollbackWindowFrom(req.PostDeployRollbackWindowSeconds), string(alertRuleActionFrom(req.Action)),
		req.Metric, req.Comparison, req.WindowSpec, req.Threshold); p != nil {
		return p
	}
	if !api.AllowedAlertRuleMetric(req.Metric) {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("metric must be one of error_rate_pct, latency_p50_ms, latency_p95_ms, latency_p99_ms, cold_start_pct, request_count, %s", alertRuleMetricFailedInvocations))
	}
	if api.IsAnomalyAlertComparison(req.Comparison) {
		// Create routes are app-scoped by path (ADR-744 requires it).
		if reason := api.ValidateAnomalyAlertRule(req.Metric, req.Comparison, req.Threshold, true); reason != "" {
			return api.ErrAlertRuleInvalid(reason)
		}
	} else if !api.AllowedAlertRuleComparison(req.Comparison) {
		return api.ErrAlertRuleInvalid("comparison must be one of gt, gte, lt, lte, above_baseline, below_baseline")
	}
	if !api.AllowedAlertRuleWindowSpec(req.WindowSpec) {
		return api.ErrAlertRuleInvalid("window_spec must be one of 5m, 15m, 1h, 6h, 24h, 7d, 15d")
	}
	if req.FailureSource != "" && !api.AllowedAlertRuleFailureSource(req.FailureSource) {
		return api.ErrAlertRuleInvalid("failure_source must be one of any, cron, queue, delayed_task, async_invoke, inbound_webhook (or empty)")
	}
	// Issue #976 / ADR-122 / SAFE-RELEASES-B: Action is the
	// new seam-routing field on alert_rules. nil on the wire
	// defaults to 'webhook' (legacy Dispatcher fan-out) so
	// every pre-PR body stays byte-identical. A non-nil value
	// must be in pkg/api.AllowedAlertRuleActions; the schema
	// alert_rules_action_chk is the second-line defence.
	if req.Action != nil && !api.AllowedAlertRuleAction(*req.Action) {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("action must be one of %v (or omitted for webhook)", api.AllowedAlertRuleActions))
	}
	if req.Action != nil && !api.AlertRuleActionAllowedForMetric(req.Metric, *req.Action) {
		return api.ErrAlertRuleInvalid(alertMetricActionRestriction(req.Metric))
	}
	if !api.IsFiniteFloat(req.Threshold) {
		return api.ErrAlertRuleInvalid("threshold must be a finite number")
	}
	if reason := api.AlertThresholdUnreachable(req.Metric, req.Comparison, req.Threshold); reason != "" {
		return api.ErrAlertRuleInvalid(reason)
	}
	if req.CooldownMinutes != nil {
		if *req.CooldownMinutes < api.AlertRuleCooldownMinMinutes || *req.CooldownMinutes > api.AlertRuleCooldownMaxMinutes {
			return api.ErrAlertRuleInvalid(fmt.Sprintf("cooldown_minutes must be in [%d, %d]", api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes))
		}
	}
	if req.WebhookURL == "" && req.WebhookSecret == "" {
		if len(req.ChannelIDs) == 0 && !req.ObserveOnly {
			return api.ErrAlertRuleInvalid("set webhook_url and webhook_secret, or deliver to notification channels with channel_ids")
		}
		return nil // channel-only rule (ADR-749)
	}
	if len(req.WebhookSecret) == 0 {
		return api.ErrAlertRuleInvalid("webhook_secret must be non-empty")
	}
	// Cap on raw bytes (UTF-8) — matches what SealBytes will
	// actually encrypt. Counting characters (runes) would let a
	// multi-byte payload pass the validator and then fail at the
	// seal boundary. PR review finding F5: byte vs rune.
	if len(req.WebhookSecret) > api.AlertRuleWebhookSecretMaxBytes {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("webhook_secret exceeds %d-byte cap", api.AlertRuleWebhookSecretMaxBytes))
	}
	if _, err := url.ParseRequestURI(req.WebhookURL); err != nil {
		return api.ErrAlertRuleInvalid("webhook_url is not a valid URL")
	}
	if !strings.HasPrefix(req.WebhookURL, "https://") && !strings.HasPrefix(req.WebhookURL, "http://") {
		return api.ErrAlertRuleInvalid("webhook_url must be http(s)")
	}
	return nil
}

// validateAlertRuleRowUpdate is the update-side validator. The
// merged row (existing + request) is checked against the same
// closed-vocab + threshold + cooldown + secret-size rules as the
// create path. Cooldown is optional on update so a nil merge is
// fine. Secret is also optional: nil means "don't reseal".
func validateAlertRuleRowUpdate(merged state.AlertRule) *api.Problem {
	if merged.RecoveryConfirmationChecks != 0 {
		if p := validateAlertRecoveryChecks(merged.RecoveryConfirmationChecks, string(merged.Comparison)); p != nil {
			return p
		}
	}
	if merged.ObserveOnly && !api.IsAnomalyAlertComparison(string(merged.Comparison)) {
		return api.ErrAlertRuleInvalid("observe_only requires a baseline comparison")
	}
	if p := validateAlertEnvironmentMode(merged.EnvironmentScope, string(merged.Metric), string(merged.Comparison), merged.ObserveOnly, merged.Action); p != nil {
		return p
	}
	if p := api.ValidateMCPReadinessAlertScope(string(merged.Metric), merged.MCPReadinessScope); p != nil {
		return p
	}
	if p := api.ValidateMCPProtocolAlert(string(merged.Metric), string(merged.Comparison), string(merged.WindowSpec), merged.Threshold, merged.MCPMinCalls, merged.MCPForMinutes); p != nil {
		return p
	}
	if p := api.ValidateRouteInsightAlert(string(merged.Metric), string(merged.WindowSpec), merged.AppID); p != nil {
		return p
	}
	if p := api.ValidateRouteAlert(string(merged.Metric), string(merged.WindowSpec), merged.AppID); p != nil {
		return p
	}
	if p := api.ValidateSandboxRefusalAlert(string(merged.Metric), string(merged.Comparison), string(merged.WindowSpec), merged.Threshold); p != nil {
		return p
	}
	if p := api.ValidateCronMissedRunsAlert(string(merged.Metric), string(merged.Comparison), merged.Threshold, merged.AppID, merged.EnvironmentID); p != nil {
		return p
	}
	if p := api.ValidateAgentAlert(string(merged.Metric), string(merged.Comparison), merged.Threshold, merged.AppID, merged.EnvironmentID); p != nil {
		return p
	}
	if api.IsMCPProtocolMetric(string(merged.Metric)) && merged.AppID == "" {
		return api.ErrAlertRuleInvalid("MCP performance alerts require an app")
	}

	if p := appevents.ValidateEventConsumerAlert(string(merged.Metric), merged.EventSubscriptionID, string(merged.WindowSpec)); p != nil {
		return p
	}
	if p := edgerules.ValidateActivityAlert(string(merged.Metric), merged.EdgeRuleID, string(merged.WindowSpec)); p != nil {
		return p
	}
	if p := edgerules.ValidateCacheRefreshWakeThreshold(string(merged.Metric), string(merged.Comparison), merged.Threshold); p != nil {
		return p
	}
	if merged.PostDeployRollbackWindowSeconds > 0 && merged.AppID == "" {
		return api.ErrAlertRuleInvalid("post-deploy rollback requires an app-scoped rule")
	}
	if p := validateAlertRollbackWindow(merged.PostDeployRollbackWindowSeconds, string(merged.Action),
		string(merged.Metric), string(merged.Comparison), string(merged.WindowSpec), merged.Threshold); p != nil {
		return p
	}
	if _, ok := api.TrimNonEmpty(merged.Name); !ok {
		return api.ErrAlertRuleInvalid("name must be non-empty")
	}
	if !api.AllowedAlertRuleMetric(string(merged.Metric)) {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("metric must be one of error_rate_pct, latency_p50_ms, latency_p95_ms, latency_p99_ms, cold_start_pct, request_count, %s", alertRuleMetricFailedInvocations))
	}
	if api.IsAnomalyAlertComparison(string(merged.Comparison)) {
		if reason := api.ValidateAnomalyAlertRule(string(merged.Metric), string(merged.Comparison), merged.Threshold, merged.AppID != ""); reason != "" {
			return api.ErrAlertRuleInvalid(reason)
		}
	} else if !api.AllowedAlertRuleComparison(string(merged.Comparison)) {
		return api.ErrAlertRuleInvalid("comparison must be one of gt, gte, lt, lte, above_baseline, below_baseline")
	}
	if !api.AllowedAlertRuleWindowSpec(string(merged.WindowSpec)) {
		return api.ErrAlertRuleInvalid("window_spec must be one of 5m, 15m, 1h, 6h, 24h, 7d, 15d")
	}
	if merged.FailureSource != "" && !api.AllowedAlertRuleFailureSource(string(merged.FailureSource)) {
		return api.ErrAlertRuleInvalid("failure_source must be one of any, cron, queue, delayed_task, async_invoke, inbound_webhook (or empty)")
	}
	// Issue #976 / ADR-122 / SAFE-RELEASES-B: Action must
	// round-trip through the merged row check too, so a PATCH
	// can't sneak an out-of-set value past the create-path
	// validator.
	if merged.Action != "" && !api.AllowedAlertRuleAction(string(merged.Action)) {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("action must be one of %v (or empty for webhook)", api.AllowedAlertRuleActions))
	}
	if !api.AlertRuleActionAllowedForMetric(string(merged.Metric), string(merged.Action)) {
		return api.ErrAlertRuleInvalid(alertMetricActionRestriction(string(merged.Metric)))
	}
	if merged.Metric == state.AlertMetricCustomMetric {
		if p := validateCustomMetricAlertWindow(string(merged.WindowSpec)); p != nil {
			return p
		}
	}
	if merged.Metric == state.AlertMetricLogSearchMatches {
		if p := logsearch.ValidateAlertWindow(string(merged.WindowSpec)); p != nil {
			return p
		}
	}
	if !api.IsFiniteFloat(merged.Threshold) {
		return api.ErrAlertRuleInvalid("threshold must be a finite number")
	}
	if merged.CooldownMinutes < api.AlertRuleCooldownMinMinutes || merged.CooldownMinutes > api.AlertRuleCooldownMaxMinutes {
		return api.ErrAlertRuleInvalid(fmt.Sprintf("cooldown_minutes must be in [%d, %d]", api.AlertRuleCooldownMinMinutes, api.AlertRuleCooldownMaxMinutes))
	}
	if merged.WebhookURL == "" {
		return nil // channel-only rule (ADR-749); the handler checks it keeps a channel
	}
	if _, err := url.ParseRequestURI(merged.WebhookURL); err != nil {
		return api.ErrAlertRuleInvalid("webhook_url is not a valid URL")
	}
	if !strings.HasPrefix(merged.WebhookURL, "https://") && !strings.HasPrefix(merged.WebhookURL, "http://") {
		return api.ErrAlertRuleInvalid("webhook_url must be http(s)")
	}
	return nil
}

// alertTriggerUnreachableOnUpdate refuses a threshold that can never fire
// only when the update changes the trigger. A rule saved before the check
// (e.g. error_rate_pct gt 500) can still be renamed, muted or disabled.
func alertTriggerUnreachableOnUpdate(existing, merged state.AlertRule) *api.Problem {
	if merged.Metric == existing.Metric && merged.Comparison == existing.Comparison && merged.Threshold == existing.Threshold {
		return nil
	}
	if reason := api.AlertThresholdUnreachable(string(merged.Metric), string(merged.Comparison), merged.Threshold); reason != "" {
		return api.ErrAlertRuleInvalid(reason)
	}
	return nil
}

func alertMetricActionRestriction(metric string) string {
	return api.AlertMetricActionRestriction(metric)
}

// alertRuleRowForValidation folds an existing row + a partial update
// request into a merged state.AlertRule suitable for the update
// validator. Used by validateAlertRuleRowUpdate so the validator
// sees the post-patch shape, not just the partial request.
func alertRuleRowForValidation(existing state.AlertRule, req api.UpdateAlertRuleRequest) state.AlertRule {
	merged := existing
	if req.MCPMinCalls != nil {
		merged.MCPMinCalls = *req.MCPMinCalls
	}
	if req.MCPForMinutes != nil {
		merged.MCPForMinutes = *req.MCPForMinutes
	}
	if req.PostDeployRollbackWindowSeconds != nil {
		merged.PostDeployRollbackWindowSeconds = *req.PostDeployRollbackWindowSeconds
	}
	if req.Name != nil {
		merged.Name = *req.Name
	}
	if req.Enabled != nil {
		merged.Enabled = *req.Enabled
	}
	if req.ObserveOnly != nil {
		merged.ObserveOnly = *req.ObserveOnly
	}
	if req.EnvironmentScope != nil {
		merged.EnvironmentScope = *req.EnvironmentScope
	}
	if req.Metric != nil {
		merged.Metric = state.AlertMetric(*req.Metric)
	}
	if req.Comparison != nil {
		merged.Comparison = state.AlertComparison(*req.Comparison)
	}
	if req.Threshold != nil {
		merged.Threshold = *req.Threshold
	}
	if req.WindowSpec != nil {
		merged.WindowSpec = state.AlertWindowSpec(*req.WindowSpec)
	}
	// Issue #976 / ADR-122 / SAFE-RELEASES-B: merge Action
	// through so the row-update validator sees the post-patch
	// shape (mirrors Metric / Comparison / WindowSpec).
	if req.Action != nil {
		merged.Action = state.AlertAction(*req.Action)
	}
	if req.WebhookURL != nil {
		merged.WebhookURL = *req.WebhookURL
	}
	if req.CooldownMinutes != nil {
		merged.CooldownMinutes = *req.CooldownMinutes
	}
	if req.RecoveryConfirmationChecks != nil {
		merged.RecoveryConfirmationChecks = *req.RecoveryConfirmationChecks
	}
	if req.NotifyResolved != nil {
		merged.NotifyResolved = *req.NotifyResolved
	}
	if req.JobName != nil {
		merged.JobName = *req.JobName
	}
	if req.CronID != nil {
		merged.CronID = *req.CronID
	}
	if req.AgentName != nil {
		merged.AgentName = *req.AgentName
	}
	if req.AgentScoreName != nil {
		merged.AgentScoreName = *req.AgentScoreName
	}
	return merged
}

// validateFailureSourceFamily enforces the xor_chk constraint at
// the API boundary so a customer submitting
// {metric: failed_invocations, failure_source: ""} gets a clean
// 400 instead of a 503 with the underlying constraint-violation
// error from the DB.
func validateFailureSourceFamily(req api.CreateAlertRuleRequest) *api.Problem {
	if req.Metric == string(state.AlertMetricFailedInvocs) {
		if req.FailureSource == "" {
			return api.ErrAlertRuleInvalid("failure_source must be set when metric is failed_invocations")
		}
	} else {
		if req.FailureSource != "" {
			return api.ErrAlertRuleInvalid("failure_source must be empty when metric is not failed_invocations")
		}
	}
	return nil
}

// alertRuleFamily partitions the metric vocabulary into the two
// xor_chk families: failed_invocations needs failure_source set;
// every other metric needs it empty. Used by the metric-family
// swap check in updateAlertRule.
func alertRuleFamily(m state.AlertMetric) string {
	if api.IsEventConsumerAlertMetric(string(m)) {
		return "event_consumer"
	}
	if m == state.AlertMetricCacheRefreshWakes {
		return api.AlertMetricCacheRefreshWakes
	}
	if api.IsEdgeRuleAlertMetric(string(m)) {
		return "edge_rule"
	}
	if m == state.AlertMetricFailedInvocs {
		return alertRuleMetricFailedInvocations
	}
	if m == state.AlertMetricCustomMetric {
		// The rule's custom_metric_name only means something for this
		// metric (alert_rules_custom_metric_chk); swapping away would orphan it.
		return api.AlertRuleMetricCustomMetric
	}
	if m == state.AlertMetricLogSearchMatches {
		// log_query only means something for this metric (alert_rules_log_search_chk).
		return api.AlertRuleMetricLogSearchMatches
	}
	if api.IsSLOAlertMetric(string(m)) {
		// slo_id only means something for these metrics (alert_rules_slo_chk).
		return "slo"
	}
	if api.IsSyntheticCheckAlertMetric(string(m)) {
		// synthetic_check_id only means something for these metrics.
		return "synthetic_check"
	}
	return "other"
}

// resolveAndCheckEgress parses the URL, resolves the host via the
// system resolver, and runs every returned IP through
// oci.EgressIPAllowed. ANY denied IP short-circuits to 403
// image_egress_denied (CodeQL go/log-injection: ErrAlertRuleInvalid
// is for body validation, not network policy — 403 is correct for
// SSRF).
//
// Mirror of pkg/oci.EgressDialContext's resolve-then-check loop;
// pre-validating here stops the customer from configuring a webhook
// URL we know the dispatcher (PR 4) would never be able to reach.
// Defense in depth: meterd re-validates on every dispatch in case
// the IP set rotates between create-time and fire-time.
//
// PR review finding F6 noted that we use net.DefaultResolver here
// rather than an egress-aware resolver. pkg/oci does not yet expose
// a standalone resolver handle (EgressDialContext wraps a net.Dialer
// and the resolver lives inside that). The dispatch-time re-check
// is the load-bearing layer — the create-time check is a fast-path
// that catches obvious misconfigurations. We accept the small
// resolver-discrepancy window because the dispatcher re-validates
// every fire using the same oci.EgressIPAllowed predicate.
// invalidTargetURL keeps the alert_rule_invalid code callers route on, with
// a title that fits every caller: webhook, log drain and tenant webhook
// creation answered "Invalid alert rule" (prod 2026-11-19).
func invalidTargetURL(reason string) *api.Problem {
	problem := api.ErrAlertRuleInvalid(reason)
	problem.Title = "Invalid target URL"
	return problem
}

func resolveAndCheckEgress(c context.Context, rawURL string) *api.Problem {
	u, err := url.Parse(rawURL)
	if err != nil {
		return invalidTargetURL("the URL is not valid")
	}
	host := u.Hostname()
	if host == "" {
		return invalidTargetURL("the URL must include a host")
	}
	if legacyNumericHost(host) {
		return invalidTargetURL(fmt.Sprintf("the URL's host %s is a numeric address in a legacy form; use a hostname or a dotted IPv4 address", host))
	}
	// Resolve. If the host doesn't resolve at create-time we
	// don't 403 — the customer might be staging a rule that fires
	// later when DNS is back. The dispatcher re-resolves on every
	// fire and will 503 the dispatch if the IP is still missing.
	//
	// The LookupIPAddr error is intentionally discarded (the
	// customer-facing posture is "missing DNS isn't a validation
	// failure, it's a future-fire failure"); nilerr is satisfied
	// because we only return nil on the no-IPs path, never on a
	// non-nil err path. The error path falls through to the
	// IP-iteration loop where len(ips)==0 means "nothing to check,
	// caller proceeds".
	ips, _ := net.DefaultResolver.LookupIPAddr(c, host)
	if len(ips) == 0 {
		return nil
	}
	for _, ipa := range ips {
		addr, ok := netip.AddrFromSlice(ipa.IP)
		if !ok {
			continue
		}
		if !oci.EgressIPAllowed(addr.Unmap()) {
			return &api.Problem{
				Status: 403,
				Type:   docsTypeBase + "/image-egress-denied",
				Title:  "Egress denied",
				// Log drains, webhooks, channels and realtime hosts share this
				// check; "webhook_url" named a field a log drain does not have
				// (Hunt 14 H14-66). The code stays stable for clients.
				Detail: fmt.Sprintf("the URL's host %s resolves to %s, which is in the egress denylist (private, link-local and metadata ranges)", host, ipa.IP),
				Code:   api.CodeImageEgressDenied,
			}
		}
	}
	return nil
}

// ptrAlertMetric / ptrAlertComparison / ptrAlertWindowSpec convert
// the *string DTO fields to *state.AlertMetric / *state.AlertComparison
// / *state.AlertWindowSpec. nil in → nil out; non-nil string in →
// typed pointer out. The chain keeps pkg/api free of the typed
// enums at the DTO layer.
func ptrAlertMetric(p *string) *state.AlertMetric {
	if p == nil {
		return nil
	}
	v := state.AlertMetric(*p)
	return &v
}

func ptrAlertComparison(p *string) *state.AlertComparison {
	if p == nil {
		return nil
	}
	v := state.AlertComparison(*p)
	return &v
}

func ptrAlertWindowSpec(p *string) *state.AlertWindowSpec {
	if p == nil {
		return nil
	}
	v := state.AlertWindowSpec(*p)
	return &v
}

// legacyNumericHost reports a host that is not a canonical IP address but
// whose last label is numeric: "2130706433", "127.1" or "0x7f000001". C
// resolvers read these as IPv4 addresses (inet_aton) while Go's resolver
// does not resolve them, so the egress check above saw no address and a
// rule pointing at 127.0.0.1 was saved (production, 2026-11-09). No real
// hostname ends in a numeric label (RFC 3696 §2) (ADR-20261110090000).
func legacyNumericHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	last := strings.ToLower(labels[len(labels)-1])
	if last == "" {
		return false
	}
	digits := strings.TrimPrefix(last, "0x")
	hex := digits != last
	if digits == "" {
		return hex
	}
	for _, r := range digits {
		if r >= '0' && r <= '9' || hex && r >= 'a' && r <= 'f' {
			continue
		}
		return false
	}
	return true
}
