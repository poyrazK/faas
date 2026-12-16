// Package runtimeissues opens Gregale Issues from an app's runtime failures
// (ADR-20261215205834): OOM kills, failed boots, liveness failures and
// restart-loop parks, which schedd already records in the events table. apid
// is the only writer to Issues tables, so the projector runs in apid and
// tails those rows the way the log-ledger projector tails audit rows
// (ADR-20261018083536).
package runtimeissues

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// NodeWindow is how far either side of a failed boot or liveness
	// failure the node must have completed another deployment's boot for
	// the failure to count as the app's own (the ADR-605 amendment 2 rule).
	NodeWindow = 10 * time.Minute
	// RestartLoopWindow is the liveness window that parks a deployment
	// after three restarts (pkg/sched/liveness_window.go), plus a margin for
	// the park's own write.
	RestartLoopWindow = 300*time.Second + 30*time.Second
	// restartLoopFailuresMax bounds the liveness failures read for one park.
	restartLoopFailuresMax = 20
)

// Event kinds the projector reads (mirrors of pkg/events values).
const (
	kindOOM         = "instances.workload_oom_failed"
	kindBootFailed  = "wake.boot_failed"
	kindLiveness    = "instances.liveness_failed"
	kindRestartLoop = "instances.parked_liveness_exhausted"
	// livenessConnErr is a wire or syscall error on the platform's own probe
	// path, never the app's failure.
	livenessConnErr = "liveness_conn_err"
)

// Store is the state the projector needs.
type Store interface {
	state.RuntimeFailureEventReader
	state.AppOwnerReader
	RecordIssue(ctx context.Context, params state.RecordIssueParams) (api.IssueEventResponse, error)
	AppByID(ctx context.Context, id string) (state.App, error)
}

// Gate decides whether runtime failures open issues for the app's owner: the
// issues capabilities and the issue_runtime_failures platform flag.
type Gate func(acct state.Account, app state.App) bool

// Outcomes of one failure event, the metric's outcome label.
const (
	OutcomeRecorded    = "recorded"
	OutcomeDuplicate   = "duplicate"
	OutcomePlatform    = "platform"
	OutcomeNotReleased = "not_released"
	OutcomeNotEntitled = "not_entitled"
	OutcomeGone        = "gone"
	OutcomeRefused     = "refused"
	OutcomeFailed      = "failed"
)

// Projector turns runtime failure events into Issues occurrences. Each
// occurrence's event_id derives from the events row id, so several apid
// replicas, a restart's look-back or a retried tick never duplicate one.
type Projector struct {
	// Released is the flag's kill switch. While it reports false a tick
	// advances the cursor without reading, so turning the flag on never
	// replays a backlog. Nil means released.
	Released func() bool

	store    Store
	gate     Gate
	now      func() time.Time
	log      *slog.Logger
	outcomes *prometheus.CounterVec

	at time.Time
	id int64
}

// NewProjector starts the cursor LogProjectionStartupLookback back. reg may
// be nil in tests.
func NewProjector(store Store, gate Gate, now func() time.Time, reg prometheus.Registerer, log *slog.Logger) *Projector {
	if log == nil {
		log = slog.Default()
	}
	p := &Projector{
		store: store, gate: gate, now: now, log: log, at: now().Add(-api.LogProjectionStartupLookback),
		outcomes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "apid_issue_runtime_failures_total",
			Help: "Runtime failure events read for Gregale Issues, by failure kind and outcome (ADR-20261215205834).",
		}, []string{"kind", "outcome"}),
	}
	if reg != nil {
		reg.MustRegister(p.outcomes)
	}
	return p
}

// Run ticks until ctx ends. A failed tick logs and keeps its cursor, so the
// next tick retries the same rows.
func (p *Projector) Run(ctx context.Context) {
	ticker := time.NewTicker(api.LogProjectionInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := p.Tick(ctx); err != nil && ctx.Err() == nil {
				p.log.Warn("runtime issue projection tick failed", "err", err)
			}
		}
	}
}

