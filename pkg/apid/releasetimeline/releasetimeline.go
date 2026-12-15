// Package releasetimeline composes one release's phase and history from
// what Gregale already records about it (ADR-20261022120744): the
// deployment row, its audit rows with the ADR-1447 decisions, its approval
// state and its schedule. It is pure, so apid serves it and tests pin it
// without a store.
package releasetimeline

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// AuditRow is one deployment_audit row.
type AuditRow struct {
	ID    int64
	At    time.Time
	Kind  string
	Actor string
	Data  json.RawMessage
}

// Release names another release of the app.
type Release struct {
	ID       string
	Revision int
	// At is when a replacing release took over.
	At time.Time
}

// Inputs is everything the timeline is built from.
type Inputs struct {
	// Deployment is the release as GET /v1/deployments/{id} serves it, with
	// its rollout decision, current hold and schedule.
	Deployment api.DeploymentResponse
	App        string
	// AutoRollbackReason records what triggered a rollback request.
	AutoRollbackReason string
	Rollback           *api.RollbackOperation
	// Watched means the post-release watch judges the release after its
	// rollout completes (ADR-1445).
	Watched                    bool
	WatchWindow                time.Duration
	EventLossWatch             *api.ReleaseEventLossWatch
	EventExecutionWatch        *api.ReleaseEventExecutionWatch
	EventHandlerCheck          *api.ReleaseEventHandlerCheck
	EventRoutingIncidents      []api.ReleaseEventRoutingIncident
	EventRoutingReceiptWatches []api.ReleaseEventRoutingReceiptWatch
	EventRecovery              *api.ReleaseEventRecoveryStatus
	Stable                     *Release
	ReplacedBy                 *Release
	Audit                      []AuditRow
	// AuditTruncated means older audit rows were not read.
	AuditTruncated bool
	Approval       *api.ReleaseApprovalStatus
	// Actor names an audit row's actor for people; nil keeps it as written.
	Actor func(string) string
	Now   time.Time
}

