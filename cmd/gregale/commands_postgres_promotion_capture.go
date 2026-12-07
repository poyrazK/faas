package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdPostgresPromotionCapture(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale postgres promotion-capture <set|status|check|preview|verify|timeline|disable> ...", "postgres")
		return 1
	}
	action := args[0]
	if action == "verify" {
		return cmdVerifyPostgresPromotion(args[1:])
	}
	if action == "timeline" {
		return cmdPostgresPromotionTimeline(args[1:])
	}
	switch action {
	case "set", "status", "check", "preview", "disable":
	default:
		return unknownSubcommandChoices(os.Stderr, "postgres promotion-capture", nestedCliCommand("postgres", "promotion-capture"), action)
	}
	fs := newFlagSet("postgres promotion-capture "+action, flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	scope := fs.String("scope", "", "named destination environment")
	var bindingID, webhookID string
	var percent, addedMS int
	var disableWebhook bool
	var previewSince string
	if action == "set" {
		fs.StringVar(&bindingID, "binding", "", "ready PostgreSQL binding UUID")
		fs.StringVar(&webhookID, "webhook", "", "app webhook UUID for promotion regression notifications")
		fs.BoolVar(&disableWebhook, "disable-webhook", false, "disable regression notifications")
	}
	if action == "preview" {
		fs.StringVar(&previewSince, "since", api.DefaultPostgresPromotionQueryAlertPreviewSince, "lookback duration (maximum 30 days)")
	}
	if action == "set" || action == "preview" {
		fs.IntVar(&percent, "min-slowdown-percent", api.DefaultPostgresPromotionQuerySlowdownPercent, "minimum percent increase in mean query execution time")
		fs.IntVar(&addedMS, "min-added-ms-per-minute", api.DefaultPostgresPromotionQueryAddedMSPerMinute, "minimum additional query execution milliseconds per minute")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 0 || !api.ValidProjectSlug(*project) || !api.ValidProjectEnvironmentSlug(*scope) {
		return printErr("Invalid promotion capture target", api.ErrValidation("provide --project and a named --scope"))
	}
	if action == "preview" {
		opts := api.PostgresPromotionQueryAlertPreviewOptions{Since: previewSince}
		if flagWasSet(fs, "min-slowdown-percent") {
			opts.MinLatencyIncreasePercent = &percent
		}
		if flagWasSet(fs, "min-added-ms-per-minute") {
			opts.MinAddedExecutionMSPerMinute = &addedMS
		}
		return cmdPreviewPostgresPromotionAlert(*project, *scope, opts)
	}
	if action == "set" {
		id, err := uuid.Parse(bindingID)
		if err != nil || id == uuid.Nil {
			return printErr("Invalid capture binding", api.ErrValidation("--binding must name a PostgreSQL binding UUID"))
		}
		bindingID = id.String()
	}
	request := api.SetPostgresPromotionQueryCapturePolicyRequest{BindingID: &bindingID}
	if action == "set" && (flagWasSet(fs, "webhook") || disableWebhook || flagWasSet(fs, "min-slowdown-percent") || flagWasSet(fs, "min-added-ms-per-minute")) {
		if disableWebhook && flagWasSet(fs, "webhook") {
			return printErr("Invalid regression notification", api.ErrValidation("choose --webhook or --disable-webhook"))
		}
		if !disableWebhook {
			id, err := uuid.Parse(webhookID)
			if err != nil || id == uuid.Nil {
				return printErr("Invalid regression notification", api.ErrValidation("--webhook must name an app webhook UUID"))
			}
			webhookID = id.String()
		}
		request.RegressionAlert = &api.SetPostgresPromotionQueryAlertRequest{WebhookID: &webhookID}
		if flagWasSet(fs, "min-slowdown-percent") {
			request.RegressionAlert.MinLatencyIncreasePercent = &percent
		}
		if flagWasSet(fs, "min-added-ms-per-minute") {
			request.RegressionAlert.MinAddedExecutionMSPerMinute = &addedMS
		}
		if _, problem := request.RegressionAlert.Policy(); problem != nil {
			return printErr("Invalid regression notification", problem)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if action == "check" {
		policy, err := client.CheckPostgresPromotionQueryCapturePolicy(ctx, *project, *scope)
		if err != nil {
			return printErr("PostgreSQL promotion capture check", err)
		}
		return renderPostgresPromotionCaptureCheck(policy)
	}
	var policy api.PostgresPromotionQueryCapturePolicy
	if action == "status" {
		policy, err = client.GetPostgresPromotionQueryCapturePolicy(ctx, *project, *scope)
	} else {
		policy, err = client.SetPostgresPromotionQueryCapturePolicy(ctx, *project, *scope, request)
	}
	if err != nil {
		return printErr("PostgreSQL promotion capture", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(policy))
	}
	if policy.EnabledAt == nil {
		_, _ = fmt.Fprintln(osStdout, "PostgreSQL promotion capture is disabled.")
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL promotion capture enabled for database %s via binding %s\n", policy.DatabaseID, policy.BindingID)
	}
	if alert := policy.RegressionAlert; alert != nil {
		_, _ = fmt.Fprintf(osStdout, "  Regression webhook %s requires at least %d%% higher mean query execution time and %d added ms/min\n",
			alert.WebhookID, alert.MinLatencyIncreasePercent, alert.MinAddedExecutionMSPerMinute)
	}
	return 0
}

func renderPostgresPromotionCaptureCheck(policy api.PostgresPromotionQueryCapturePolicy) int {
	report := policy.Readiness
	if report == nil {
		return printErr("PostgreSQL promotion capture check", api.ErrCapacity("this API did not return a readiness report"))
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(policy)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL promotion capture readiness %s\n", report.Status)
		if policy.DatabaseID != "" {
			_, _ = fmt.Fprintf(osStdout, "  Database %s via binding %s\n", policy.DatabaseID, policy.BindingID)
		}
		if policy.RegressionAlert != nil {
			_, _ = fmt.Fprintf(osStdout, "  Regression webhook %s\n", policy.RegressionAlert.WebhookID)
		}
		for _, check := range report.Checks {
			_, _ = fmt.Fprintf(osStdout, "  %s %s (%s)\n", check.Name, check.Status, check.Code)
			if check.NextAction != nil {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", check.NextAction.Message)
			}
		}
		if samples := report.Samples; samples != nil {
			_, _ = fmt.Fprintf(osStdout, "  Recent observation coverage %.0f%%\n", samples.CoveragePercent)
			if samples.LastSampleAt != nil {
				_, _ = fmt.Fprintf(osStdout, "    Last sample %s\n", samples.LastSampleAt.Format(time.RFC3339))
			}
		}
		if delivery := report.Delivery; delivery != nil {
			if delivery.DeliveredAt != nil {
				_, _ = fmt.Fprintf(osStdout, "  Confirmed delivery %s at %s\n", delivery.DeliveryID, delivery.DeliveredAt.Format(time.RFC3339))
			} else {
				_, _ = fmt.Fprintln(osStdout, "  Delivery evidence has no retained confirmation for this selection.")
			}
		}
		if report.RetryAt != nil {
			_, _ = fmt.Fprintf(osStdout, "  Retry after %s\n", report.RetryAt.Format(time.RFC3339))
		}
	}
	if report.Status == "ready" {
		return 0
	}
	return 1
}

func renderPostgresPromotionQueryNotification(w io.Writer, notification *api.PostgresPromotionQueryNotification) {
	if notification == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "    Regression notification %s (%s)", notification.Status, notification.Code)
	if notification.DeliveryID != "" {
		_, _ = fmt.Fprintf(w, " · delivery %s", notification.DeliveryID)
	}
	_, _ = fmt.Fprintln(w)
}