// Tick reads failures committed before now minus the commit lag, up to
// LogProjectionTickRowsMax rows.
func (p *Projector) Tick(ctx context.Context) error {
	until := p.now().Add(-api.LogProjectionCommitLag)
	if p.Released != nil && !p.Released() {
		if until.After(p.at) {
			p.at, p.id = until, 0
		}
		return nil
	}
	for read := 0; read < api.LogProjectionTickRowsMax; {
		rows, err := p.store.ListRuntimeFailureEventsAfter(ctx, p.at, p.id, until, api.LogProjectionTickRowsMax-read)
		if err != nil {
			return fmt.Errorf("runtime issues: read events: %w", err)
		}
		for _, row := range rows {
			outcome, err := p.project(ctx, row)
			if err != nil {
				p.outcomes.WithLabelValues(kindLabel(row.Kind), OutcomeFailed).Inc()
				return fmt.Errorf("runtime issues: event %d: %w", row.ID, err)
			}
			p.outcomes.WithLabelValues(kindLabel(row.Kind), outcome).Inc()
			p.at, p.id = row.At, row.ID
		}
		if read += len(rows); len(rows) == 0 {
			return nil
		}
	}
	return nil
}

type failureData struct {
	InstanceID   string `json:"instance_id"`
	AppID        string `json:"app_id"`
	DeploymentID string `json:"deployment_id"`
	NodeID       string `json:"node_id"`
	Reason       string `json:"reason"`
	PeakMB       int64  `json:"peak_mb"`
	PlanMB       int64  `json:"plan_mb"`
}

// project decides one failure. A returned error is transient and retried; a
// failure that can never open an issue returns its outcome.
func (p *Projector) project(ctx context.Context, row state.Event) (string, error) {
	var data failureData
	if err := json.Unmarshal(row.Data, &data); err != nil || data.AppID == "" || data.DeploymentID == "" {
		return OutcomeGone, nil //nolint:nilerr // a malformed row can never open an issue; its outcome is the result
	}
	app, err := p.store.AppByID(ctx, data.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return OutcomeGone, nil
	}
	if err != nil {
		return "", fmt.Errorf("read app: %w", err)
	}
	acct, err := state.AppResourceAccount(ctx, p.store, app)
	if errors.Is(err, state.ErrNotFound) {
		return OutcomeGone, nil
	}
	if err != nil {
		return "", fmt.Errorf("read owner: %w", err)
	}
	lim := acct.Plan.IssueLimits()
	if !lim.Enabled || !acct.Active() {
		return OutcomeNotEntitled, nil
	}
	if p.gate == nil || !p.gate(acct, app) {
		return OutcomeNotReleased, nil
	}
	own, err := p.appsOwn(ctx, row, data)
	if err != nil {
		return "", err
	}
	if !own {
		return OutcomePlatform, nil
	}
	return p.record(ctx, app, row, data, lim)
}

// appsOwn applies the node rule (ADR-20261215205834 decision 2).
func (p *Projector) appsOwn(ctx context.Context, row state.Event, data failureData) (bool, error) {
	switch row.Kind {
	case kindOOM:
		return true, nil
	case kindBootFailed:
		return p.nodeServedOther(ctx, data.NodeID, "", data.DeploymentID, row.At)
	case kindLiveness:
		if data.Reason == livenessConnErr {
			return false, nil
		}
		return p.nodeServedOther(ctx, "", data.InstanceID, data.DeploymentID, row.At)
	case kindRestartLoop:
		failures, err := p.store.ListDeploymentLivenessFailures(ctx, data.DeploymentID, row.At.Add(-RestartLoopWindow), row.At, restartLoopFailuresMax)
		if err != nil {
			return false, fmt.Errorf("read restart-loop failures: %w", err)
		}
		for _, f := range failures {
			var fd failureData
			if json.Unmarshal(f.Data, &fd) != nil || fd.Reason == livenessConnErr {
				continue
			}
			own, err := p.nodeServedOther(ctx, "", fd.InstanceID, data.DeploymentID, f.At)
			if err != nil || own {
				return own, err
			}
		}
		return false, nil
	}
	return false, nil
}

func (p *Projector) nodeServedOther(ctx context.Context, nodeID, instanceID, deploymentID string, at time.Time) (bool, error) {
	if nodeID == "" && instanceID == "" {
		return false, nil
	}
	served, err := p.store.RuntimeFailureNodeServedOtherDeployment(ctx, nodeID, instanceID, deploymentID, at.Add(-NodeWindow), at.Add(NodeWindow))
	if err != nil {
		return false, fmt.Errorf("read node evidence: %w", err)
	}
	return served, nil
}

