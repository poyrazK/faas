package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// Use the canonical envelope fields without the compatibility decoder, so the
// fixture decoder can catch misspelled attributes such as schema_version.
type eventTestEnvelope eventcontract.Envelope

type eventTestFixture struct {
	Name   string                      `json:"name"`
	Event  eventTestEnvelope           `json:"event"`
	Expect []eventcontract.MatchReason `json:"expect"`
}

type preparedEventTestFixture struct {
	Name   string
	Event  eventcontract.Envelope
	Expect []eventcontract.MatchReason
}

type eventTestCheck struct {
	Subscription int                       `json:"subscription"`
	Source       string                    `json:"source"`
	Type         string                    `json:"type"`
	Expected     eventcontract.MatchReason `json:"expected"`
	Actual       eventcontract.MatchReason `json:"actual"`
	Passed       bool                      `json:"passed"`
}

type eventTestResult struct {
	Name   string           `json:"name"`
	Checks []eventTestCheck `json:"checks"`
}

func cmdEventsTest(args []string) int {
	fs := newFlagSet("event test", flag.ContinueOnError)
	fixturesPath := fs.String("fixtures", "", "JSON file of event fixtures (required)")
	manifestPath := fs.String("manifest", "", "manifest path (defaults to the current directory's manifest)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *fixturesPath == "" {
		return printErr("Missing event fixtures", errors.New("--fixtures is required"))
	}

	subscriptions, err := loadEventTestSubscriptions(*manifestPath)
	if err != nil {
		return printErr("Invalid event test manifest", err)
	}
	fixtures, err := loadEventTestFixtures(*fixturesPath, len(subscriptions))
	if err != nil {
		return printErr("Invalid event fixtures", err)
	}
	results, failed, err := evaluateEventTests(fixtures, subscriptions)
	if err != nil {
		return printErr("Invalid event fixtures", fmt.Errorf("%s: %w", *fixturesPath, err))
	}
	if jsonOutput {
		if err := writeJSON(struct {
			Fixtures []eventTestResult `json:"fixtures"`
			Passed   bool              `json:"passed"`
		}{Fixtures: results, Passed: failed == 0}); err != nil {
			return printErr("Write event test results", err)
		}
	} else {
		for _, result := range results {
			for _, check := range result.Checks {
				status := "PASS"
				if !check.Passed {
					status = "FAIL"
				}
				_, _ = fmt.Fprintf(osStdout, "%s %q subscription #%d (%s / %s): expected %s, got %s\n",
					status, result.Name, check.Subscription, check.Source, check.Type, check.Expected, check.Actual)
			}
		}
		_, _ = fmt.Fprintf(osStdout, "%d fixtures, %d checks, %d failed\n", len(results), len(fixtures)*len(subscriptions), failed)
	}
	if failed > 0 {
		return 1
	}
	return 0
}

func loadEventTestSubscriptions(path string) ([]eventcontract.Subscription, error) {
	var manifest *gregalemanifest.Manifest
	if path == "" {
		loaded, found, err := gregalemanifest.Load(".")
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errors.New("no gregale.yaml, gregale.yml or gregale.toml in the current directory. Use --manifest to select a file")
		}
		manifest = loaded
	} else {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		parse := gregalemanifest.ParseBytes
		if filepath.Ext(path) == ".toml" {
			parse = gregalemanifest.ParseTOMLBytes
		}
		manifest, err = parse(data)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	if manifest == nil || len(manifest.EventTriggers) == 0 {
		return nil, errors.New("manifest must declare at least one event subscription")
	}

	subscriptions := make([]eventcontract.Subscription, 0, len(manifest.EventTriggers))
	app := ""
	for i, trigger := range manifest.EventTriggers {
		if trigger.App != "" {
			if app != "" && app != trigger.App {
				return nil, fmt.Errorf("event tests require subscriptions for one app, found %q and %q", app, trigger.App)
			}
			app = trigger.App
		}
		spec, err := trigger.SubscriptionSpec()
		if err != nil {
			return nil, fmt.Errorf("subscription #%d (%s / %s): %w", i+1, trigger.Source, trigger.Type, err)
		}
		subscriptions = append(subscriptions, eventTestSubscription(spec))
	}
	return subscriptions, nil
}