// Build returns the release's timeline.
func Build(in Inputs) api.ReleaseTimeline {
	d := in.Deployment
	out := api.ReleaseTimeline{DeploymentID: d.ID, App: in.App, Revision: d.Revision, Scope: d.Scope, Status: d.Status,
		TrafficPercent: d.TrafficPercent, CanaryStep: d.CanaryStep, CanaryTotalSteps: d.CanaryTotalSteps, CreatedAt: d.CreatedAt,
		DeployedBy: d.DeployedBy, CommitSHA: d.CommitSHA, PRNumber: d.PRNumber, Tag: d.Tag, Reason: d.Reason,
		Schedule: d.ScheduledRelease, CanaryCachePreparation: d.CanaryCachePreparation, Truncated: in.AuditTruncated, Events: []api.ReleaseTimelineEvent{}}
	if in.Stable != nil {
		out.StableDeploymentID, out.StableRevision = in.Stable.ID, in.Stable.Revision
	}
	if in.ReplacedBy != nil {
		out.ReplacedByDeploymentID, out.ReplacedByRevision = in.ReplacedBy.ID, in.ReplacedBy.Revision
	}
	if in.Approval != nil && in.Approval.State != api.ReleaseApprovalStateNotRequired {
		out.Approval = in.Approval
	}
	watchUntil, watched := watchEnd(in)
	if watched {
		out.WatchUntil = watchUntil.Format(time.RFC3339)
	}
	out.EventLossWatch = in.EventLossWatch
	out.EventExecutionWatch = in.EventExecutionWatch
	out.EventHandlerCheck = in.EventHandlerCheck
	out.EventRecovery = in.EventRecovery
	b := builder{in: in}
	b.created()
	b.schedule(d.ScheduledRelease)
	b.canaryCache(d.CanaryCachePreparation)
	b.approval(out.Approval)
	b.audit()
	if in.Rollback != nil && in.Rollback.CompletedAt != nil {
		b.add(*in.Rollback.CompletedAt, api.ReleaseEventRolledBack, "Traffic returned to the previous release", "", nil, nil)
	}
	out.Phase, out.Summary = phase(in, out.Approval, watchUntil, watched)
	if b.eventRoutingHold != "" && d.TrafficPercent == 0 && d.Status == "live" &&
		out.Phase == api.ReleasePhaseReleased {
		out.Phase, out.Summary = api.ReleasePhaseHeld, "Last promotion held. "+b.eventRoutingHold
	}
	b.eventLossWatch(in.EventLossWatch)
	b.eventExecutionWatch(in.EventExecutionWatch)
	b.eventHandlerCheck(in.EventHandlerCheck)
	for _, incident := range in.EventRoutingIncidents {
		if !incident.OpenedAt.IsZero() {
			b.add(incident.OpenedAt, api.ReleaseEventRoutingDriftDetected, "Production event routing changed. "+incident.Reason, "Gregale", nil, nil)
			b.events[len(b.events)-1].RoutingIncidentID = incident.ID
		}
		if incident.ResolvedAt != nil {
			b.add(*incident.ResolvedAt, api.ReleaseEventRoutingRestored, "Production event routing returned to the tested route", "Gregale", nil, nil)
			b.events[len(b.events)-1].RoutingIncidentID = incident.ID
		}
	}
	b.routingReceiptWatches(in.EventRoutingReceiptWatches)
	b.eventRecovery(in.EventRecovery)
	if kept := regressionKept(d); kept != nil {
		at, _ := time.Parse(time.RFC3339Nano, kept.DecidedAt)
		b.add(at, api.ReleaseEventWatchRegressed, regressionKeptText(kept), "", nil, kept)
	} else if watched && !in.Now.Before(watchUntil) && out.Phase != api.ReleasePhaseRolledBack && in.AutoRollbackReason == "" {
		b.add(watchUntil, api.ReleaseEventWatchPassed, watchPassedText(in, watchUntil), "", nil, nil)
	}
	if in.ReplacedBy != nil && !in.ReplacedBy.At.IsZero() {
		b.add(in.ReplacedBy.At, api.ReleaseEventSuperseded, "Replaced by "+revisionName(in.ReplacedBy.Revision, in.ReplacedBy.ID), "", nil, nil)
	}
	sort.SliceStable(b.events, func(i, j int) bool { return b.events[i].at.Before(b.events[j].at) })
	for _, e := range b.events {
		out.Events = append(out.Events, e.ReleaseTimelineEvent)
	}
	out.Gates = latestGates(b.events, d)
	return out
}

func (b *builder) routingReceiptWatches(watches []api.ReleaseEventRoutingReceiptWatch) {
	for _, watch := range watches {
		if watch.StartedAt.IsZero() {
			continue
		}
		receipt := watch.Receipt.EventSource + "/" + watch.Receipt.EventID
		b.add(watch.StartedAt, api.ReleaseEventRoutingReceiptWatchStarted, "Watching event receipt "+receipt, "Gregale", nil, nil)
		b.events[len(b.events)-1].RoutingIncidentID = watch.IncidentID
		if watch.FinishedAt != nil && !watch.FinishedAt.IsZero() {
			var summary string
			switch watch.Status {
			case api.ReleaseEventRoutingReceiptVerified:
				summary = "Verified original delivery for "
			case api.ReleaseEventRoutingReceiptEligible:
				summary = "Recovery became eligible for "
			case api.ReleaseEventRoutingReceiptExpired:
				summary = "Receipt aged out of retention for "
			default:
				summary = "Receipt became unavailable for "
			}
			b.add(*watch.FinishedAt, api.ReleaseEventRoutingReceiptWatchFinished, summary+receipt, "Gregale", nil, nil)
			b.events[len(b.events)-1].RoutingIncidentID = watch.IncidentID
		}
		b.events[len(b.events)-1].RoutingReceiptWatch = &watch
	}
}