func (p *Projector) record(ctx context.Context, app state.App, row state.Event, data failureData, lim api.IssueLimits) (string, error) {
	event := Occurrence(row, data.InstanceID, data.Reason, data.PeakMB, data.PlanMB)
	now := p.now().UTC()
	normalized, fp, title, err := issues.Normalize(event, now, lim)
	if err != nil {
		// Older than the plan's retention after a long outage, or otherwise
		// unacceptable: it can never be recorded.
		return OutcomeRefused, nil //nolint:nilerr // refused is the outcome, not a retryable error
	}
	out, err := p.store.RecordIssue(ctx, state.RecordIssueParams{
		Credential: state.IssueCredential{AccountID: app.AccountID, AppID: app.ID, DeploymentID: data.DeploymentID, Environment: "application"},
		Event:      normalized, Fingerprint: fp, Title: title, PayloadHash: issues.PayloadDigest(event),
		GroupingVersion: issues.GroupingVersionFor(normalized), Limits: lim, Now: now, EnforceResourcePolicy: true,
	})
	if err == nil {
		// A retried tick reads a duplicate whose evidence may not be queued
		// yet; queueing is idempotent.
		if err := p.queueEvidence(ctx, app, row, data, event.EventID); err != nil {
			return "", err
		}
	}
	switch {
	case err == nil && out.Duplicate:
		return OutcomeDuplicate, nil
	case err == nil:
		return OutcomeRecorded, nil
	case errors.Is(err, state.ErrIssueQuota), errors.Is(err, state.ErrIssueRateLimited), errors.Is(err, state.ErrIssuePolicyChanged),
		errors.Is(err, state.ErrIssueEventConflict), errors.Is(err, state.ErrInvalidArgument):
		// The ingest cap and the plan's caps bound a crash loop; a refused
		// occurrence is counted, not retried.
		return OutcomeRefused, nil
	case errors.Is(err, state.ErrNotFound):
		return OutcomeGone, nil
	}
	return "", fmt.Errorf("record issue: %w", err)
}

// queueEvidence waits for the instance's archived log lines (slice 2). A
// restart-loop park names no instance, and a store without Issues evidence
// records occurrences without lines.
func (p *Projector) queueEvidence(ctx context.Context, app state.App, row state.Event, data failureData, eventID string) error {
	evidence, ok := p.store.(state.IssueRuntimeLogEvidenceStore)
	if !ok || row.Kind == kindRestartLoop {
		return nil
	}
	if _, err := uuid.Parse(data.InstanceID); err != nil {
		return nil //nolint:nilerr // no instance means no archive to read; the occurrence stays without lines
	}
	key := state.IssueRuntimeLogEvidenceKey{AppID: app.ID, DeploymentID: data.DeploymentID, EventID: eventID}
	if _, err := evidence.EnqueueIssueRuntimeLogEvidence(ctx, key, app.AccountID, data.InstanceID, row.At, row.At.Add(api.IssueRuntimeLogFirstAttempt)); err != nil {
		return fmt.Errorf("queue log evidence: %w", err)
	}
	return nil
}

// Occurrence maps a runtime failure event to its Issues occurrence. The
// event_id derives from the events row, so a retry is the same occurrence.
func Occurrence(row state.Event, instanceID, reason string, peakMB, planMB int64) api.IssueEvent {
	event := api.IssueEvent{
		EventID:    uuid.NewSHA1(uuid.NameSpaceOID, fmt.Appendf(nil, "runtime:%d", row.ID)).String(),
		OccurredAt: row.At.UTC(), ExceptionType: ExceptionType(row.Kind),
		SourceKind: "runtime", GroupingStrategy: issues.RuntimeStrategy,
	}
	if row.Kind == kindOOM && peakMB > 0 && planMB > 0 {
		event.Message = fmt.Sprintf("the app used %d MB of its %d MB plan", peakMB, planMB)
	}
	if row.Kind == kindLiveness || row.Kind == kindRestartLoop {
		event.ErrorCode = reason
	}
	if instanceID != "" {
		event.Tags = map[string]string{"instance_id": instanceID}
	}
	return event
}

// ExceptionType names the issue kind of a runtime failure event kind.
func ExceptionType(kind string) string {
	switch kind {
	case kindOOM:
		return issues.RuntimeOutOfMemory
	case kindBootFailed:
		return issues.RuntimeBootFailed
	case kindLiveness:
		return issues.RuntimeLivenessFailed
	case kindRestartLoop:
		return issues.RuntimeRestartLoop
	}
	return ""
}

func kindLabel(kind string) string {
	if t := ExceptionType(kind); t != "" {
		return t
	}
	return "unknown"
}
