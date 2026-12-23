package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

var ErrSandboxPipelineBudget = errors.New("sandbox pipeline budget exceeded")

type SandboxPipelineReport struct {
	AppID                                  string
	GateResult                             *api.SandboxPipelineGateResult
	CapacityWait                           *api.SandboxPipelineCapacityWait
	SupersededBy                           string
	DebounceUntil                          *time.Time
	Retries                                []SandboxPipelineRetryRecord
	RunID, WorkflowName, Status, Signature string
	Estimate                               api.SandboxPipelineCheck
	Statuses                               map[string]string
	Attempts                               []SandboxPipelineAttempt
	Receipts                               []SandboxPipelineStageReceipt
}

type SandboxPipelineRetryRecord struct {
	api.SandboxPipelineRetry
	Name  string                      `json:"name"`
	Usage *SandboxPipelineMeasurement `json:"usage,omitempty"`
}

type SandboxPipelineStageReceipt struct {
	api.SandboxPipelineReceipt
	Name      string `json:"name"`
	Delivered bool   `json:"delivered"`
}

type SandboxPipelineAttempt struct {
	Name  string                      `json:"name"`
	JobID string                      `json:"job_id"`
	Usage *SandboxPipelineMeasurement `json:"usage"`
}

// Persist just the counters necessary for accounting and recommendations.
// No outputs, commands, cache keys or snapshot contents are retained.
type SandboxPipelineMeasurement struct {
	api.SandboxPipelineUsage
	PeakMB     *int64 `json:"peak_mb,omitempty"`
	Docker     bool   `json:"docker,omitempty"`
	MinTimeout int    `json:"min_timeout,omitempty"`
}

func (s *Store) SandboxPipelineReports(ctx context.Context, account, run string) ([]SandboxPipelineReport, error) {
	return s.pipelineReports(ctx, s.pool, account, run, "", api.SandboxJobHistoryWindow)
}

// Read both runs in the same snapshot. An empty baseline selects the latest
// success completed before this run was planned. No prior success is a
// normal first run, so callers can distinguish it from an unknown target.
func (s *Store) SandboxPipelineComparisonReports(ctx context.Context, account, run, baseline string) ([]SandboxPipelineReport, error) {
	if !isUUID(run) || (baseline != "" && (!isUUID(baseline) || baseline == run)) {
		return nil, ErrNotFound
	}
	reports, err := s.pipelineReports(ctx, s.pool, account, run, baseline, 1)
	if err != nil {
		return nil, err
	}
	if baseline != "" && (len(reports) != 2 || reports[1].RunID != baseline) {
		return nil, ErrNotFound
	}
	return reports, nil
}

func (s *Store) pipelineReports(ctx context.Context, db sqlc.DBTX, account, run, baseline string, history int32) ([]SandboxPipelineReport, error) {
	rows, err := s.q.SandboxPipelineReports(ctx, db, sqlc.SandboxPipelineReportsParams{AccountID: account, RunID: run, BaselineID: baseline, HistoryLimit: history})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 || rows[0].RunID != run {
		return nil, ErrNotFound
	}
	reports := make([]SandboxPipelineReport, len(rows))
	for i, row := range rows {
		r := &reports[i]
		r.AppID, r.RunID, r.WorkflowName, r.Status, r.Signature = row.AppID, row.RunID, row.WorkflowName, row.Status, row.Signature
		if err := json.Unmarshal(row.Estimate, &r.Estimate); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(row.Statuses, &r.Statuses); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(row.Attempts, &r.Attempts); err != nil {
			return nil, err
		}
		r.SupersededBy = row.SupersededBy
		if err := json.Unmarshal(row.GateResult, &r.GateResult); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(row.CapacityWait, &r.CapacityWait); err != nil {
			return nil, err
		}
		if row.DebounceUntil.Valid {
			r.DebounceUntil = &row.DebounceUntil.Time
		}
		if err := json.Unmarshal(row.Retries, &r.Retries); err != nil {
			return nil, err
		}
		// Keep settled charges visible during backoff and after a new job
		// takes the slot. Joined consumers never own the producer's charge.
		var prior []SandboxPipelineAttempt
		for _, retry := range r.Retries {
			if retry.Usage != nil {
				prior = append(prior, SandboxPipelineAttempt{Name: retry.Name, JobID: retry.JobID, Usage: retry.Usage})
			}
		}
		r.Attempts = append(prior, r.Attempts...)
		if err := json.Unmarshal(row.Receipts, &r.Receipts); err != nil {
			return nil, err
		}
	}
	return reports, nil
}

func (s *Store) SettleSandboxPipelineAttempt(ctx context.Context, job SandboxJob) error {
	if job.Request.WorkflowStage == nil || !job.View().Done() {
		return ErrWorkflowStageInactive
	}
	measurement := measurePipelineJob(job)
	data, err := json.Marshal(measurement)
	if err != nil {
		return err
	}
	return s.q.SettleSandboxPipelineAttempt(ctx, s.pool, sqlc.SettleSandboxPipelineAttemptParams{
		Missing: measurement.MissingTimelines != 0, Compute: measurement.ComputeMBMillis,
		AccountID: job.AccountID, RunID: job.Request.WorkflowStage.RunID, JobID: job.ID, Usage: data,
	})
}

