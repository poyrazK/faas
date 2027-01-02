// handlers_queue_controls.go — ADR-124 deployment queue controls.
//
// Four handlers covering cancel / reorder / clear (single) /
// clear-obsolete. Each handler is ≤50 lines per CLAUDE.md
// ("Handlers ≤ 50 lines — extract"). The pgstore-layer state
// machine + CAS guards live in pkg/state/pgstore.go near
// MarkDeploymentSuperseded (:5092); these handlers do no
// state-machine policy and only translate store sentinels to
// the canonical RFC 7807 problem.
//
// The {id} → {app → account} IDOR check is the same pattern as
// updateDeploymentMinInstances at handlers_ext.go:1320.
package apidserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/state"
)

// buildChangedPayload is the wire shape for db.NotifyBuildChanged
// (matched by the decoder in cmd/builderd/main.go's
// handleBuildCancelled). Keep field names in sync with the doc
// comment on db/notify.go for the same channel.
type buildChangedPayload struct {
	BuildID      string `json:"build_id"`
	DeploymentID string `json:"deployment_id"`
	Status       string `json:"status"`
	Reason       string `json:"reason"`
	Cascade      bool   `json:"cascade"`
}

// resolveDeploymentAccount is the cross-handler IDOR gate. It
// loads the deployment row, the parent app, and asserts the
// caller's account owns the app. Returns the deployment + app on
// success; writes a 404 on every failure (a path-id exists but
// belongs to another account is indistinguishable from "no such
// row" — same response, same body). Used by all four handlers.
func (s *server) resolveDeploymentAccount(w http.ResponseWriter, r *http.Request, acct state.Account, id string) (state.Deployment, state.App, bool) {
	d, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such deployment")
		return state.Deployment{}, state.App{}, false
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return state.Deployment{}, state.App{}, false
	}
	// An app-scoped route must also bind the deployment to that exact app.
	// Two apps may share a legacy account while belonging to different orgs.
	if slug := r.PathValue("slug"); slug != "" && app.Slug != slug {
		s.notFound(w, "no such deployment")
		return state.Deployment{}, state.App{}, false
	}
	return d, app, true
}

// handleCancelDeployment — POST /v1/apps/{slug}/deployments/{id}/cancel.
//
// Body: {"reason"?: "user"|"auto_quota"|"auto_health"|"system"}
// 200 → {id, status:"cancelled", cancelled_at}; the pg_notify
// deployment_changed payload fires from the apidsource path after
// commit. Live deployments return 409 with the canonical
// "use deploys rollback" hint. Stops at the deployment row flip —
// the Firecracker VM tear-down is the builderd cancel-LISTEN
// goroutine's job (pkg/builderd/builderd.go).
func (s *server) handleCancelDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	reason := state.CancelReasonUser
	if r.ContentLength != 0 {
		var req struct {
			Reason string `json:"reason"`
		}
		if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"invalid cancel body", "body must be JSON with an optional reason"))
			return
		}
		if req.Reason != "" {
			parsed := state.CancelReason(req.Reason)
			if !parsed.IsValid() {
				api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
					"invalid cancel_reason",
					"reason must be one of user|auto_quota|auto_health|system"))
				return
			}
			reason = parsed
		}
	}
	priorD, app, ok := s.resolveDeploymentAccount(w, r, acct, id)
	if !ok {
		return
	}
	// ADR-124 audit trail: capture priorStatus BEFORE the
	// CancelDeploymentTx so the audit row records the pre-flip
	// status (CancelDeploymentTx returns the post-flip row,
	// which would always be "cancelled" and useless for the
	// SOC 2 CC7.2 reader).
	priorStatus := string(priorD.Status)
	d, cancelledBuilds, activityOutboxID, err := s.cancelDeploymentWithActivity(r.Context(), r, acct, app, priorD, reason, false)
	switch {
	case errors.Is(err, state.ErrNotFound):
		s.notFound(w, "no such deployment")
	case errors.Is(err, state.ErrCancelLiveForbidden):
		s.ops.ObserveDeploymentCancelled("live_forbidden")
		api.WriteProblem(w, api.ErrDeploymentCancelLiveForbidden(id))
	case errors.Is(err, state.ErrInvalidStateTransition):
		s.ops.ObserveDeploymentCancelled("not_cancellable")
		api.WriteProblem(w, api.ErrDeploymentCancelNotCancellable(id))
	case err != nil:
		s.ops.ObserveDeploymentCancelled("error")
		writeCustomerInternalProblem(w, r, s.log, "cancel deployment",
			"Gregale could not cancel this deployment.",
			"Refresh the deployment status before retrying.", err)
	default:
		if activityOutboxID > 0 {
			s.deliverOrgActivityOutbox(r.Context(), activityOutboxID)
		}
		// ADR-124: fire one build_changed pg_notify per cascade-cancelled
		// build so builderd's cancel-LISTEN goroutine can call VM.Cancel
		// on each in-flight VM. Fire-and-forget — the row flip already
		// succeeded; the VM kill is best-effort (ReaperLoop is the safety net).
		ctx := r.Context()
		for _, buildID := range cancelledBuilds {
			payload := buildChangedPayload{BuildID: buildID, DeploymentID: id, Status: "cancelled", Reason: string(reason), Cascade: true}
			raw, _ := json.Marshal(payload)
			if err := s.notif.Notify(ctx, db.NotifyBuildChanged, string(raw)); err != nil {
				slog.Warn("apid: cancel build_changed notify", "build", buildID, "err", err)
			}
		}
		s.ops.ObserveDeploymentCancelled("ok")
		// ADR-124 audit emission: one row per successful cancel.
		// Best-effort — `a.Emit` swallows marshal/append errors
		// per pkg/audit/audit.go:255-258; we don't gate the
		// HTTP response on it.
		reconcile.EmitDeploymentCancelled(ctx, s.audit.pkgAuditor(), acct.ID, d.ID, app.Slug, priorStatus, string(reason))
		writeJSON(w, http.StatusOK, map[string]any{
			"id":               d.ID,
			"status":           d.Status,
			"cancelled_at":     d.CancelledAt,
			"cancel_reason":    d.CancelReason,
			"cancelled_builds": cancelledBuilds,
		})
	}
}

