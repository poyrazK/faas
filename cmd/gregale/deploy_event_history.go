package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func parseDeployEventHistory(from, until string, limit int) (*api.EventRoutingImpactRequest, error) {
	options := api.EventReplayPreviewOptions{Limit: limit}
	for _, field := range []struct {
		flag, value string
		target      *time.Time
	}{{"--event-history-from", from, &options.From}, {"--event-history-until", until, &options.Until}} {
		parsed, err := time.Parse(time.RFC3339Nano, field.value)
		if err != nil {
			return nil, fmt.Errorf("%s requires an RFC3339 acceptance timestamp", field.flag)
		}
		*field.target = parsed.UTC()
	}
	if limit < 1 || limit > api.EventReplayPreviewPageMax {
		return nil, fmt.Errorf("--event-history-limit must be between 1 and %d", api.EventReplayPreviewPageMax)
	}
	if err := options.Validate(); err != nil {
		return nil, err
	}
	return &api.EventRoutingImpactRequest{From: options.From, Until: options.Until, Limit: options.Limit}, nil
}

func addDeployEventHistory(ctx context.Context, client *api.Client, opts *diffCLIOptions) error {
	if opts.EventHistory == nil {
		if opts.MaxEventLoss != nil {
			return errors.New("event loss budget requires a history window")
		}
		return nil
	}
	if opts.EventSubscriptions == nil {
		return errors.New("event history requires a source manifest for the target app")
	}
	req := *opts.EventHistory
	req.EventSubscriptions = *opts.EventSubscriptions
	report, err := client.PreviewEventRoutingImpact(ctx, opts.Slug, req)
	if err != nil {
		return err
	}
	preview := cliPreviewSummary{}
	if opts.Preview != nil {
		preview = *opts.Preview
	}
	preview.EventHistory = &report
	if opts.MaxEventLoss != nil {
		gate := api.EvaluateEventLossGate(report, *opts.MaxEventLoss)
		preview.EventLossGate = &gate
	}
	opts.Preview = &preview
	return nil
}

func renderDeployEventHistory(w io.Writer, report *api.EventRoutingImpactResponse) {
	if report == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "Retained event routing impact\n  Examined %d retained events, %d → %d subscription matches\n  %d gained a match, %d lost a match\n",
		report.ExaminedCount, report.ActiveMatchCount, report.ProposedMatchCount, report.GainedEventCount, report.LostEventCount)
	_, _ = fmt.Fprintf(w, "  Acceptance window [%s, %s)\n", report.From.Format(time.RFC3339Nano), report.CutoffAt.Format(time.RFC3339Nano))
	if report.Truncated {
		_, _ = fmt.Fprintln(w, "  Scan limit reached. Narrow the window to examine all retained events in it.")
	}
	for _, direction := range []struct {
		label   string
		reasons map[string]int
	}{{"Gain", report.GainReasons}, {"Loss", report.LossReasons}} {
		for _, reason := range slices.Sorted(maps.Keys(direction.reasons)) {
			_, _ = fmt.Fprintf(w, "  %s reason %s (%d events)\n", direction.label, reason, direction.reasons[reason])
		}
	}
	for _, example := range report.Examples {
		_, _ = fmt.Fprintf(w, "  %s / %q  %s\n", example.EventSource, example.EventID, example.ReceiptURL)
		for _, change := range example.Changes {
			_, _ = fmt.Fprintf(w, "    %s / %s  %d → %d (%s)\n", change.Source, change.Type, change.ActiveMatches, change.ProposedMatches, strings.Join(change.Reasons, ", "))
		}
	}
}
