package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
)

const postgresMigrationPRPollInterval = 5 * time.Second

var errPostgresMigrationPRMismatch = errors.New("the result does not match the requested pull request and commits")

type postgresMigrationPRStatusResult struct {
	api.PostgresMigrationPullRequest
	Readiness      *postgresrehearsal.PullRequestReadiness    `json:"readiness,omitempty"`
	FixSuggestions []postgresrehearsal.MigrationFixSuggestion `json:"fix_suggestions,omitempty"`
	Wait           *postgresMigrationPRWaitOutcome            `json:"wait,omitempty"`
}

type postgresMigrationPRWaitOutcome struct {
	Status string `json:"status"`
	Code   string `json:"code"`
}

func cmdPostgresMigrationPRStatus(app string, pr int64, baseSHA, headSHA string, requirePass, requireTraffic bool, writerMigration string, waitTimeout time.Duration) int {
	if !api.ValidAppSlug(app) || (baseSHA == "") != (headSHA == "") {
		return printErr("Invalid flags", errors.New("choose a valid app slug and supply both expected SHAs together"))
	}
	if requirePass && !postgresrehearsal.ValidExpectedPair(baseSHA, headSHA) {
		return printErr("Invalid flags", errors.New("required gates need both expected commits as full lowercase Git SHAs"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}

	ctx := context.Background()
	wait := waitTimeout > 0
	if wait {
		signalCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		defer stop()
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(signalCtx, waitTimeout)
		defer cancel()
	}
	read := func(ctx context.Context) (postgresMigrationPRStatusResult, error) {
		result, err := client.GetPostgresMigrationPullRequest(ctx, app, pr)
		if err != nil {
			return postgresMigrationPRStatusResult{}, err
		}
		if !result.Matches(app, pr, "", "") || !requirePass && !result.Matches(app, pr, baseSHA, headSHA) {
			return postgresMigrationPRStatusResult{}, errPostgresMigrationPRMismatch
		}
		out := postgresMigrationPRStatusResult{PostgresMigrationPullRequest: result}
		if requirePass {
			assessment := postgresrehearsal.AssessPullRequest(result, baseSHA, headSHA)
			if requireTraffic {
				assessment = assessment.RequireTrafficBudget()
			}
			if writerMigration != "" {
				assessment = assessment.RequireWriterCompatibility(writerMigration)
			}
			out.PostgresMigrationPullRequest = assessment.PostgresMigrationPullRequest
			out.Readiness = &assessment.Readiness
		}
		out.FixSuggestions = postgresrehearsal.MigrationFixSuggestions(result, baseSHA, headSHA)
		return out, nil
	}
	out, err := observePostgresMigrationPRStatus(ctx, read, wait)
	if err == nil {
		return renderPostgresMigrationPRStatus(out)
	}
	if wait && ctx.Err() != nil {
		return renderPostgresMigrationPRWaitStopped(out, app, pr, ctx.Err())
	}
	if errors.Is(err, errPostgresMigrationPRMismatch) {
		return printErr("Could not confirm rehearsal result", err)
	}
	return printErr("Could not read the pull request rehearsal", err)
}

// Only pending verdicts are polled. Retain the last complete observation if
// the caller's deadline or interrupt stops a later request mid-flight.
func observePostgresMigrationPRStatus(ctx context.Context, read func(context.Context) (postgresMigrationPRStatusResult, error), wait bool) (postgresMigrationPRStatusResult, error) {
	if wait {
		readOnce := read
		read = func(ctx context.Context) (postgresMigrationPRStatusResult, error) {
			return readPostgresOperationWithRetry(ctx, postgresMigrationPRPollInterval, readOnce)
		}
	}
	var last postgresMigrationPRStatusResult
	announced := false
	for ctx.Err() == nil {
		out, err := read(ctx)
		if err != nil {
			return last, err
		}
		if ctx.Err() != nil {
			break
		}
		last = out
		if !wait || out.Readiness == nil || out.Readiness.Status != "pending" {
			return out, nil
		}
		if !announced {
			PrintProgress(osStderr, "Waiting for PostgreSQL rehearsal for %s PR #%d…", out.App, out.PR)
			announced = true
		}
		if err := sleepContext(ctx, postgresMigrationPRPollInterval); err != nil {
			return last, err
		}
	}
	return last, ctx.Err()
}

func renderPostgresMigrationPRWaitStopped(out postgresMigrationPRStatusResult, app string, pr int64, err error) int {
	if out.Readiness == nil {
		out.PostgresMigrationPullRequest = api.PostgresMigrationPullRequest{
			App: app, PR: pr, Status: "unverified", Code: "rehearsal_status_unobserved",
		}
		out.Readiness = &postgresrehearsal.PullRequestReadiness{Status: out.Status, Code: out.Code}
	}
	out.Wait = &postgresMigrationPRWaitOutcome{Status: "interrupted", Code: "rehearsal_wait_interrupted"}
	if errors.Is(err, context.DeadlineExceeded) {
		out.Wait = &postgresMigrationPRWaitOutcome{Status: "timed_out", Code: "rehearsal_wait_timeout"}
	}
	return renderPostgresMigrationPRStatus(out)
}

func renderPostgresMigrationPRStatus(result postgresMigrationPRStatusResult) int {
	exit := 0
	if result.Readiness != nil && !result.Readiness.Passed {
		exit = 1
	}
	if result.Wait != nil {
		exit = 130
		if result.Wait.Status == "timed_out" {
			exit = 3
		}
	}
	if jsonOutput {
		if code := jsonOut(json.NewEncoder(osStdout).Encode(result)); code != 0 {
			return code
		}
		return exit
	}
	if result.Wait != nil {
		_, _ = fmt.Fprintf(osStdout, "Wait: %s (%s)\n", result.Wait.Status, result.Wait.Code)
	}
	if result.Readiness != nil {
		_, _ = fmt.Fprintf(osStdout, "CI verdict: %s (%s)\n", result.Readiness.Status, result.Readiness.Code)
	}
	_, _ = fmt.Fprintf(osStdout, "PostgreSQL rehearsal for %s PR #%d: %s\n", result.App, result.PR, result.Status)
	if result.Code != "" {
		_, _ = fmt.Fprintf(osStdout, "Reason: %s\n", result.Code)
	}
	if result.BaseSHA != "" {
		_, _ = fmt.Fprintf(osStdout, "Base: %s\nCandidate: %s\n", result.BaseSHA, result.HeadSHA)
	}
	if result.Run != nil {
		_, _ = fmt.Fprintf(osStdout, "Run: %s\nStep: %s\n", result.Run.RunID, result.Run.Step)
		printManagedMigrationRunChecks(*result.Run)
	}
	if result.LockRisks != nil {
		renderPostgresMigrationLockRisks(osStdout, *result.LockRisks)
		if result.LockRisksTruncated {
			_, _ = fmt.Fprintln(osStdout, "  Additional advisory findings were omitted.")
		}
	}
	if probe := result.LockProbe; probe != nil {
		_, _ = fmt.Fprintf(osStdout, "Synthetic writer lock probe: %s", probe.Outcome)
		if probe.Code != "" {
			_, _ = fmt.Fprintf(osStdout, " (%s)", probe.Code)
		}
		_, _ = fmt.Fprintln(osStdout)
		if probe.Path != "" {
			table := strconv.Quote(probe.Table)
			if probe.Schema != "" {
				table = strconv.Quote(probe.Schema) + "." + table
			}
			_, _ = fmt.Fprintf(osStdout, "  %q line %d · %s · %d ms lock budget\n  %s\n",
				probe.Path, probe.Line, table, probe.LockBudgetMS, probe.NextAction)
		}
	}
	if writers := result.WriterCompatibility; writers != nil {
		_, _ = fmt.Fprintf(osStdout, "Staged writer compatibility: %s (%s) · %q\n", writers.Status, writers.Code, writers.Path)
		if writers.RunID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Writer run: %s\n", writers.RunID)
		}
		for _, item := range writers.Cases {
			_, _ = fmt.Fprintf(osStdout, "  %q: %s (%s)", item.Name, item.Status, item.Code)
			if item.Check != "" {
				_, _ = fmt.Fprintf(osStdout, " · %s", item.Check)
			}
			_, _ = fmt.Fprintln(osStdout)
			if result.Readiness != nil && result.Readiness.Code == "writer_cases_failed" && item.Status == "failed" && len(item.VerifyArgs) != 0 {
				args := make([]string, 0, len(item.VerifyArgs)+1)
				args = append(args, "gregale")
				for _, word := range item.VerifyArgs {
					args = append(args, quoteCLIArg(word))
				}
				_, _ = fmt.Fprintln(osStdout, "    Rerun (POSIX shells): "+strings.Join(args, " "))
			}
		}
	}
	renderPostgresMigrationTrafficSetup(osStdout, result.TrafficSetup)
	if traffic := result.Traffic; traffic != nil {
		printPostgresMigrationTraffic(traffic)
	}
	printPostgresMigrationTrafficCoverage(osStdout, result.TrafficCoverage)
	printPostgresMigrationTrafficWorkloads(osStdout, result.TrafficWorkloads)
	if result.TrafficBudget != nil {
		printPostgresMigrationTrafficBudget(result.TrafficBudget)
	}
	for _, fix := range result.FixSuggestions {
		_, _ = fmt.Fprintf(osStdout, "Fix preview for %q", fix.Path)
		if fix.Line > 0 {
			_, _ = fmt.Fprintf(osStdout, " on line %d", fix.Line)
		}
		_, _ = fmt.Fprintf(osStdout, " · %s\n", fix.Code)
		_, _ = fmt.Fprintln(osStdout, "Use fix_suggestions in --json for the commit-pinned preview and verification arguments.")
	}
	return exit
}

func printPostgresMigrationTrafficCoverage(w io.Writer, coverage *api.PostgresMigrationTrafficCoverage) {
	if coverage == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Traffic coverage: %s (up to %d probes)\n", coverage.Mode, coverage.ProbeLimit)
	if coverage.AnalysisCode != "" {
		_, _ = fmt.Fprintf(w, "  Analysis: %s\n", coverage.AnalysisCode)
	}
	for _, file := range coverage.Files {
		_, _ = fmt.Fprintf(w, "  %s %q (%s)", file.Status, file.Path, file.Code)
		if budget := file.Budget; budget != nil && budget.LimitMS != nil {
			_, _ = fmt.Fprintf(w, " · %s, limit %d ms", budget.Operation, *budget.LimitMS)
			if budget.ObservedMS != nil {
				_, _ = fmt.Fprintf(w, ", observed %d ms extra", *budget.ObservedMS)
			}
		}
		_, _ = fmt.Fprintln(w)
	}
}

func printPostgresMigrationTrafficBudget(budget *api.PostgresMigrationTrafficBudget) {
	_, _ = fmt.Fprintf(osStdout, "Traffic budget: %s (%s)", budget.Status, budget.Code)
	if budget.Workload != "" {
		_, _ = fmt.Fprintf(osStdout, " · workload %q", budget.Workload)
	}
	_, _ = fmt.Fprintln(osStdout)
	if budget.ObservedMS != nil && budget.LimitMS != nil {
		_, _ = fmt.Fprintf(osStdout, "  %q %s added %d ms (limit %d ms)\n", budget.Path, budget.Operation, *budget.ObservedMS, *budget.LimitMS)
	} else if budget.LimitMS != nil {
		_, _ = fmt.Fprintf(osStdout, "  %q blocked the %s until its %d ms lock timeout\n", budget.Path, budget.Operation, *budget.LimitMS)
	}
	_, _ = fmt.Fprintln(osStdout, "  "+budget.NextAction)
}

func printPostgresMigrationTraffic(traffic *api.PostgresMigrationTraffic) {
	_, _ = fmt.Fprintf(osStdout, "Migration traffic rehearsal: %s", traffic.Outcome)
	if traffic.Code != "" {
		_, _ = fmt.Fprintf(osStdout, " (%s)", traffic.Code)
	}
	_, _ = fmt.Fprintln(osStdout)
	if traffic.Path != "" {
		_, _ = fmt.Fprintf(osStdout, "  %q · %d ms workload lock budget\n", traffic.Path, traffic.LockBudgetMS)
	}
	for _, phase := range []struct {
		label string
		stats *api.PostgresMigrationTrafficPhase
	}{{"Baseline", traffic.Baseline}, {"During", traffic.During}} {
		if phase.stats == nil {
			continue
		}
		for _, operation := range []struct {
			label  string
			sample *api.PostgresMigrationTrafficSample
		}{{"read", phase.stats.Read}, {"write", phase.stats.Write}} {
			sample := operation.sample
			if sample == nil {
				_, _ = fmt.Fprintf(osStdout, "  %s %s: unmeasured\n", phase.label, operation.label)
				continue
			}
			_, _ = fmt.Fprintf(osStdout, "  %s %s: %s (%d ms)", phase.label, operation.label, sample.Status, sample.DurationMS)
			switch {
			case sample.BlockedByMigration:
				_, _ = fmt.Fprint(osStdout, ", blocked by migration")
			case sample.LockWaitObserved:
				_, _ = fmt.Fprint(osStdout, ", lock wait observed")
			}
			_, _ = fmt.Fprintln(osStdout)
		}
	}
}
