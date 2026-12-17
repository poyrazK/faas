package databaseswitch

import (
	"context"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type HealthResult int

const (
	HealthUnavailable HealthResult = iota
	HealthPassed
	HealthSkipped
	HealthSuperseded
	HealthWrongRevision
	HealthHTTPError
	HealthDatabaseChanged
)

type HealthReport struct {
	Result HealthResult
	Probes []api.DatabaseSwitchProbe
}

func startVerification(sw *state.DatabaseSwitch) {
	if sw.Verification == nil {
		sw.Verification = &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy()}
	}
	sw.Verification.Current = &api.DatabaseSwitchVerificationRun{ID: sw.ID, Status: "checking", StartedAt: sw.PhaseStartedAt}
}

const databaseSwitchCheckLease = 3 * api.DatabaseSwitchCheckInterval

// Renew only while a probe round is active so another worker can promptly
// recover an abandoned lease without shortening a multi-path probe.
func (w *Worker) checkHealthWithLease(ctx context.Context, sw state.DatabaseSwitch) (state.DatabaseSwitch, time.Time) {
	ctx, stop := context.WithTimeout(ctx, api.RollbackProbeRoundTimeout(api.ReleaseProbePathsMax)+api.DatabaseSwitchCheckInterval)
	defer stop()
	lease := make(chan time.Time, 1)
	go func() {
		until := *sw.LeaseUntil
		defer func() { lease <- until }()
		ticker := time.NewTicker(api.DatabaseSwitchCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			now := w.now()
			renewCtx, cancel := context.WithTimeout(ctx, until.Sub(now))
			next := now.Add(databaseSwitchCheckLease)
			err := w.Store.RenewDatabaseSwitchCheckLease(renewCtx, sw.ID, sw.LeaseToken, now, next)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					w.log().Warn("database switch: renew verification lease", "switch", sw.ID, "err", err)
					w.report(false, now)
					until = time.Time{}
					stop()
				}
				return
			}
			until = next
		}
	}()
	next := w.checkHealth(ctx, sw)
	stop()
	return next, <-lease
}

func (w *Worker) checkHealth(ctx context.Context, sw state.DatabaseSwitch) state.DatabaseSwitch {
	if sw.Verification == nil || sw.Verification.Current == nil {
		// Preserve the original start time when resuming an older worker's check.
		startVerification(&sw)
	}
	run, policy := sw.Verification.Current, sw.Verification.Policy
	deadline := run.StartedAt.Add(time.Duration(policy.TimeoutSeconds) * time.Second)
	remaining := deadline.Sub(w.now())
	if remaining <= 0 {
		return w.healthFailure(sw, run.Code)
	}
	probeCtx, cancel := context.WithTimeout(ctx, min(remaining, api.RollbackProbeRoundTimeout(api.ReleaseProbePathsMax)))
	defer cancel()
	var report HealthReport
	if w.CheckHealth != nil {
		report = w.CheckHealth(probeCtx, sw)
	}
	now := w.now()
	if !now.Before(deadline) {
		// An interrupted final attempt must leave the last completed
		// observation authoritative, just as when a worker arrives late.
		return w.healthFailure(sw, run.Code)
	}
	if probeCtx.Err() != nil {
		report = HealthReport{Result: HealthUnavailable}
	}
	status, code := advanceHealthRound(run, policy, report, now, !sw.RecheckingHealth())
	switch status {
	case "passed", "skipped":
		return w.finishVerification(sw, status, "", "")
	case "failed":
		return w.healthFailure(sw, code)
	}
	if !sw.RecheckingHealth() {
		sw.AttemptCount++
		sw.LastErrorCode = run.Code
	}
	sw.RetryAt = now.Add(api.DatabaseSwitchCheckInterval)
	if sw.RetryAt.After(deadline) {
		sw.RetryAt = deadline
	}
	return sw
}

func (w *Worker) finishVerification(sw state.DatabaseSwitch, status, code, detail string) state.DatabaseSwitch {
	manual := sw.RecheckingHealth()
	now := w.now()
	run := sw.Verification.Current
	run.Status, run.Code, run.FinishedAt = status, code, &now
	if manual {
		// The original binding outcome, including its failure and timestamps, is immutable.
		return sw
	}
	sw.HealthStatus, sw.LastErrorCode = status, ""
	sw.FailureCode, sw.FailureDetail = code, detail
	return w.finish(sw, state.DatabaseSwitchCompleted)
}

