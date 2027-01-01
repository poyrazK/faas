package main

// `gregale agent checks` (dispatched as `web-agents tests`; ADR-20261223163000
// decision 16): ask the agent your own questions with changed settings before
// visitors get them.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	webAgentTestsUsage    = "usage: gregale agent checks <list|create|delete|run|get> [args]"
	webAgentTestsAddUsage = "usage: gregale agent checks create <question> [--expect TEXT] [--app NAME|--path DIR], or gregale agent checks create --missed"
	webAgentTestsRunUsage = "usage: gregale agent checks run [--name TEXT] [--greeting TEXT] [--color #RRGGBB] [--instructions TEXT|--instructions-file PATH] " +
		"[--model NAME] [--site ORIGIN]... [--answers-file PATH] [--clear SETTING]... [--publish] [--no-wait] [--app NAME|--path DIR]"
)

// webAgentTestPoll is how often a run is looked at.
var webAgentTestPoll = 2 * time.Second

func cmdWebAgentTests(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, webAgentTestsUsage, "web-agents")
		return 1
	}
	run := map[string]func([]string) int{"list": cmdWebAgentTestsList, "add": cmdWebAgentTestsAdd, "remove": cmdWebAgentTestsRemove,
		"run": cmdWebAgentTestsRun, "get": cmdWebAgentTestsGet}[args[0]]
	if run == nil {
		parent, _ := lookupCliCommand("web-agents")
		return printUnknownSubcommand(os.Stderr, "web-agents tests", parent, args[0])
	}
	return run(args[1:])
}

func cmdWebAgentTestsList(args []string) int {
	fs := newFlagSet("web-agents tests list", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent checks list arguments", errors.New("usage: gregale agent checks list [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot list the tests", err)
	}
	tests, err := webAgentTests(context.Background(), client, slug)
	if err != nil {
		return printErr("Could not read the tests", err)
	}
	return showWebAgentTests(tests, "")
}

// webAgentTests reads the agent's tests. One that has no settings yet has none.
func webAgentTests(ctx context.Context, client *api.Client, slug string) (api.WebAgentTestList, error) {
	tests, err := client.GetWebAgentTests(ctx, slug)
	if isNotFound(err) {
		return api.WebAgentTestList{Items: []api.WebAgentTest{}}, nil
	}
	return tests, err
}

func showWebAgentTests(tests api.WebAgentTestList, done string) int {
	if jsonOutput {
		return jsonOut(writeJSON(tests))
	}
	if done != "" {
		PrintOK(osStdout, "%s", done)
	}
	if len(tests.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, `No tests yet. Add one: gregale agent checks create "Do you ship abroad?" --expect "Yes, to all of Europe"`)
	}
	for i, test := range tests.Items {
		_, _ = fmt.Fprintf(osStdout, "%2d. %s\n", i+1, webAgentLine(test.Question, 200))
		if test.Expect != "" {
			_, _ = fmt.Fprintf(osStdout, "    expects: %s\n", webAgentLine(test.Expect, 200))
		}
	}
	return 0
}