func (b *builder) eventLossWatch(watch *api.ReleaseEventLossWatch) {
	if watch == nil {
		return
	}
	if watch.AlertedAt != nil {
		b.add(*watch.AlertedAt, api.ReleaseEventEventLossDetected, "Event loss after cutover exceeded the release budget", "Gregale", nil, nil)
	}
	b.eventWatchRollback(watch.Rollback, api.ReleaseEventLossRollbackTrigger, "event loss",
		api.ReleaseEventEventLossRollbackBlocked, api.ReleaseEventEventLossRollbackFailed)
}

func (b *builder) eventExecutionWatch(watch *api.ReleaseEventExecutionWatch) {
	if watch == nil {
		return
	}
	if watch.AlertedAt != nil {
		b.add(*watch.AlertedAt, api.ReleaseEventEventExecutionFailed, "Event handler failures after cutover exceeded the release budget", "Gregale", nil, nil)
	}
	b.eventWatchRollback(watch.Rollback, api.ReleaseEventExecutionRollbackTrigger, "terminal event handler failures",
		api.ReleaseEventEventExecutionRollbackBlocked, api.ReleaseEventEventExecutionRollbackFailed)
}

func (b *builder) eventWatchRollback(r *api.ReleaseEventLossRollback, trigger, reason, blockedKind, failedKind string) {
	if r == nil || (r.Trigger != "" && r.Trigger != trigger) {
		return
	}
	if r.RequestedAt != nil {
		b.add(*r.RequestedAt, api.ReleaseEventRollbackRequested, "Requested checked rollback for post-cutover "+reason, "Gregale", nil, nil)
	}
	if r.ResolvedAt == nil {
		return
	}
	switch r.Status {
	case api.ReleaseEventLossRollbackVerified:
		b.add(*r.ResolvedAt, api.ReleaseEventRolledBack, "Verified the predecessor was restored after post-cutover "+reason, "Gregale", nil, nil)
	case api.ReleaseEventLossRollbackBlocked:
		b.add(*r.ResolvedAt, blockedKind, "Rollback blocked for "+reason+" ("+r.Code+")", "Gregale", nil, nil)
	case api.ReleaseEventLossRollbackFailed:
		b.add(*r.ResolvedAt, failedKind, "Rollback failed for "+reason+" ("+r.Code+")", "Gregale", nil, nil)
	}
}

func (b *builder) eventHandlerCheck(check *api.ReleaseEventHandlerCheck) {
	if check == nil {
		return
	}
	if check.StartedAt != nil {
		b.add(*check.StartedAt, api.ReleaseEventHandlerCheckStarted, "Started isolated event handler check", "Gregale", nil, nil)
	}
	if check.FinishedAt != nil {
		text := "Event handler check " + strings.ReplaceAll(check.Status, "_", " ")
		if check.Code != "" {
			text += " (" + check.Code + ")"
		}
		b.add(*check.FinishedAt, api.ReleaseEventHandlerCheckFinished, text, "Gregale", nil, nil)
	}
}

