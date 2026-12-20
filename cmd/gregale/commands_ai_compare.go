// commands_ai_compare.go — `gregale ai routes compare` (ADR 20261217151500):
// compare a route's first target with a later one on text fixtures or one
// app's captured calls, before a canary sends it real traffic.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const aiRoutesCompareUsage = "usage: gregale ai routes compare <route-id> --position <2-5> --judge <integration-id>:<model> --budget <USD> " +
	"(--fixture <text> | --fixture-file <path>)... | --app <slug> [--capture <id>]... [--feature <name>] [--capture-model <model>] " +
	"[--model <model>] [--max-loss-rate <percent>] [--require-json] [--expect <key>=<json>]... [--approve <quote> | --yes] [--no-wait] [--timeout <duration>]\n" +
	"       gregale ai routes compare <route-id> show <comparison-id>"

// aiComparePollInterval is how often a queued comparison is read again.
var aiComparePollInterval = 2 * time.Second

type aiCompareFlags struct {
	approve, app   *string
	yes, noWait    *bool
	timeout        *time.Duration
	position, loss *int
	judge, budget  *string
	model, feature *string
	captureModel   *string
	requireJSON    *bool
	fixtures       stringListFlag
	fixtureFiles   stringListFlag
	captures       stringListFlag
	expected       stringListFlag
}

func cmdAIRoutesCompare(client *api.Client, args []string) int {
	if len(args) == 3 && args[1] == "show" {
		result, err := client.GetOutboundAIComparison(context.Background(), args[0], args[2])
		if err != nil {
			return printErr("Could not read the comparison", err)
		}
		return printAIComparison(args[0], result, false)
	}
	fs := newFlagSet("ai routes compare", flag.ContinueOnError)
	f := &aiCompareFlags{
		position:     fs.Int("position", 0, "the route target (2 to 5) to compare with the first"),
		judge:        fs.String("judge", "", "<integration-id>:<model> that judges each pair of answers (required)"),
		budget:       fs.String("budget", "", "the most this run may cost, in US dollars (required)"),
		model:        fs.String("model", "", "the model for route targets that pin none"),
		app:          fs.String("app", "", "compare on this app's captured calls instead of fixtures"),
		feature:      fs.String("feature", "", "with --app: only captures of this feature"),
		captureModel: fs.String("capture-model", "", "with --app: only captures answered by this model (default: the first target's)"),
		loss:         fs.Int("max-loss-rate", 0, "pass when losses and errors are at most this percent of the cases"),
		requireJSON:  fs.Bool("require-json", false, "count a candidate answer that is not valid JSON as a loss"),
		approve:      fs.String("approve", "", "run the comparison this quote was printed for"),
		yes:          fs.Bool("yes", false, "run the comparison without reviewing its estimate first; --budget still caps it"),
		noWait:       fs.Bool("no-wait", false, "print the queued comparison without waiting for its verdict"),
		timeout:      fs.Duration("timeout", 30*time.Minute, "how long to wait for the verdict"),
	}
	fs.Var(&f.fixtures, "fixture", "a user message to send to both targets (repeatable)")
	fs.Var(&f.fixtureFiles, "fixture-file", "a file whose whole text is one fixture (repeatable)")
	fs.Var(&f.expected, "expect", "KEY=JSON: count a candidate answer as a loss unless it is a JSON object whose KEY has this value (repeatable)")
	fs.Var(&f.captures, "capture", "with --app: a captured call from the preview's eligible list (repeatable)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || (*f.approve != "" && *f.yes) {
		return printErr("Invalid ai routes compare arguments", errors.New(aiRoutesCompareUsage))
	}
	routeID := fs.Arg(0)
	req, err := f.request(client)
	if err != nil {
		return printErr("Invalid comparison", err)
	}
	ctx := context.Background()
	req.Quote = *f.approve
	if req.Quote == "" {
		preview, err := client.CompareOutboundAIModels(ctx, routeID, req)
		if err != nil {
			return printErr("Could not estimate the comparison", err)
		}
		if !*f.yes || preview.Quote == "" {
			return printAIComparison(routeID, preview, *f.yes)
		}
		req.Quote = preview.Quote
	}
	run, err := client.CompareOutboundAIModels(ctx, routeID, req)
	if err != nil {
		return printErr("Could not start the comparison", err)
	}
	if !*f.noWait {
		deadline := time.Now().Add(*f.timeout)
		for run.State == "pending" || run.State == "running" {
			if time.Now().After(deadline) {
				return printErr("Comparison still running", fmt.Errorf("check later with gregale ai routes compare %s show %s", routeID, run.ID))
			}
			time.Sleep(aiComparePollInterval)
			if run, err = client.GetOutboundAIComparison(ctx, routeID, run.ID); err != nil {
				return printErr("Could not read the comparison", err)
			}
		}
	}
	return printAIComparison(routeID, run, false)
}