func cmdWebAgentTestsAdd(args []string) int {
	fs := newFlagSet("web-agents tests add", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	expect := fs.String("expect", "", "what a good answer says")
	missed := fs.Bool("missed", false, "add what visitors asked and the agent could not answer")
	if err := parseInterspersed(fs, args); err != nil || *missed == (fs.NArg() == 1) || fs.NArg() > 1 || *missed && *expect != "" {
		return printErr("Invalid agent checks create arguments", errors.New(webAgentTestsAddUsage))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot add a test", err)
	}
	ctx := context.Background()
	add := []api.WebAgentTest{{Question: fs.Arg(0), Expect: *expect}}
	if *missed {
		if add, err = missedWebAgentTests(ctx, client, slug); err != nil {
			return printErr("Could not read what visitors asked", err)
		}
	}
	tests, err := webAgentTests(ctx, client, slug)
	if err != nil {
		return printErr("Could not read the tests", err)
	}
	added, left := addWebAgentTests(&tests, add, !*missed)
	if added > 0 {
		if tests, err = client.SetWebAgentTests(ctx, slug, tests); err != nil {
			return printErr("Could not add the test", err)
		}
	}
	done := fmt.Sprintf("Added %d", added)
	if left > 0 {
		done += fmt.Sprintf("; %d more did not fit, an agent has at most %d", left, api.WebAgentTestsMax)
	}
	return showWebAgentTests(tests, done)
}

// addWebAgentTests adds the tests that are not there yet. A question given by
// hand again replaces what was expected. left counts those without room.
func addWebAgentTests(tests *api.WebAgentTestList, add []api.WebAgentTest, replace bool) (added, left int) {
	for _, test := range add {
		test.Question = strings.TrimSpace(test.Question)
		at := slices.IndexFunc(tests.Items, func(have api.WebAgentTest) bool { return strings.EqualFold(have.Question, test.Question) })
		switch {
		case at >= 0 && replace:
			tests.Items[at] = test
			added++
		case at >= 0:
		case len(tests.Items) >= api.WebAgentTestsMax && !replace:
			left++
		default: // the server refuses one too many with its limit
			tests.Items = append(tests.Items, test)
			added++
		}
	}
	return added, left
}

// missedWebAgentTests are the newest questions the agent could not answer.
func missedWebAgentTests(ctx context.Context, client *api.Client, slug string) ([]api.WebAgentTest, error) {
	c := &webAgentConnect{client: client, slug: slug}
	questions, _, err := c.readQuestions(ctx, false, webAgentQuestionDays, 50)
	if err != nil {
		return nil, err
	}
	var out []api.WebAgentTest
	for _, q := range questions {
		for _, question := range q.Unanswered {
			out = append(out, api.WebAgentTest{Question: question})
		}
	}
	return out, nil
}

func cmdWebAgentTestsRemove(args []string) int {
	fs := newFlagSet("web-agents tests remove", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	err := parseInterspersed(fs, args)
	number, numErr := strconv.Atoi(fs.Arg(0))
	if err != nil || fs.NArg() != 1 || numErr != nil || number < 1 {
		return printErr("Invalid agent checks delete arguments", errors.New("usage: gregale agent checks delete <number> [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot remove the test", err)
	}
	ctx := context.Background()
	tests, err := webAgentTests(ctx, client, slug)
	if err != nil {
		return printErr("Could not read the tests", err)
	}
	if number > len(tests.Items) {
		return printErr("No such test", fmt.Errorf("%s has %d tests; see gregale agent checks list", slug, len(tests.Items)))
	}
	question := webAgentLine(tests.Items[number-1].Question, 80)
	tests.Items = slices.Delete(tests.Items, number-1, number)
	if tests, err = client.SetWebAgentTests(ctx, slug, tests); err != nil {
		return printErr("Could not remove the test", err)
	}
	return showWebAgentTests(tests, "Removed: "+question)
}

func cmdWebAgentTestsRun(args []string) int {
	fs := newFlagSet("web-agents tests run", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	f := newWebAgentSetFlags(fs)
	publish := fs.Bool("publish", false, "give visitors the settings when every test passes")
	noWait := fs.Bool("no-wait", false, "print the run without waiting for results")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent checks run arguments", errors.New(webAgentTestsRunUsage))
	}
	change, err := f.change(fs)
	if errors.Is(err, errNoWebAgentSetting) {
		if err = nil; *publish {
			err = errors.New("--publish needs a setting to change; without one the tests ask the agent as visitors get it")
		}
	}
	if err != nil {
		return printErr("Invalid agent checks run arguments", err)
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot run the tests", err)
	}
	ctx := context.Background()
	run, err := client.StartWebAgentTest(ctx, slug, api.StartWebAgentTestRequest{Settings: change, Publish: *publish})
	if err != nil {
		return printErr("Could not start the tests", err)
	}
	if *noWait {
		return showWebAgentTestRun(run)
	}
	if !jsonOutput {
		_, _ = fmt.Fprintf(os.Stderr, "Asking %d questions…\n", len(run.Results))
	}
	return waitWebAgentTestRun(ctx, client, slug, run)
}

func waitWebAgentTestRun(ctx context.Context, client *api.Client, slug string, run api.WebAgentTestRun) int {
	id := run.ID
	for misses := 0; run.FinishedAt == nil; {
		time.Sleep(webAgentTestPoll)
		latest, err := client.GetWebAgentTestRun(ctx, slug, id)
		if err != nil {
			if misses++; misses == 5 {
				return printErr("Could not follow the tests", fmt.Errorf("they go on; see gregale agent checks get %s --app %s: %w", id, slug, err))
			}
			continue
		}
		run, misses = latest, 0
	}
	return showWebAgentTestRun(run)
}

func cmdWebAgentTestsGet(args []string) int {
	fs := newFlagSet("web-agents tests get", flag.ContinueOnError)
	target := webAgentTargetFlags(fs)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() > 1 {
		return printErr("Invalid agent checks get arguments", errors.New("usage: gregale agent checks get [<run>] [--app NAME|--path DIR]"))
	}
	slug, client, err := target.client()
	if err != nil {
		return printErr("Cannot show the run", err)
	}
	ctx, id := context.Background(), fs.Arg(0)
	if id == "" {
		runs, err := client.ListWebAgentTestRuns(ctx, slug)
		if err != nil {
			return printErr("Could not read the runs", err)
		}
		if len(runs.Items) == 0 {
			return printErr("No runs yet", errors.New("start one with gregale agent checks run"))
		}
		id = runs.Items[0].ID
	}
	run, err := client.GetWebAgentTestRun(ctx, slug, id)
	if err != nil {
		return printErr("Could not read the run", err)
	}
	return showWebAgentTestRun(run)
}

// showWebAgentTestRun prints a run. A finished one that did not pass exits 1.
func showWebAgentTestRun(run api.WebAgentTestRun) int {
	code := 0
	if run.FinishedAt != nil && run.State != api.WebAgentTestPassed {
		code = 1
	}
	if jsonOutput {
		if failed := jsonOut(writeJSON(run)); failed != 0 {
			return failed
		}
		return code
	}
	printWebAgentTestRun(osStdout, run)
	return code
}

func printWebAgentTestRun(out io.Writer, run api.WebAgentTestRun) {
	passed := 0
	for _, r := range run.Results {
		mark := map[string]string{"": "…    ", api.WebAgentTestPassed: "pass ", api.WebAgentTestFailed: "FAIL ", api.WebAgentTestError: "ERROR"}[r.State]
		_, _ = fmt.Fprintf(out, "%s %s\n", mark, webAgentLine(r.Question, 200))
		if r.State == api.WebAgentTestPassed {
			passed++
			continue
		}
		for _, line := range []struct{ name, text string }{{"expects", r.Expect}, {"answer", r.Answer}, {"why", r.Reason}} {
			if r.State != "" && line.text != "" {
				_, _ = fmt.Fprintf(out, "      %s: %s\n", line.name, webAgentLine(line.text, 600))
			}
		}
	}
	_, _ = fmt.Fprintf(out, "\n%d of %d passed.", passed, len(run.Results))
	switch {
	case run.PublishedRevision != 0:
		_, _ = fmt.Fprintf(out, " Visitors get these settings within seconds (revision %d).\n", run.PublishedRevision)
	case run.FinishedAt == nil:
		_, _ = fmt.Fprintf(out, " The run is not finished; see it again with gregale agent checks get %s\n", run.ID)
	case run.Publish:
		_, _ = fmt.Fprintln(out, " The settings were not published; visitors get what they got before.")
	default:
		_, _ = fmt.Fprintln(out)
	}
	if run.Detail != "" {
		_, _ = fmt.Fprintln(out, webAgentLine(run.Detail, 600))
	}
}
