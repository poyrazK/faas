package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const postgresPromotionVerificationWaitTimeoutCode = "verification_wait_timeout"

func cmdVerifyPostgresPromotion(args []string) int {
	fs := newFlagSet("postgres promotion-capture verify", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	scope := fs.String("scope", "", "named destination environment")
	wait := fs.Bool("wait", false, "wait for saved evidence to finish")
	explain := fs.Bool("explain", false, "show query evidence behind the result")
	timeout := fs.Duration("timeout", 40*time.Minute, "maximum wait duration")
	thresholds := api.DefaultPostgresPromotionQueryAlertThresholds()
	fs.IntVar(&thresholds.MinLatencyIncreasePercent, "min-slowdown-percent", thresholds.MinLatencyIncreasePercent, "minimum percent increase in mean query execution time")
	fs.IntVar(&thresholds.MinAddedExecutionMSPerMinute, "min-added-ms-per-minute", thresholds.MinAddedExecutionMSPerMinute, "minimum added execution milliseconds per minute")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	id, err := uuid.Parse(fs.Arg(0))
	if fs.NArg() != 1 || err != nil || id == uuid.Nil || !api.ValidProjectSlug(*project) || !api.ValidProjectEnvironmentSlug(*scope) {
		return printErr("Invalid PostgreSQL verification target", api.ErrValidation("provide an exact promotion UUID, --project, and a named --scope"))
	}
	if *timeout <= 0 || flagWasSet(fs, "timeout") && !*wait {
		return printErr("Invalid PostgreSQL verification timeout", api.ErrValidation("--timeout requires --wait and a positive duration"))
	}
	if _, problem := thresholds.WithOverrides(nil, nil); problem != nil {
		return printErr("Invalid PostgreSQL verification thresholds", problem)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if !*wait {
		*timeout = 30 * time.Second
	}
	root, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(root, *timeout)
	defer cancel()
	getVerification := client.GetPostgresPromotionVerification
	if *explain {
		getVerification = client.ExplainPostgresPromotionVerification
	}
	report, err := waitForPostgresPromotionVerification(ctx, *wait, func(ctx context.Context) (api.PostgresPromotionVerification, error) {
		report, err := getVerification(ctx, *project, *scope, id.String(), thresholds)
		if err == nil && (report.PromotionID != id.String() || report.Project != *project || report.Environment != *scope || report.Thresholds != thresholds) {
			err = errors.New("verification response did not match the requested promotion and thresholds")
		}
		return report, err
	})
	if err != nil {
		if !*wait || !errors.Is(err, context.DeadlineExceeded) {
			return printErr("PostgreSQL promotion verification", err)
		}
		report = api.PostgresPromotionVerification{
			PromotionID: id.String(), Project: *project, Environment: *scope,
			Thresholds: thresholds, CheckedAt: time.Now().UTC(),
			Status: api.PostgresPromotionVerificationTimedOut, Code: postgresPromotionVerificationWaitTimeoutCode,
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL promotion %s %s (%s)\n", report.PromotionID, report.Status, report.Code)
		if report.TargetReleaseID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Target release %s\n", report.TargetReleaseID)
		}
		_, _ = fmt.Fprintf(osStdout, "  Budget %d%% slower and %d added ms/min\n", report.Thresholds.MinLatencyIncreasePercent, report.Thresholds.MinAddedExecutionMSPerMinute)
		if evidence := report.Explanation; evidence != nil {
			printPostgresPromotionVerificationExplanation(evidence)
		}
		if report.RetryAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  Retry after %s\n", report.RetryAt.Format(time.RFC3339))
		}
		if call := report.FollowUp; call != nil {
			args := []string{"gregale"}
			if org := client.ProjectOrganization(); org != "" {
				args = append(args, "--org", org)
			}
			a := call.Arguments
			args = append(args, "postgres", "incident", a.Database, "--app", a.App, "--scope", a.Environment, "--promotion", a.PromotionID)
			_, _ = fmt.Fprintf(osStdout, "  Inspect with %s\n", devSetupShellCommand(args))
		}
	}
	if report.Status == api.PostgresPromotionVerificationPassed {
		return 0
	}
	return 1
}

func printPostgresPromotionVerificationExplanation(evidence *api.PostgresPromotionVerificationExplanation) {
	_, _ = fmt.Fprintf(osStdout, "  Database-wide sample coverage %.1f%% before and %.1f%% after\n", evidence.BeforeCoveragePercent, evidence.AfterCoveragePercent)
	_, _ = fmt.Fprintf(osStdout, "  Queries over budget %d\n", evidence.MatchingQueryCount)
	if evidence.MatchingQueryCount > len(evidence.Queries) {
		_, _ = fmt.Fprintf(osStdout, "  Showing the top %d by added execution time\n", len(evidence.Queries))
	}
	for _, query := range evidence.Queries {
		_, _ = fmt.Fprintf(osStdout, "  Query %s  %.2f → %.2f ms/call (+%.1f%%), %.2f → %.2f calls/min, +%.2f execution ms/min\n",
			query.QueryID, query.Before.MeanExecutionMS, query.After.MeanExecutionMS, query.LatencyIncreasePercent,
			query.Before.CallsPerMinute, query.After.CallsPerMinute, query.AddedExecutionMSPerMinute)
	}
}

func waitForPostgresPromotionVerification(ctx context.Context, wait bool, read func(context.Context) (api.PostgresPromotionVerification, error)) (api.PostgresPromotionVerification, error) {
	if !wait {
		return read(ctx)
	}
	const interval = 10 * time.Second
	report, err := readPostgresOperationWithRetry(ctx, interval, read)
	for err == nil && report.Status == api.PostgresPromotionVerificationPending {
		delay := interval
		if report.RetryAt != nil && report.RetryAt.After(report.CheckedAt) {
			delay = max(delay, report.RetryAt.Sub(report.CheckedAt))
		}
		if err = sleepContext(ctx, delay); err != nil {
			break
		}
		var next api.PostgresPromotionVerification
		next, err = readPostgresOperationWithRetry(ctx, interval, read)
		if err == nil {
			report = next
		}
	}
	if report.Status == api.PostgresPromotionVerificationPending && errors.Is(err, context.DeadlineExceeded) {
		report.Status, report.Code = api.PostgresPromotionVerificationTimedOut, postgresPromotionVerificationWaitTimeoutCode
		err = nil
	}
	return report, err
}