func (b *builder) eventRecovery(status *api.ReleaseEventRecoveryStatus) {
	if status == nil {
		return
	}
	for _, job := range status.Jobs {
		approved := fmt.Sprintf("Approved event recovery backfill %s for %d receipts", job.JobID, job.SelectedCount)
		if job.RoutingIncidentID != "" {
			approved += " from routing incident " + job.RoutingIncidentID
		}
		b.add(job.CreatedAt, api.ReleaseEventEventRecoveryBackfillApproved, approved, "", nil, nil)
		if job.VerifiedAt != nil {
			b.add(*job.VerifiedAt, api.ReleaseEventEventRecoveryBackfillVerified,
				fmt.Sprintf("Verified handler success for all %d receipts in backfill %s", job.SelectedCount, job.JobID), "Gregale", nil, nil)
		}
	}
	for _, job := range status.ExecutionJobs {
		b.add(job.CreatedAt, api.ReleaseEventEventRecoveryExecutionApproved,
			fmt.Sprintf("Approved handler recovery %s for %d deliveries", job.ID, job.SelectedCount), "", nil, nil)
		finished := job.ExecutionFinishedAt
		if job.QueuedCount == 0 {
			finished = job.CompletedAt
		}
		if finished != nil && job.Execution != nil {
			b.add(*finished, api.ReleaseEventEventRecoveryExecutionFinished,
				fmt.Sprintf("Handler recovery %s finished with %d succeeded, %d skipped, %d cancelled and %d other outcomes",
					job.ID, job.Execution.Succeeded, job.SkippedCount, job.CancelledCount, job.QueuedCount-job.Execution.Succeeded), "Gregale", nil, nil)
		}
	}
}

func (b *builder) canaryCache(cache *api.CanaryCachePreparation) {
	if cache == nil {
		return
	}
	b.add(cache.RequestedAt, api.ReleaseEventNote, "Requested cache preparation for the final canary step", "Gregale", nil, nil)
	if cache.HeldAt != nil {
		b.add(*cache.HeldAt, api.ReleaseEventNote, "Held the canary for cache preparation", "Gregale", nil, nil)
	}
	if cache.RecoveryAt != nil {
		summary := "Requested a retry of cache preparation"
		if cache.RecoveryAction == api.CanaryCacheRecoveryRefresh {
			summary = "Selected regular cache refresh for this release"
		}
		b.add(*cache.RecoveryAt, api.ReleaseEventNote, summary, cache.RecoveryActor, nil, nil)
	}
	if cache.ReadyAt != nil {
		b.add(*cache.ReadyAt, api.ReleaseEventNote, "Prepared cache ready on serving gateways", "Gregale", nil, nil)
	}
	if cache.CutoverAt != nil {
		summary := "Published prepared cache with the move to 100% traffic"
		if cache.State == "regular_refresh" {
			summary = "Moved to 100% traffic with regular cache refresh"
		}
		b.add(*cache.CutoverAt, api.ReleaseEventNote, summary, "Gregale", nil, nil)
	}
}

// watchEnd is when the post-release watch stops judging the release: at the
// end of its window, or when a newer release replaced it before then, since
// the watch judges only the newest release to have served (ADR-1445
// amendment 5).
func watchEnd(in Inputs) (time.Time, bool) {
	d := in.Deployment
	if !in.Watched || d.RolloutCompletedAt == nil || in.WatchWindow <= 0 || in.Stable == nil {
		return time.Time{}, false
	}
	end := d.RolloutCompletedAt.UTC().Add(in.WatchWindow)
	if replacedDuringWatch(in, end) {
		end = in.ReplacedBy.At.UTC()
	}
	return end, true
}

func replacedDuringWatch(in Inputs, end time.Time) bool {
	return in.ReplacedBy != nil && !in.ReplacedBy.At.IsZero() && in.ReplacedBy.At.Before(end)
}

// watchPassedText says how long the watch judged the release without finding
// a regression; a release replaced early was not judged for the whole window.
func watchPassedText(in Inputs, watchUntil time.Time) string {
	full := in.Deployment.RolloutCompletedAt.UTC().Add(in.WatchWindow)
	if !replacedDuringWatch(in, full) {
		return fmt.Sprintf("Post-release watch passed: no regression in %s", minutes(in.WatchWindow))
	}
	judged := watchUntil.Sub(in.Deployment.RolloutCompletedAt.UTC())
	return fmt.Sprintf("Post-release watch ended when %s replaced it: no regression in %s",
		revisionName(in.ReplacedBy.Revision, in.ReplacedBy.ID), minutes(judged))
}