func eventTestSubscription(spec api.EventSubscriptionSpec) eventcontract.Subscription {
	return eventcontract.Subscription{Source: spec.Source, Type: spec.Type, Filter: spec.Filter, SchemaVersions: spec.SchemaVersions}
}

func loadEventTestFixtures(path string, subscriptionCount int) ([]preparedEventTestFixture, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var fixtures []eventTestFixture
	if err := decoder.Decode(&fixtures); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%s: expected one JSON array of fixtures", path)
	}
	if len(fixtures) == 0 {
		return nil, fmt.Errorf("%s: expected at least one fixture", path)
	}
	prepared, err := prepareEventTestFixtures(fixtures, subscriptionCount)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return prepared, nil
}

func prepareEventTestFixtures(fixtures []eventTestFixture, subscriptionCount int) ([]preparedEventTestFixture, error) {
	const defaultAccountID = "00000000-0000-0000-0000-000000000001"
	prepared := make([]preparedEventTestFixture, 0, len(fixtures))
	names := make(map[string]struct{}, len(fixtures))
	for i, fixture := range fixtures {
		name := strings.TrimSpace(fixture.Name)
		if name == "" {
			return nil, fmt.Errorf("fixture #%d requires a name", i+1)
		}
		if _, exists := names[name]; exists {
			return nil, fmt.Errorf("duplicate fixture name %q", name)
		}
		names[name] = struct{}{}
		if fixture.Expect == nil {
			return nil, fmt.Errorf("fixture %q requires an expect array", name)
		}
		if len(fixture.Expect) != subscriptionCount {
			return nil, fmt.Errorf("fixture %q requires one expectation per subscription in manifest order (want %d, got %d)", name, subscriptionCount, len(fixture.Expect))
		}
		event := eventcontract.Envelope(fixture.Event)
		accountID := strings.TrimSpace(event.AccountID)
		if accountID == "" {
			accountID = defaultAccountID
		}
		event, err := event.Normalize(accountID, time.Unix(0, 0).UTC())
		if err != nil {
			return nil, fmt.Errorf("fixture %q: %w", name, err)
		}
		for j, expected := range fixture.Expect {
			switch expected {
			case eventcontract.MatchReasonWouldDeliver, eventcontract.MatchReasonPatternMismatch,
				eventcontract.MatchReasonFilterMismatch, eventcontract.MatchReasonSchemaVersionMismatch:
			default:
				return nil, fmt.Errorf("fixture %q, subscription #%d: unknown expected outcome %q", name, j+1, expected)
			}
		}
		prepared = append(prepared, preparedEventTestFixture{Name: name, Event: event, Expect: fixture.Expect})
	}
	return prepared, nil
}

func evaluateEventTests(fixtures []preparedEventTestFixture, subscriptions []eventcontract.Subscription) ([]eventTestResult, int, error) {
	results := make([]eventTestResult, 0, len(fixtures))
	failed := 0
	for _, fixture := range fixtures {
		result := eventTestResult{Name: fixture.Name, Checks: make([]eventTestCheck, 0, len(subscriptions))}
		for j, subscription := range subscriptions {
			expected := fixture.Expect[j]
			subscription.AccountID = fixture.Event.AccountID
			actual, err := subscription.ExplainMatch(fixture.Event)
			if err != nil {
				return nil, 0, fmt.Errorf("fixture %q, subscription #%d: %w", fixture.Name, j+1, err)
			}
			if actual != expected {
				failed++
			}
			result.Checks = append(result.Checks, eventTestCheck{
				Subscription: j + 1, Source: subscription.Source, Type: subscription.Type,
				Expected: expected, Actual: actual, Passed: actual == expected,
			})
		}
		results = append(results, result)
	}
	return results, failed, nil
}