// request builds the comparison from the flags. An app is sent by ID, so its
// slug is looked up first.
func (f *aiCompareFlags) request(client *api.Client) (api.AIComparisonRequest, error) {
	req := api.AIComparisonRequest{Target: *f.position, Model: *f.model, Feature: *f.feature, CaptureModel: *f.captureModel,
		CaptureIDs: f.captures, MaxLossRate: *f.loss, RequireJSON: *f.requireJSON}
	var ok bool
	if req.JudgeIntegrationID, req.JudgeModel, ok = strings.Cut(*f.judge, ":"); !ok || req.JudgeIntegrationID == "" {
		return req, errors.New("--judge is <integration-id>:<model>")
	}
	if *f.budget == "" {
		return req, errors.New("--budget is required: the most this run may cost, in US dollars")
	}
	var err error
	if req.Budget, err = parseUSDMillicents(*f.budget); err != nil {
		return req, fmt.Errorf("--budget: %w", err)
	}
	for _, spec := range f.expected {
		key, value, ok := strings.Cut(spec, "=")
		if !ok || key == "" || !json.Valid([]byte(value)) {
			return req, fmt.Errorf("--expect %q is not KEY=JSON, such as status=\"ok\" or count=3", spec)
		}
		if req.Expected == nil {
			req.Expected = map[string]json.RawMessage{}
		}
		req.Expected[key] = json.RawMessage(value)
	}
	req.Fixtures = append(req.Fixtures, f.fixtures...)
	for _, path := range f.fixtureFiles {
		text, err := os.ReadFile(path) // #nosec G304 -- the operator names the file
		if err != nil {
			return req, fmt.Errorf("read fixture file: %w", err)
		}
		req.Fixtures = append(req.Fixtures, string(text))
	}
	if (*f.app == "") == (len(req.Fixtures) == 0) {
		return req, errors.New("give fixtures (--fixture, --fixture-file) or one app's captures (--app), not both")
	}
	if *f.app != "" {
		app, err := client.GetApp(context.Background(), *f.app)
		if err != nil {
			return req, fmt.Errorf("look up app %s: %w", *f.app, err)
		}
		req.AppID = app.ID
	}
	if !req.Valid() {
		return req, fmt.Errorf("--position is 2 to %d, --budget above 0 and at most %s, --max-loss-rate 0 to 100, at most %d cases of at most %d bytes each",
			api.OutboundAIRouteTargetsMax, financialMoney(api.AIComparisonMaxCost), api.AIComparisonMaxCases, api.AIComparisonMaxText)
	}
	return req, nil
}

// printAIComparison prints an estimate, a queued run or a finished result.
// A finished comparison that did not pass exits 1, so scripts can gate on it.
func printAIComparison(routeID string, c api.AIComparison, wantedRun bool) int {
	finished := c.State == "done" || c.State == "failed"
	exit := boolToExit((finished && c.Verdict != "pass") || wantedRun)
	if jsonOutput {
		if err := writeJSON(c); err != nil {
			return jsonOut(err)
		}
		return exit
	}
	target := func(label string, t api.AIComparisonTarget) {
		_, _ = fmt.Fprintf(osStdout, "  %-9s %s %s (%s), estimate %s\n", label, t.IntegrationID, t.Model, t.Provider, financialMoney(t.Estimate))
	}
	switch {
	case c.ID == "" && c.Quote == "":
		_, _ = fmt.Fprintf(osStdout, "No cases selected yet. Eligible captures: %d\n", len(c.Eligible))
		for _, id := range c.Eligible {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s\n", id, c.Previews[id])
		}
		printAIComparisonExcluded(c.Excluded)
		_, _ = fmt.Fprintln(osStdout, "Run again with --capture <id> for each call to compare.")
	case c.ID == "":
		_, _ = fmt.Fprintf(osStdout, "Comparison of target 1 and target %d of route %s (not started)\n", c.Target, routeID)
		target("baseline", c.Baseline)
		target("candidate", c.Candidate)
		target("judge", c.Judge)
		_, _ = fmt.Fprintf(osStdout, "  total estimate %s\n", financialMoney(c.Baseline.Estimate+c.Candidate.Estimate+c.Judge.Estimate))
		printAIComparisonExcluded(c.Excluded)
		_, _ = fmt.Fprintf(osStdout, "Run it with the same flags plus: --approve %s\n", c.Quote)
	default:
		_, _ = fmt.Fprintf(osStdout, "Comparison %s: %s", c.ID, c.State)
		if c.Verdict != "" {
			_, _ = fmt.Fprintf(osStdout, ", verdict %s", c.Verdict)
		}
		if c.Reason != "" {
			_, _ = fmt.Fprintf(osStdout, " (%s)", c.Reason)
		}
		_, _ = fmt.Fprintln(osStdout)
		if !finished {
			_, _ = fmt.Fprintf(osStdout, "Read it with: gregale ai routes compare %s show %s\n", routeID, c.ID)
			break
		}
		_, _ = fmt.Fprintf(osStdout, "  %d scored, %d lost, spent %s\n", c.Scored, c.Losses, financialMoney(c.Spent))
		for _, pair := range c.Pairs {
			_, _ = fmt.Fprintf(osStdout, "  %s  %s\n", pair.ID, pair.Verdict)
		}
		if c.Verdict == "pass" {
			_, _ = fmt.Fprintf(osStdout, "Start its canary within %d minutes: gregale ai routes canary %s --position %d --comparison %s\n",
				api.AIComparisonResultMinutes, routeID, c.Target, c.ID)
		}
	}
	return exit
}

func printAIComparisonExcluded(excluded map[string]int) {
	reasons := make([]string, 0, len(excluded))
	for reason := range excluded {
		reasons = append(reasons, reason)
	}
	sort.Strings(reasons)
	for _, reason := range reasons {
		_, _ = fmt.Fprintf(osStdout, "  excluded: %d %s\n", excluded[reason], reason)
	}
}