// phase is the first matching phase of ADR-20261022120744's table.
func phase(in Inputs, approval *api.ReleaseApprovalStatus, watchUntil time.Time, watched bool) (string, string) {
	d := in.Deployment
	switch d.Status {
	case "pending", "building", "imaging", "snapshotting":
		return api.ReleasePhaseBuilding, "Building"
	case "failed":
		// An image means the build finished: snapshot prime, scan or
		// readiness failed after it. "Build failed:
		// stage_snapshot_prepare_timeout" sent customers to their build
		// (prod hunt r60).
		if d.ImageDigest != "" && d.ErrorCode != "" {
			return api.ReleasePhaseFailed, "Failed before release: " + d.ErrorCode
		}
		if d.ErrorCode != "" {
			return api.ReleasePhaseFailed, "Build failed: " + d.ErrorCode
		}
		return api.ReleasePhaseFailed, "Build failed"
	case "cancelled":
		return api.ReleasePhaseCancelled, "Cancelled before release"
	}
	if watch := in.EventExecutionWatch; watch != nil && watch.Rollback != nil &&
		watch.Rollback.Status == api.ReleaseEventLossRollbackVerified && watch.Rollback.Trigger != api.ReleaseEventLossRollbackTrigger {
		return api.ReleasePhaseRolledBack, "Predecessor restored after post-cutover terminal event handler failures"
	}
	if watch := in.EventLossWatch; watch != nil && watch.Rollback != nil && watch.Rollback.Status == api.ReleaseEventLossRollbackVerified {
		return api.ReleasePhaseRolledBack, "Predecessor restored after post-cutover event loss"
	}
	// A regression kept serving, including after an automatic rollback that
	// failed, is not a rollback (ADR-1445 amendment 4).
	if kept := regressionKept(d); kept != nil {
		return api.ReleasePhaseReleased, "Released, but " + regressionKeptText(kept)
	}
	if d.RolloutAbortedAt != nil || d.RolloutState == "aborted" {
		return api.ReleasePhaseRolledBack, "Rolled back: " + rolledBackWhy(in)
	}
	if in.Rollback != nil {
		switch in.Rollback.Status {
		case "complete":
			if in.Rollback.CompletedAt != nil && (d.Status != "live" || d.TrafficPercent == 0) {
				if in.AutoRollbackReason != "" {
					return api.ReleasePhaseRolledBack, "Rolled back: " + rolledBackWhy(in)
				}
				return api.ReleasePhaseRolledBack, "Rolled back to the previous release"
			}
		case "preparing":
			if d.Status == "live" {
				return api.ReleasePhaseReleased, "Rollback is preparing. This release is still live."
			}
		case "failed":
			if d.Status == "live" {
				return api.ReleasePhaseReleased, "Rollback failed. This release is still live."
			}
		}
	}
	if s := d.ScheduledRelease; s != nil && s.State == api.ScheduledReleaseStatePending {
		return api.ReleasePhaseScheduled, "Scheduled for " + humanTime(s.ReleaseAt)
	}
	if approval != nil && approval.State == api.ReleaseApprovalStateWaiting {
		return api.ReleasePhaseAwaitingApproval, fmt.Sprintf("Waiting for %s", plural(approval.Remaining(), "more approval"))
	}
	if d.Status == "superseded" {
		if in.ReplacedBy != nil {
			return api.ReleasePhaseSuperseded, "Replaced by " + revisionName(in.ReplacedBy.Revision, in.ReplacedBy.ID)
		}
		return api.ReleasePhaseSuperseded, "Replaced by a newer release"
	}
	if check := in.EventHandlerCheck; check != nil && d.Status == "live" && d.TrafficPercent == 0 && check.Status != "passed" {
		return api.ReleasePhaseHeld, "Waiting for the event handler check to pass"
	}
	if inFlight(d) {
		where := fmt.Sprintf("step %s, %d%% of traffic", api.CanaryStepOf(d.CanaryStep, d.CanaryTotalSteps), d.TrafficPercent)
		if d.RolloutHold != nil {
			return api.ReleasePhaseHeld, fmt.Sprintf("Held at %s: %s", where, decisionText(d.RolloutHold))
		}
		return api.ReleasePhaseRollingOut, "Rolling out: " + where
	}
	if watched && in.Now.Before(watchUntil) {
		return api.ReleasePhaseWatching, "Released; watched until " + watchUntil.Format("15:04 UTC")
	}
	if d.TrafficPercent >= 100 {
		return api.ReleasePhaseReleased, "Released to 100% of traffic"
	}
	return api.ReleasePhaseReleased, fmt.Sprintf("Serving %d%% of traffic", d.TrafficPercent)
}