func measurePipelineJob(job SandboxJob) SandboxPipelineMeasurement {
	v := job.View()
	m := SandboxPipelineMeasurement{Docker: v.Docker, MinTimeout: api.SandboxJobRecommendationTimeoutFloorSec}
	m.Attempts = 1
	for _, step := range job.Request.Steps {
		m.MinTimeout = max(m.MinTimeout, step.TimeoutSeconds, step.RetryReserveSeconds+max(step.RetryMinRuntimeSeconds, 1))
	}
	for _, step := range v.Steps {
		m.Retries += max(0, step.Attempts-1)
	}
	for _, c := range v.Cache {
		switch c.Status {
		case api.SandboxJobCacheHit:
			m.Cache.Hits++
		case api.SandboxJobCacheMiss:
			m.Cache.Misses++
		case api.SandboxJobCacheUnavailable:
			m.Cache.Unavailable++
		}
	}
	if len(v.Artifacts) > 0 {
		for _, a := range v.Artifacts {
			m.ArtifactBytes += a.Archive.Bytes
		}
	} else if v.Archive != nil {
		m.ArtifactBytes = v.Archive.Bytes
	}
	if v.Usage != nil {
		m.ProvisioningMS = v.Usage.ProvisioningMS
		m.CommandMS = v.Usage.CommandMS
		m.ComputeMBMillis = int64(v.RAMMB) * m.CommandMS
		if u := v.Usage.Memory; u != nil && u.Final && u.Samples > 0 && u.Samples == u.ExpectedSamples {
			m.PeakMB = &u.PeakPrivateMB
		}
	}
	// A held job that never started is known to cost zero. If command
	// dispatch is recorded but the timeline is lost, retain the reservation.
	if job.Progress.TimeoutSeconds > 0 {
		m.MissingTimelines = 1
		for _, phase := range v.Timeline {
			if phase.Name == api.SandboxJobPhaseCommand && phase.FinishedAt != nil && !phase.FinishedAt.Before(phase.StartedAt) {
				m.MissingTimelines = 0
				break
			}
		}
	}
	return m
}

func (r *SandboxPipelineReport) stage(name string) *api.SandboxPipelineStage {
	for i := range r.Estimate.Stages {
		if r.Estimate.Stages[i].Name == name {
			return &r.Estimate.Stages[i]
		}
	}
	return nil
}

// Balance counts the full possible cost of in-flight work. Terminal
// receipts release unused command time. Worker overhead after guest timeout
// stays visible in usage but cannot consume the following stage's allocation.
func (r *SandboxPipelineReport) Balance() *api.SandboxPipelineBalance {
	b := r.Estimate.Budget
	if b == nil {
		return nil
	}
	compute, duration, artifacts := b.MaxComputeMBSeconds*1000, b.MaxDurationSeconds*1000, b.MaxArtifactMB<<20
	for _, a := range r.Attempts {
		stage := r.stage(a.Name)
		if stage == nil {
			compute, duration, artifacts = 0, 0, 0
			break
		}
		ms, bytes := int64(stage.TimeoutSeconds)*1000, stage.MaxArtifactBytes
		if a.Usage != nil {
			if a.Usage.MissingTimelines == 0 {
				ms = min(ms, a.Usage.CommandMS)
			}
			bytes = a.Usage.ArtifactBytes
		}
		compute = max(0, compute-int64(stage.RAMMB)*ms)
		duration = max(0, duration-ms)
		artifacts = max(0, artifacts-bytes)
	}
	var left api.SandboxPipelineBalance
	if b.MaxComputeMBSeconds > 0 {
		left.ComputeMBMillis = &compute
	}
	if b.MaxDurationSeconds > 0 {
		left.DurationMS = &duration
	}
	if b.MaxArtifactMB > 0 {
		left.ArtifactBytes = &artifacts
	}
	return &left
}

// Called under the existing account admission lock, after the idempotency
// lookup and before any queue replacement or session creation.
func (s *Store) checkPipelineReservation(ctx context.Context, tx pgx.Tx, account string, req *SandboxJobInput) (*SandboxPipelineReport, error) {
	link := req.WorkflowStage
	reports, err := s.pipelineReports(ctx, tx, account, link.RunID, "", 0)
	if err != nil {
		return nil, err
	}
	r := &reports[0]
	stage := r.stage(link.StepName)
	if stage == nil || stage.Decision.Skip || stage.RAMMB != req.AdmittedRAMMB || stage.TimeoutSeconds != req.TimeoutSeconds {
		return nil, ErrWorkflowStageInactive
	}
	for _, a := range r.Attempts {
		if a.Usage == nil {
			return nil, ErrWorkflowStageInactive
		}
	}
	req.reuseTTLSeconds = stage.ReuseTTLSeconds
	return r, r.checkAttemptBudget(stage, req)
}

func (r *SandboxPipelineReport) checkAttemptBudget(stage *api.SandboxPipelineStage, req *SandboxJobInput) error {
	left := r.Balance()
	if left == nil {
		return nil
	}
	ms := int64(stage.TimeoutSeconds) * 1000
	if b := r.Estimate.Budget; b.MaxRAMMB > 0 && stage.RAMMB > b.MaxRAMMB {
		return fmt.Errorf("%w: max_ram_mb", ErrSandboxPipelineBudget)
	}
	if left.ArtifactBytes != nil && stage.MaxArtifactBytes > 0 {
		if *left.ArtifactBytes <= 0 {
			return fmt.Errorf("%w: max_artifact_mb", ErrSandboxPipelineBudget)
		}
		req.PipelineArtifactBytes = min(stage.MaxArtifactBytes, *left.ArtifactBytes)
	}
	if left.DurationMS != nil && ms > *left.DurationMS {
		return fmt.Errorf("%w: max_duration_seconds", ErrSandboxPipelineBudget)
	}
	if left.ComputeMBMillis != nil && int64(stage.RAMMB)*ms > *left.ComputeMBMillis {
		return fmt.Errorf("%w: max_compute_mb_seconds", ErrSandboxPipelineBudget)
	}
	return nil
}
