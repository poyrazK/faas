package main

// ADR-20270101160000: an agent that uses pull request previews.

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	previewTesterUsage = "usage: gregale preview tester [--app <slug>] [--integration <id> --model <model> [--task <text>]... [--automatic off|pull-request|push] [--max-steps <n>] [--login <name>=<group>/<key>[:totp]]... | --off]"
	previewTestUsage   = "usage: gregale preview test [--app <slug>] --pr <number> [--task <text>]... [--no-wait] | list [--pr <number>] | get <id> [--save <folder>] | cancel <id>"
)

// cmdPreviewTester shows or changes how an app's previews are tested.
func cmdPreviewTester(args []string) int {
	fs := newFlagSet("preview tester", flag.ContinueOnError)
	var tasks, logins repeatedFlag
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	integration := fs.String("integration", "", "your AI integration's id")
	model := fs.String("model", "", "model the agent uses")
	fs.Var(&tasks, "task", "what a customer does in the app (repeatable)")
	automatic := fs.String("automatic", "", "test by itself: off, pull-request or push")
	maxSteps := fs.Int("max-steps", 0, "most steps the agent may take")
	fs.Var(&logins, "login", "a login the agent may use, as NAME=GROUP/KEY[:totp] (repeatable)")
	off := fs.Bool("off", false, "turn the tester off")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	change := *integration != "" || *model != "" || len(tasks) > 0 || *automatic != "" || *maxSteps != 0 || len(logins) > 0
	if fs.NArg() != 0 || *off && change || change && (*integration == "" || *model == "") {
		PrintUsage(osStderr, previewTesterUsage, "preview")
		return 1
	}
	slug, ok := approvalsApp(*app, previewTesterUsage)
	if !ok {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch {
	case *off:
		if err := client.DeletePreviewTester(ctx, slug); err != nil {
			return printErr("Could not turn the preview tester off", err)
		}
	case change:
		req := api.SetPreviewTesterRequest{IntegrationID: *integration, Model: *model, Tasks: tasks, Automatic: strings.ReplaceAll(*automatic, "-", "_"), MaxSteps: *maxSteps}
		if req.Logins, err = previewTesterLogins(logins); err != nil {
			return printErr("Could not read --login", err)
		}
		if _, err := client.SetPreviewTester(ctx, slug, req); err != nil {
			return printErr("Could not save the preview tester", err)
		}
	}
	tester, err := client.GetPreviewTester(ctx, slug)
	if err != nil {
		return printErr("Could not read the preview tester", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(tester))
	}
	printPreviewTester(tester)
	return 0
}

func previewTesterLogins(in []string) ([]api.PreviewTesterLogin, error) {
	out := make([]api.PreviewTesterLogin, 0, len(in))
	for _, raw := range in {
		spec, totp := strings.CutSuffix(raw, ":totp")
		name, ref, ok := strings.Cut(spec, "=")
		group, key, ok2 := strings.Cut(ref, "/")
		if !ok || !ok2 || name == "" || group == "" || key == "" {
			return nil, fmt.Errorf("%q: want NAME=GROUP/KEY[:totp], where GROUP/KEY is a secret", raw)
		}
		out = append(out, api.PreviewTesterLogin{Name: name, Secret: api.SandboxCredentialSecret{Group: group, Key: key}, TOTP: totp})
	}
	return out, nil
}

func printPreviewTester(t api.PreviewTester) {
	if !t.Enabled {
		_, _ = fmt.Fprintf(osStdout, "%s: previews are not tested. Turn it on with `gregale preview tester --app %s --integration <id> --model <model>`.\n", t.App, t.App)
		return
	}
	when := map[string]string{
		api.PreviewTesterOff:         "Tests start only when you ask: `gregale preview test --app " + t.App + " --pr <number>`.",
		api.PreviewTesterPullRequest: "Each pull request is tested once, when its preview is ready.",
		api.PreviewTesterPush:        "Each pull request is tested again after every push.",
	}[t.Automatic]
	_, _ = fmt.Fprintf(osStdout, "%s: an agent with %s tests previews, in at most %d steps.\n%s\n", t.App, terminalSafe(t.Model), t.MaxSteps, when)
	if len(t.Tasks) == 0 {
		_, _ = fmt.Fprintln(osStdout, "It has no tasks, so it explores what the pull request changed.")
	}
	for i, task := range t.Tasks {
		_, _ = fmt.Fprintf(osStdout, "%d. %s\n", i+1, terminalSafe(task))
	}
	for _, l := range t.Logins {
		_, _ = fmt.Fprintf(osStdout, "Login %s: %s/%s\n", terminalSafe(l.Name), terminalSafe(l.Secret.Group), terminalSafe(l.Secret.Key))
	}
}

// cmdPreviewTest starts, lists, shows or cancels tests of previews.
func cmdPreviewTest(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "list":
			return cmdPreviewTestList(args[1:])
		case "show", "get":
			return cmdPreviewTestShow(args[1:])
		case "cancel":
			return cmdPreviewTestCancel(args[1:])
		}
	}
	fs := newFlagSet("preview test", flag.ContinueOnError)
	var tasks repeatedFlag
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pr := fs.Int("pr", 0, "pull request number")
	fs.Var(&tasks, "task", "what to do instead of the tester's tasks (repeatable)")
	noWait := fs.Bool("no-wait", false, "do not wait for the result")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *pr < 1 {
		PrintUsage(osStderr, previewTestUsage, "preview")
		return 1
	}
	client, slug, ok := previewTestClient(*app)
	if !ok {
		return 1
	}
	ctx := context.Background()
	t, err := client.CreatePreviewTest(ctx, slug, api.CreatePreviewTestRequest{PullRequest: *pr, Tasks: tasks})
	if err != nil {
		return printErr("Could not start the test", err)
	}
	if !*noWait {
		_, _ = fmt.Fprintf(osStderr, "An agent tests the preview of pull request #%d. You can stop waiting; the test goes on.\n", *pr)
		if t, err = waitPreviewTest(ctx, client, slug, t); err != nil {
			return printErr("Could not read the test", err)
		}
	}
	return previewTestResult(t)
}