// A serving failure never enters abort or deletes a database.
func (w *Worker) healthFailure(sw state.DatabaseSwitch, code string) state.DatabaseSwitch {
	var detail string
	switch code {
	case "health_release_changed":
		detail = "The rollback target stopped receiving all production traffic during verification."
	case "health_database_changed":
		detail = "The app's migration binding changed after activation."
	case "health_unsupported":
		detail = "The restored application no longer supports public HTTP checks."
	case "health_wrong_revision":
		detail = "The gateway reported a different revision during health verification."
	case "health_http_error":
		detail = "The restored revision did not return 2xx on every health path."
	case "":
		code, detail = "health_unstable", "The restored revision did not sustain enough successful checks before the deadline."
		if sw.Verification.Current.Rounds == 0 {
			code, detail = "health_timeout", "The verification window expired before a check could finish."
		}
	default:
		code, detail = "health_timeout", "The gateway could not confirm the restored revision's health before the deadline."
	}
	return w.finishVerification(sw, "failed", code, detail+" The database switch committed. Inspect traffic and both databases before taking action.")
}

// Both rollback paths require consecutive, stable rounds against the same
// routes. A code rollback explicitly requesting verification cannot skip.
func advanceHealthRound(run *api.DatabaseSwitchVerificationRun, policy api.DatabaseSwitchHealthPolicy, report HealthReport, now time.Time, allowSkip bool) (string, string) {
	deadline := run.StartedAt.Add(time.Duration(policy.TimeoutSeconds) * time.Second)
	if !now.Before(deadline) {
		report.Result = HealthUnavailable
	}
	run.Rounds++
	// A different set of readiness paths must establish its own streak.
	if !slices.EqualFunc(run.Probes, report.Probes, func(a, b api.DatabaseSwitchProbe) bool { return a.Path == b.Path }) {
		run.Successes, run.StableSince = 0, nil
	}
	run.Probes = report.Probes
	for _, p := range run.Probes {
		if p.Status != api.PromotionServingVerified {
			run.LastFailure = &p
			break
		}
	}
	switch report.Result {
	case HealthPassed:
		if run.StableSince == nil {
			run.StableSince = &now
		}
		run.Successes++
		run.Code = ""
		if run.Successes >= policy.ConsecutiveSuccesses && now.Sub(*run.StableSince) >= time.Duration(policy.StabilizeSeconds)*time.Second {
			return "passed", ""
		}
	case HealthSkipped:
		if allowSkip && run.Rounds == 1 {
			return "skipped", ""
		}
		return "failed", "health_unsupported"
	case HealthSuperseded:
		return "failed", "health_release_changed"
	case HealthDatabaseChanged:
		return "failed", "health_database_changed"
	case HealthWrongRevision:
		run.Code = "health_wrong_revision"
	case HealthHTTPError:
		run.Code = "health_http_error"
	default:
		run.Code = "health_unavailable"
	}
	if run.Code != "" {
		run.Successes, run.StableSince = 0, nil
	}
	if !now.Before(deadline) {
		return "failed", run.Code
	}

	return "checking", run.Code
}

// AdvanceRollbackHealth evaluates a leased production observation using the same
// deadline as the probe. At expiry the last completed round remains authoritative.
func AdvanceRollbackHealth(run api.DatabaseSwitchVerificationRun, policy api.DatabaseSwitchHealthPolicy, report HealthReport, now, deadline time.Time) api.DatabaseSwitchVerificationRun {
	if !now.Before(deadline) {
		run.Status = "failed"
	} else {
		run.Status, run.Code = advanceHealthRound(&run, policy, report, now, false)
	}
	if run.Status == "failed" {
		switch run.Code {
		case "":
			run.Code = "health_unstable"
		case "health_unavailable":
			run.Code = "health_timeout"
		}
		if run.Rounds == 0 {
			run.Code = "health_timeout"
		}
	}
	if run.Status != "checking" {
		run.FinishedAt = &now
	}
	return run
}
