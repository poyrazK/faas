// adr: 20261231200000 — first reports from the events an environment has.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	insightSuggestDays = 7
	// insightSuggestEvents bounds how many events are measured, the most
	// recent ones, and
	// insightSuggestSteps how many of them the funnel takes.
	insightSuggestEvents = 20
	insightSuggestSteps  = 3
)

// insightEventReach is how many units sent an event in the range.
type insightEventReach struct {
	Event string `json:"event"`
	Units int64  `json:"units"`
}

// insightSuggestion is `insight suggest --json`. Funnel or Retention is
// absent when the events cannot make one; Reason says why.
type insightSuggestion struct {
	Unit      string                   `json:"unit"`
	Events    []insightEventReach      `json:"events"`
	Funnel    *api.SavedInsightRequest `json:"funnel,omitempty"`
	Retention *api.SavedInsightRequest `json:"retention,omitempty"`
	Reason    string                   `json:"reason,omitempty"`
	Saved     []string                 `json:"saved,omitempty"`
	// Kept are reports an earlier run or a person saved under the same key;
	// they were not changed.
	Kept []string `json:"kept,omitempty"`
	// NotMeasured counts the less recent events beyond the bound.
	NotMeasured int `json:"events_not_measured,omitempty"`
}

// cmdInsightSuggest proposes a first funnel and retention report.
func cmdInsightSuggest(args []string) int {
	fs := newFlagSet("insights-suggest", flag.ContinueOnError)
	project := fs.String("project", "", "project slug")
	environment := fs.String("environment", "production", "named project environment")
	save := fs.Bool("save", false, "save both reports as starter-funnel and starter-retention")
	positionals, err := parseInterleaved(fs, args)
	if err != nil {
		return 1
	}
	defaultLinkedProject(project)
	if *project == "" || len(positionals) != 0 {
		PrintUsage(os.Stderr, "gregale insight suggest --project SLUG [--save]", "insights")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	out, err := insightSuggest(ctx, client, *project, *environment)
	if err != nil {
		return printErr("Analytics query failed", err)
	}
	if *save {
		if err := saveInsightSuggestion(ctx, client, *project, *environment, &out); err != nil {
			return printErr("Could not save the reports", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	return printInsightSuggestion(ctx, client, *project, *environment, out)
}

func insightSuggest(ctx context.Context, client *Client, project, environment string) (insightSuggestion, error) {
	catalog, err := insightEventCatalog(ctx, client, project, environment)
	if err != nil {
		return insightSuggestion{}, err
	}
	names := []string{}
	for _, e := range catalog.Events {
		// Request events are traffic, not steps a person takes.
		if !strings.HasPrefix(e.Name, "gregale.") {
			names = append(names, e.Name)
		}
	}
	skipped := max(0, len(names)-insightSuggestEvents)
	names = names[:len(names)-skipped]
	customers, err := insightReach(ctx, client, project, environment, "customer", names)
	if err != nil {
		return insightSuggestion{}, err
	}
	// Visitors who have not signed up count per subject only.
	subjects, err := insightReach(ctx, client, project, environment, "subject", names)
	if err != nil {
		return insightSuggestion{}, err
	}
	unit, reach := "customer", customers
	if insightSubjectsReachFurther(subjects, customers) {
		unit, reach = "subject", subjects
	}
	out := suggestInsights(unit, reach)
	out.NotMeasured = skipped
	return out, nil
}

// insightSubjectsReachFurther picks the unit that shows the most: the one
// with more events, or with as many events and a wider first step. A
// thousand visitors and five customers on the same events are visitors.
func insightSubjectsReachFurther(subjects, customers []insightEventReach) bool {
	if len(subjects) != len(customers) {
		return len(subjects) > len(customers)
	}
	widest := func(reach []insightEventReach) (units int64) {
		for _, r := range reach {
			units = max(units, r.Units)
		}
		return units
	}
	return widest(subjects) > widest(customers)
}

// insightReach counts the units of each event over the last week, leaving
// out events no unit sent. A unit counts once per day it sent the event, so
// the number ranks events; the reports count people once.
func insightReach(ctx context.Context, client *Client, project, environment, unit string, names []string) ([]insightEventReach, error) {
	from := time.Now().UTC().AddDate(0, 0, -insightSuggestDays)
	out := []insightEventReach{}
	for _, name := range names {
		q := url.Values{"event": {name}, "unit": {unit}}
		setTimes(q, &from, nil)
		series, err := client.ProjectInsightEvents(ctx, project, environment, q)
		if err != nil {
			return nil, fmt.Errorf("count %s: %w", name, err)
		}
		reach := insightEventReach{Event: name}
		for _, p := range series.Points {
			reach.Units += p.Units
		}
		if reach.Units > 0 {
			out = append(out, reach)
		}
	}
	return out, nil
}

// suggestInsights orders the events from the most to the fewest units, as
// people drop out along a path, and builds both reports from that order.
func suggestInsights(unit string, reach []insightEventReach) insightSuggestion {
	reach = slices.Clone(reach)
	slices.SortStableFunc(reach, func(a, b insightEventReach) int {
		return cmp.Or(cmp.Compare(b.Units, a.Units), cmp.Compare(a.Event, b.Event))
	})
	out := insightSuggestion{Unit: unit, Events: reach}
	if len(reach) == 0 {
		out.Reason = fmt.Sprintf("no events in the last %d days", insightSuggestDays)
		return out
	}
	entry := api.InsightStepRequest{Event: reach[0].Event}
	out.Retention = &api.SavedInsightRequest{Key: "starter-retention", Name: "Do people come back?", Kind: "retention",
		Retention: &api.InsightRetentionRequest{Start: entry, Return: entry, Period: "week", Periods: 4, Unit: unit}}
	if len(reach) == 1 {
		out.Reason = "a funnel needs a second event, such as a sign-up or an order"
		return out
	}
	funnel := &api.InsightFunnelRequest{Unit: unit}
	for _, e := range reach[:min(len(reach), insightSuggestSteps)] {
		funnel.Steps = append(funnel.Steps, api.InsightStepRequest{Event: e.Event})
	}
	out.Funnel = &api.SavedInsightRequest{Key: "starter-funnel", Name: "Where do people drop out?", Kind: "funnel", Funnel: funnel}
	return out
}

func saveInsightSuggestion(ctx context.Context, client *Client, project, environment string, out *insightSuggestion) error {
	for _, req := range []*api.SavedInsightRequest{out.Funnel, out.Retention} {
		if req == nil {
			continue
		}
		_, err := client.SaveProjectInsight(ctx, project, environment, *req, false)
		var refused *api.APIError
		if errors.As(err, &refused) && refused.Problem.Code == api.CodeConflict {
			out.Kept = append(out.Kept, req.Key)
			continue
		}
		if err != nil {
			return fmt.Errorf("%s: %w", req.Key, err)
		}
		out.Saved = append(out.Saved, req.Key)
	}
	return nil
}

func printInsightSuggestion(ctx context.Context, client *Client, project, environment string, s insightSuggestion) int {
	scope := " --project " + project + insightEnvironmentArg(environment)
	if s.Funnel != nil {
		out, err := client.ProjectInsightFunnel(ctx, project, environment, *s.Funnel.Funnel)
		if err != nil {
			return printErr("Analytics query failed", err)
		}
		_, _ = fmt.Fprintf(osStdout, "%s\n", s.Funnel.Name)
		printInsightFunnel(out)
		steps := make([]string, 0, len(s.Funnel.Funnel.Steps))
		for _, step := range s.Funnel.Funnel.Steps {
			steps = append(steps, step.Event)
		}
		_, _ = fmt.Fprintf(osStdout, "  Steps run from the most to the least common event. Change the order: gregale insight funnel get %s --unit %s%s\n\n", strings.Join(steps, " "), s.Unit, scope)
	}
	if s.Retention != nil {
		out, err := client.ProjectInsightRetention(ctx, project, environment, *s.Retention.Retention)
		if err != nil {
			return printErr("Analytics query failed", err)
		}
		_, _ = fmt.Fprintf(osStdout, "%s\n", s.Retention.Name)
		printInsightRetention(out)
	}
	if s.Reason != "" {
		_, _ = fmt.Fprintf(osStdout, "\nNo funnel: %s.\n", s.Reason)
	}
	if s.NotMeasured > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nOnly the %d most recent events were compared; %d more were left out.\n", insightSuggestEvents, s.NotMeasured)
	}
	if len(s.Saved) > 0 {
		PrintOK(osStdout, "Saved %s", strings.Join(s.Saved, " and "))
	}
	for _, key := range s.Kept {
		_, _ = fmt.Fprintf(osStdout, "\nKept the saved %s as it was. To replace it, delete it and save again: gregale insight saved delete %s%s\n", key, key, scope)
	}
	switch {
	case len(s.Saved)+len(s.Kept) > 0:
	case s.Retention != nil:
		_, _ = fmt.Fprintf(osStdout, "\nKeep them: gregale insight suggest --save%s\n", scope)
	}
	return 0
}