func previewTestClient(app string) (*api.Client, string, bool) {
	slug, ok := approvalsApp(app, previewTestUsage)
	if !ok {
		return nil, "", false
	}
	client, err := authedClient()
	if err != nil {
		printErr("Not logged in", err)
		return nil, "", false
	}
	return client, slug, true
}

func waitPreviewTest(ctx context.Context, client *api.Client, app string, t api.PreviewTest) (api.PreviewTest, error) {
	for failures := 0; !api.PreviewTestEnded(t.State); {
		time.Sleep(previewTestPoll)
		next, err := client.GetPreviewTest(ctx, app, t.ID)
		if err != nil {
			// The test takes minutes; one bad answer does not end the wait.
			if failures++; failures >= 5 {
				return t, err
			}
			continue
		}
		failures, t = 0, next
	}
	return t, nil
}

// previewTestPoll is how often a waiting command looks; tests shorten it.
var previewTestPoll = 5 * time.Second

// previewTestResult prints t and is 1 when it found problems or failed, so a
// script can stop on it.
func previewTestResult(t api.PreviewTest) int {
	code := 0
	if t.State == api.PreviewTestProblems || t.State == api.PreviewTestFailed {
		code = 1
	}
	if jsonOutput {
		return max(jsonOut(writeJSON(t)), code)
	}
	printPreviewTest(t)
	return code
}

func cmdPreviewTestList(args []string) int {
	fs := newFlagSet("preview test list", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	pr := fs.Int("pr", 0, "only this pull request")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *pr < 0 {
		PrintUsage(osStderr, previewTestUsage, "preview")
		return 1
	}
	client, slug, ok := previewTestClient(*app)
	if !ok {
		return 1
	}
	list, err := client.ListPreviewTests(context.Background(), slug, *pr)
	if err != nil {
		return printErr("Could not list the tests", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Tests) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No tests yet. Start one with `gregale preview test --app "+slug+" --pr <number>`.")
		return 0
	}
	w := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "ID\tPULL REQUEST\tRESULT\tPROBLEMS\tCREATED")
	for _, t := range list.Tests {
		_, _ = fmt.Fprintf(w, "%s\t#%d\t%s\t%d\t%s\n", t.ID, t.PullRequest, t.State, len(t.Report.Problems), t.CreatedAt.UTC().Format("2006-01-02 15:04"))
	}
	_ = w.Flush()
	return 0
}

