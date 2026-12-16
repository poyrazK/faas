// adr: 20261130160000 — data-api cron list, run, runs and remove.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func cmdDataAPICronList(args []string) int {
	fs := newFlagSet("data-api cron list", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPICronListUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	jobs, err := dataAPIJobs(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not list jobs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(jobs))
	}
	_, _ = fmt.Fprint(osStdout, dataAPICronListText(fs.Arg(0), jobs))
	return 0
}

func dataAPICronListText(slug string, jobs []dataAPIJob) string {
	if len(jobs) == 0 {
		return fmt.Sprintf("%s has no scheduled jobs. Add one with `gregale data-api cron add %s JOB --call SCHEMA.FUNCTION --schedule CRON`.\n", slug, slug)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-20s %-18s %-32s %-8s %s\n", "JOB", "SCHEDULE", "CALLS", "ALERT", "LAST RUN")
	for _, job := range jobs {
		calls := job.Function
		if job.Subject != "" {
			calls += " as " + job.Subject
		}
		alert, last := "-", job.LastFiredAt
		if job.AlertRuleID != "" {
			alert = "on"
		}
		if last == "" {
			last = "never"
		}
		if !job.Enabled {
			last += " (paused)"
		}
		fmt.Fprintf(&b, "%-20s %-18s %-32s %-8s %s\n", job.Name, dataAPIJobWhen(job), calls, alert, last)
	}
	return b.String()
}

func cmdDataAPICronRun(args []string) int {
	fs := newFlagSet("data-api cron run", flag.ContinueOnError)
	wait := fs.Duration("wait", time.Minute, "how long to wait for the run to finish (0 returns once queued)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || *wait < 0 || *wait > 10*time.Minute {
		PrintUsage(os.Stderr, dataAPICronRunUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	run, err := dataAPICronRun(context.Background(), client, fs.Arg(0), fs.Arg(1), *wait, dataAPICronPoll, time.Now)
	if err != nil {
		return printErr("Could not run the job", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(run)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprint(osStdout, dataAPICronRunText(fs.Arg(0), fs.Arg(1), run))
	}
	// A finished run that did not succeed exits 1 in both output modes.
	if run != nil && run.Outcome != api.CronRunSuccess && run.Outcome != api.CronRunRunning {
		return 1
	}
	return 0
}

// dataAPICronRun fires the job's cron now and waits up to wait for the run
// that started after it. A nil run means it was queued and not yet seen.
func dataAPICronRun(ctx context.Context, client *api.Client, slug, name string, wait, poll time.Duration, now func() time.Time) (*api.CronRun, error) {
	job, err := dataAPIJobNamed(ctx, client, slug, name)
	if err != nil {
		return nil, err
	}
	fired := now().Add(-2 * time.Second)
	if _, err := client.FireCron(ctx, job.CronID); err != nil {
		return nil, err
	}
	deadline := now().Add(wait)
	var seen *api.CronRun
	for {
		runs, err := client.ListCronRuns(ctx, job.CronID, "", 5)
		if err != nil {
			return nil, err
		}
		for i := range runs.Runs {
			if !runs.Runs[i].StartedAt.Before(fired) {
				seen = &runs.Runs[i]
				break
			}
		}
		if seen != nil && seen.Outcome != api.CronRunRunning || !now().Before(deadline) {
			return seen, nil
		}
		select {
		case <-ctx.Done():
			return seen, ctx.Err()
		case <-time.After(poll):
		}
	}
}

func dataAPICronRunText(slug, name string, run *api.CronRun) string {
	switch {
	case run == nil:
		return fmt.Sprintf("Queued job %s. See it with `gregale data-api cron runs %s %s`.\n", name, slug, name)
	case run.Outcome == api.CronRunRunning:
		return fmt.Sprintf("Job %s is still running. See it with `gregale data-api cron runs %s %s`.\n", name, slug, name)
	case run.Outcome == api.CronRunSuccess:
		return fmt.Sprintf("Job %s succeeded in %s.\n", name, dataAPIRunDuration(*run))
	}
	text := fmt.Sprintf("Job %s %s after %s", name, run.Outcome, dataAPIRunDuration(*run))
	if run.Error != "" {
		text += ": " + run.Error
	}
	text += ".\n"
	if strings.Contains(run.Error, "404") {
		text += "If the API answered 404, it may predate scheduled jobs: run `gregale data-api deploy " + slug + "`, or check that the function is in an exposed schema.\n"
	}
	return text + fmt.Sprintf("The API's logs show the job's error (route jobs): `gregale logs %s --since 1h`.\n", slug)
}

func dataAPIRunDuration(run api.CronRun) string {
	if run.DurationMs == nil {
		return "an unknown time"
	}
	return (time.Duration(*run.DurationMs) * time.Millisecond).String()
}

func cmdDataAPICronRuns(args []string) int {
	fs := newFlagSet("data-api cron runs", flag.ContinueOnError)
	limit := fs.Int("limit", 20, "runs to show, newest first (1 to 100)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) || *limit < 1 || *limit > 100 {
		PrintUsage(os.Stderr, dataAPICronRunsUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	runs, err := dataAPICronRuns(context.Background(), client, fs.Arg(0), fs.Arg(1), *limit)
	if err != nil {
		return printErr("Could not list runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(runs))
	}
	_, _ = fmt.Fprint(osStdout, dataAPICronRunsText(fs.Arg(1), runs))
	return 0
}

func dataAPICronRuns(ctx context.Context, client *api.Client, slug, name string, limit int) ([]api.CronRun, error) {
	job, err := dataAPIJobNamed(ctx, client, slug, name)
	if err != nil {
		return nil, err
	}
	runs, err := client.ListCronRuns(ctx, job.CronID, "", limit)
	if err != nil {
		return nil, err
	}
	return runs.Runs, nil
}

func dataAPICronRunsText(name string, runs []api.CronRun) string {
	if len(runs) == 0 {
		return fmt.Sprintf("Job %s has not run yet.\n", name)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%-22s %-10s %-10s %s\n", "STARTED (UTC)", "OUTCOME", "DURATION", "ERROR")
	for _, run := range runs {
		duration := "-"
		if run.DurationMs != nil {
			duration = dataAPIRunDuration(run)
		}
		fmt.Fprintf(&b, "%-22s %-10s %-10s %s\n", run.StartedAt.UTC().Format("2006-01-02 15:04:05"), run.Outcome, duration, run.Error)
	}
	return b.String()
}

func cmdDataAPICronRemove(args []string) int {
	fs := newFlagSet("data-api cron remove", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 2 || !api.ValidAppSlug(fs.Arg(0)) {
		PrintUsage(os.Stderr, dataAPICronRemoveUsage, "data-api")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := dataAPICronRemove(context.Background(), client, fs.Arg(0), fs.Arg(1)); err != nil {
		return printErr("Could not remove the job", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]string{"app": fs.Arg(0), "removed": fs.Arg(1)}))
	}
	PrintOK(osStdout, "Removed job %s from %s.", fs.Arg(1), fs.Arg(0))
	return 0
}

// dataAPICronRemove deletes the job's cron first, so nothing fires a job
// whose definition is gone, then its alert and definition.
func dataAPICronRemove(ctx context.Context, client *api.Client, slug, name string) error {
	job, err := dataAPIJobNamed(ctx, client, slug, name)
	if err != nil {
		return err
	}
	if err := client.DeleteCron(ctx, job.CronID); err != nil {
		return fmt.Errorf("delete the job's cron: %w", err)
	}
	if job.AlertRuleID != "" {
		if err := client.DeleteAlertRule(ctx, slug, job.AlertRuleID); err != nil {
			return fmt.Errorf("delete the job's alert: %w", err)
		}
	}
	err = client.UnsetSecretWithScope(ctx, slug, dataAPIJobSecretPrefix+strings.ToUpper(name), api.DefaultEnvScope)
	var problem *api.APIError
	if err != nil && (!errors.As(err, &problem) || problem.Problem.Status != 404) {
		return fmt.Errorf("delete the job's definition: %w", err)
	}
	return nil
}