func inFlight(d api.DeploymentResponse) bool {
	state := strings.TrimSpace(d.RolloutState)
	return d.Status == "live" && d.CanaryTotalSteps > 0 && (state == "" || state == "pending" || state == "rolling_out")
}

// regressionKept is the post-release watch's decision when it found a
// regression but did not roll the release back (ADR-1448).
func regressionKept(d api.DeploymentResponse) *api.RolloutDecision {
	if dec := d.RolloutDecision; dec != nil && dec.RollbackSkipped != "" && d.Status == "live" {
		return dec
	}
	return nil
}

func regressionKeptText(dec *api.RolloutDecision) string {
	switch dec.RollbackSkipped {
	case api.RollbackSkippedFailed:
		return "a regression was found after the rollout (" + decisionText(dec) +
			") and Gregale's automatic rollback did not restore the previous release, so this release still serves"
	case api.CodeRollbackCrossesRelease:
		return "a regression was found after the rollout (" + decisionText(dec) +
			") and Gregale did not roll back: rolling back would cross a release command, so a person decides"
	}
	return "a regression was found after the rollout (" + decisionText(dec) + ") and Gregale did not roll back: Gregale could not roll it back"
}

// rolledBackWhy prefers the abort decision's summary, then the recorded
// reason.
func rolledBackWhy(in Inputs) string {
	d := in.Deployment
	if dec := d.RolloutDecision; dec != nil && dec.Kind == api.RolloutDecisionAbort {
		return decisionText(dec)
	}
	for _, reason := range []string{d.RolloutAbortedReason, in.AutoRollbackReason} {
		if strings.TrimSpace(reason) != "" {
			return reason
		}
	}
	return "the rollout was aborted"
}

// latestGates are the results of the newest decision that judged gates.
func latestGates(events []event, d api.DeploymentResponse) []api.ReleaseGateResult {
	var newest *api.RolloutDecision
	consider := func(dec *api.RolloutDecision) {
		if dec == nil || len(dec.Gates) == 0 {
			return
		}
		if newest == nil || decidedAt(dec).After(decidedAt(newest)) {
			newest = dec
		}
	}
	for _, e := range events {
		consider(e.Decision)
	}
	consider(d.RolloutDecision)
	consider(d.RolloutHold)
	if newest == nil {
		return nil
	}
	return newest.Gates
}

func decidedAt(d *api.RolloutDecision) time.Time {
	at, _ := time.Parse(time.RFC3339Nano, d.DecidedAt)
	return at
}

// decisionText is a decision's summary, or its rule when it has none.
func decisionText(d *api.RolloutDecision) string {
	if s := strings.TrimSpace(d.Summary); s != "" {
		return s
	}
	return strings.ReplaceAll(d.Rule, "_", " ")
}

func revisionName(revision int, id string) string {
	if revision > 0 {
		return fmt.Sprintf("v%d", revision)
	}
	return id
}

func humanTime(rfc3339 string) string {
	at, err := time.Parse(time.RFC3339, rfc3339)
	if err != nil {
		return rfc3339
	}
	return at.UTC().Format("2006-01-02 15:04 UTC")
}

func minutes(d time.Duration) string {
	return plural(int(d/time.Minute), "minute")
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