func cmdPreviewTestShow(args []string) int {
	fs := newFlagSet("preview test show", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	save := fs.String("save", "", "folder to save the screenshots in")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, previewTestUsage, "preview")
		return 1
	}
	client, slug, ok := previewTestClient(*app)
	if !ok {
		return 1
	}
	ctx := context.Background()
	t, err := client.GetPreviewTest(ctx, slug, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the test", err)
	}
	if *save != "" {
		if err := savePreviewTestPictures(ctx, client, t, *save); err != nil {
			return printErr("Could not save the screenshots", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(t))
	}
	printPreviewTest(t)
	return 0
}

// savePreviewTestPictures writes each problem's screenshot as
// problem-<number>.jpg.
func savePreviewTestPictures(ctx context.Context, client *api.Client, t api.PreviewTest, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	saved := 0
	for i, p := range t.Report.Problems {
		if p.Picture == 0 {
			continue
		}
		raw, err := client.GetPreviewTestPicture(ctx, t.App, t.ID, p.Picture)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "problem-"+strconv.Itoa(i+1)+".jpg"), raw, 0o644); err != nil {
			return err
		}
		saved++
	}
	_, _ = fmt.Fprintf(osStderr, "Saved %d screenshots in %s\n", saved, dir)
	return nil
}

func cmdPreviewTestCancel(args []string) int {
	fs := newFlagSet("preview test cancel", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to linked project app)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(osStderr, previewTestUsage, "preview")
		return 1
	}
	client, slug, ok := previewTestClient(*app)
	if !ok {
		return 1
	}
	t, err := client.CancelPreviewTest(context.Background(), slug, fs.Arg(0))
	if err != nil {
		return printErr("Could not cancel the test", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(t))
	}
	printPreviewTest(t)
	return 0
}

func printPreviewTest(t api.PreviewTest) {
	summary := map[string]string{
		api.PreviewTestQueued:    "waits to start.",
		api.PreviewTestRunning:   "runs now.",
		api.PreviewTestPassed:    "found nothing broken.",
		api.PreviewTestProblems:  "found problems.",
		api.PreviewTestFailed:    "could not finish.",
		api.PreviewTestCancelled: "was cancelled.",
	}[t.State]
	_, _ = fmt.Fprintf(osStdout, "%s #%d: test %s %s\n", t.App, t.PullRequest, t.ID, summary)
	for _, text := range []string{t.Detail, t.Report.Summary} {
		if text != "" {
			_, _ = fmt.Fprintln(osStdout, terminalSafe(text))
		}
	}
	for i, p := range t.Report.Problems {
		_, _ = fmt.Fprintf(osStdout, "\n%d. %s (%s)\n", i+1, terminalSafe(p.Title), p.Severity)
		for _, row := range [][2]string{{"Page", p.Page}, {"Steps", strings.Join(p.Steps, "; ")}, {"Expected", p.Expected}, {"Happened", p.Actual}} {
			if row[1] != "" {
				_, _ = fmt.Fprintf(osStdout, "   %s: %s\n", row[0], terminalSafe(row[1]))
			}
		}
	}
	printPreviewTestTasks(t)
	if t.CommentURL != "" {
		_, _ = fmt.Fprintf(osStdout, "\nOn the pull request: %s\n", terminalSafe(t.CommentURL))
	}
}

func printPreviewTestTasks(t api.PreviewTest) {
	if len(t.Report.Tasks) > 0 {
		_, _ = fmt.Fprintln(osStdout)
		w := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "TASK\tRESULT\tNOTE")
		for _, task := range t.Report.Tasks {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%s\n", terminalSafe(task.Task), strings.ReplaceAll(task.Result, "_", " "), cmp.Or(terminalSafe(task.Note), "-"))
		}
		_ = w.Flush()
	}
	for _, e := range t.Report.ServerErrors {
		_, _ = fmt.Fprintf(osStdout, "%s answered 5xx %d times\n", terminalSafe(e.Route), e.Errors)
	}
}
