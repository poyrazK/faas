package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploydiff"
	"github.com/onebox-faas/faas/pkg/eventcontract"
)

type deployEventRoutingPreview struct {
	Fixtures []deployEventFixtureResult `json:"fixtures"`
	Failed   int                        `json:"failed"`
	Passed   bool                       `json:"passed"`
}

type deployEventFixtureResult struct {
	Name   string                    `json:"name"`
	Groups []deployEventRoutingGroup `json:"groups"`
}

// A source/type pair can have several subscriptions, with no stable ID
// shared between the active subscriptions and the manifest declarations.
type deployEventRoutingGroup struct {
	Source          string                    `json:"source"`
	Type            string                    `json:"type"`
	Active          []activeEventRoutingCheck `json:"active"`
	Proposed        []eventTestCheck          `json:"proposed"`
	ActiveMatches   int                       `json:"active_matches"`
	ProposedMatches int                       `json:"proposed_matches"`
}

type activeEventRoutingCheck struct {
	SubscriptionID string                    `json:"subscription_id"`
	Actual         eventcontract.MatchReason `json:"actual"`
}

func listActiveDeployEventSubscriptions(ctx context.Context, client *api.Client, slug string) ([]api.EventSubscriptionResponse, error) {
	list, err := client.ListEventSubscriptions(ctx, slug)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(list.Subscriptions, func(sub api.EventSubscriptionResponse) bool { return !sub.Enabled }), nil
}

func compareDeployEventFixtures(fixtures []preparedEventTestFixture, active []api.EventSubscriptionResponse, proposed *[]api.EventSubscriptionSpec) (*deployEventRoutingPreview, error) {
	if fixtures == nil {
		return nil, nil
	}
	subscriptions := make([]eventcontract.Subscription, 0, len(*proposed))
	for _, spec := range *proposed {
		subscriptions = append(subscriptions, eventTestSubscription(spec))
	}
	results, failed, err := evaluateEventTests(fixtures, subscriptions)
	if err != nil {
		return nil, err
	}
	report := &deployEventRoutingPreview{
		Passed: failed == 0, Failed: failed,
		Fixtures: make([]deployEventFixtureResult, 0, len(fixtures)),
	}
	for i, fixture := range fixtures {
		groups, err := compareDeployEventFixture(fixture, active, results[i].Checks)
		if err != nil {
			return nil, err
		}
		report.Fixtures = append(report.Fixtures, deployEventFixtureResult{Name: fixture.Name, Groups: groups})
	}
	return report, nil
}

func compareDeployEventFixture(fixture preparedEventTestFixture, active []api.EventSubscriptionResponse, proposed []eventTestCheck) ([]deployEventRoutingGroup, error) {
	type pattern struct{ source, typ string }
	byPattern := make(map[pattern]*deployEventRoutingGroup)
	groupFor := func(source, typ string) *deployEventRoutingGroup {
		key := pattern{source, typ}
		group := byPattern[key]
		if group == nil {
			group = &deployEventRoutingGroup{Source: source, Type: typ, Active: []activeEventRoutingCheck{}, Proposed: []eventTestCheck{}}
			byPattern[key] = group
		}
		return group
	}
	for _, sub := range active {
		matcher := eventTestSubscription(deploydiff.EventSubscriptionSpecFromResponse(sub))
		matcher.AccountID = fixture.Event.AccountID
		actual, err := matcher.ExplainMatch(fixture.Event)
		if err != nil {
			return nil, fmt.Errorf("fixture %q, active subscription %s: %w", fixture.Name, sub.ID, err)
		}
		group := groupFor(sub.Source, sub.Type)
		group.Active = append(group.Active, activeEventRoutingCheck{SubscriptionID: sub.ID, Actual: actual})
		if actual == eventcontract.MatchReasonWouldDeliver {
			group.ActiveMatches++
		}
	}
	for _, check := range proposed {
		group := groupFor(check.Source, check.Type)
		group.Proposed = append(group.Proposed, check)
		if check.Actual == eventcontract.MatchReasonWouldDeliver {
			group.ProposedMatches++
		}
	}
	groups := make([]deployEventRoutingGroup, 0, len(byPattern))
	for _, group := range byPattern {
		groups = append(groups, *group)
	}
	slices.SortFunc(groups, func(a, b deployEventRoutingGroup) int {
		return cmp.Or(cmp.Compare(a.Source, b.Source), cmp.Compare(a.Type, b.Type))
	})
	return groups, nil
}

func renderDeployEventRouting(w io.Writer, report *deployEventRoutingPreview) {
	if report == nil {
		return
	}
	_, _ = fmt.Fprintln(w, "Event routing fixtures (active → proposed)")
	for _, fixture := range report.Fixtures {
		_, _ = fmt.Fprintf(w, "  %q\n", fixture.Name)
		if len(fixture.Groups) == 0 {
			_, _ = fmt.Fprintln(w, "    No subscriptions")
		}
		for _, group := range fixture.Groups {
			_, _ = fmt.Fprintf(w, "    %s / %s (%d → %d matches)\n", group.Source, group.Type, group.ActiveMatches, group.ProposedMatches)
			for _, check := range group.Active {
				_, _ = fmt.Fprintf(w, "      Active %s %s\n", check.SubscriptionID, check.Actual)
			}
			for _, check := range group.Proposed {
				_, _ = fmt.Fprintf(w, "      Proposed #%d %s", check.Subscription, check.Actual)
				if !check.Passed {
					_, _ = fmt.Fprintf(w, " (expected %s)", check.Expected)
				}
				_, _ = fmt.Fprintln(w)
			}
		}
	}
}