// handleReorderDeployment — POST /v1/deployments/{id}/reorder.
//
// Body: {"priority": <int 0..1000>}. Plan-gated via
// Plan.QueueControlsAllowed() (Free=false; Hobby/Pro/Scale=true).
// 0 = "deploy immediately" (the UI's ↑ button); 100 = the FIFO
// default; 1000 = background rebuild. Refuses non-DeployPending
// rows with 409 so a reorder can't race against the builderd
// claim path.
func (s *server) handleReorderDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, app, ok := s.resolveDeploymentAccount(w, r, acct, id)
	if !ok {
		return
	}
	if !acct.Plan.QueueControlsAllowed() {
		s.ops.ObserveDeploymentReorder("plan_disabled")
		api.WriteProblem(w, api.ErrPlanReorderDisabled(acct.Plan))
		return
	}
	var req struct {
		Priority *int `json:"priority"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Priority == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"priority required",
			"body must be {\"priority\": <int in [0,1000]>}"))
		return
	}
	// ADR-124 audit trail: capture the pre-update priority
	// before ReorderDeployment runs so the audit row records
	// the transition (e.g. 100 → 50 vs 100 → 0
	// "deploy-immediately").
	oldPriority := d.Priority
	if err := s.store.ReorderDeployment(r.Context(), d.ID, *req.Priority, acct.ID); err != nil {
		switch {
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such deployment")
		case errors.Is(err, state.ErrReorderNotPending):
			s.ops.ObserveDeploymentReorder("not_pending")
			api.WriteProblem(w, api.ErrDeploymentReorderNotPending(id))
		case errors.Is(err, state.ErrPriorityOutOfRange):
			s.ops.ObserveDeploymentReorder("out_of_range")
			api.WriteProblem(w, api.ErrDeploymentReorderPriorityInvalid(*req.Priority))
		default:
			s.ops.ObserveDeploymentReorder("error")
			writeCustomerInternalProblem(w, r, s.log, "reorder deployment",
				"Gregale could not change this deployment's queue position.",
				"Refresh the deployment status before retrying.", err)
		}
		return
	}
	s.ops.ObserveDeploymentReorder("ok")
	// ADR-124 audit emission: one row per successful reorder.
	reconcile.EmitDeploymentReordered(r.Context(), s.audit.pkgAuditor(), acct.ID, d.ID, app.Slug, oldPriority, *req.Priority)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "priority": *req.Priority})
}

// handleClearDeployment — DELETE /v1/deployments/{id}.
//
// Soft-delete; status intentionally untouched (admin audit trail).
// 200 → {"id", "deleted_at"}. Free-allowed. Live deployments
// return 409: clearing a live row would orphan INV 3 / INV 4
// invariants. Customers should use `gregale deploys rollback`
// for that. In-flight rows also return 409: hiding does not stop
// the pipeline, so they must be cancelled first.
func (s *server) handleClearDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, app, ok := s.resolveDeploymentAccount(w, r, acct, id)
	if !ok {
		return
	}
	if err := s.store.ClearDeployment(r.Context(), id, acct.ID); err != nil {
		switch {
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such deployment")
		case errors.Is(err, state.ErrCancelLiveForbidden):
			s.ops.ObserveDeploymentCleared("live_forbidden")
			api.WriteProblem(w, api.ErrDeploymentCancelLiveForbidden(id))
		case errors.Is(err, state.ErrClearInFlightForbidden):
			s.ops.ObserveDeploymentCleared("in_flight")
			api.WriteProblem(w, api.ErrDeploymentHideInFlight(id, string(d.Status)))
		case errors.Is(err, state.ErrClearTaggedBuild):
			s.ops.ObserveDeploymentCleared("tagged")
			api.WriteProblem(w, api.ErrSandboxTemplateBuildTagged(id))
		default:
			s.ops.ObserveDeploymentCleared("error")
			writeCustomerInternalProblem(w, r, s.log, "clear deployment",
				"Gregale could not clear this deployment.",
				"Refresh the deployment status before retrying.", err)
		}
		return
	}
	s.ops.ObserveDeploymentCleared("ok")
	// ADR-124 audit emission: one row per successful clear.
	// Best-effort — the soft-delete already committed, the row
	// is gone; the audit row exists independently.
	reconcile.EmitDeploymentCleared(r.Context(), s.audit.pkgAuditor(), acct.ID, d.ID, app.Slug, string(d.Status))
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": true, "deleted_at": time.Now().UTC()})
}

// handleClearObsoleteDeployments — POST /v1/apps/{slug}/deployments/clear-obsolete.
//
// App-scoped bulk soft-delete of terminal-but-not-current
// deployments (status ∈ {superseded, failed, cancelled}). The
// "current + previous" retention window is enforced inside the
// store (ClearObsoleteDeployments) — INV 3 stays satisfied.
// Plan-gated via QueueControlsAllowed.
//
// Body: {"older_than"?: "168h"} — the app comes from the URL
// slug, not the body (the slug path-resolves the app which
// carries the IDOR gate). The body only carries the
// optional older-than cutoff (default 168h = 7d, matching the
// imaged nightly GC cycle).
func (s *server) handleClearObsoleteDeployments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !acct.Plan.QueueControlsAllowed() {
		s.ops.ObserveDeploymentClearObsolete("plan_disabled")
		api.WriteProblem(w, api.ErrPlanReorderDisabled(acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req struct {
		OlderThan string `json:"older_than"` // duration, e.g. "168h"
	}
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"invalid clear-obsolete body", "body must be JSON with an optional older_than"))
		return
	}
	olderThan, prob := clearObsoleteOlderThan(req.OlderThan)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	count, err := s.store.ClearObsoleteDeployments(r.Context(), app.ID, time.Now().UTC().Add(-olderThan))
	if err != nil {
		s.ops.ObserveDeploymentClearObsolete("error")
		writeCustomerInternalProblem(w, r, s.log, "clear obsolete deployments",
			"Gregale could not clear obsolete deployments.",
			"Retry the request in a moment; if it continues, contact support.", err)
		return
	}
	s.ops.ObserveDeploymentClearObsolete("ok")
	// ADR-124 audit emission: one row per successful
	// clear-obsolete (clearedCount = 0 still emits — the caller
	// asked, the store found nothing).
	reconcile.EmitClearObsoleteDeployments(r.Context(), s.audit.pkgAuditor(), acct.ID, app.ID, count, olderThan.String())
	writeJSON(w, http.StatusOK, map[string]any{"app_slug": app.Slug, "count": count, "older_than": olderThan.String()})
}

// clearObsoleteOlderThan parses clear-obsolete's older_than: a Go duration,
// zero or more, 168h when omitted. An unreadable value used to fall back to
// 168h silently, and a negative one moved the cutoff into the future, which
// cleared every eligible deployment.
func clearObsoleteOlderThan(raw string) (time.Duration, *api.Problem) {
	if raw == "" {
		return 168 * time.Hour, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "invalid older_than",
			fmt.Sprintf("older_than %q must be a non-negative duration such as 168h", raw))
	}
	return d, nil
}
