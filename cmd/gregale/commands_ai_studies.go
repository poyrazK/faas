// commands_ai_studies.go — `gregale ai studies` (ADR-20261217222500): compare
// two AI routes by what an app's tasks cost and how they end.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
)

const aiStudiesUsage = "usage: gregale ai studies list --app <slug>\n" +
	"       gregale ai studies create --app <slug> --task-type <name> --control <route-id> --candidate <route-id> " +
	"--min-completion <percent> --min-quality <percent> --max-p95-ms <ms> --deadline-minutes <n>\n" +
	"       gregale ai studies show <study-id> --app <slug>\n" +
	"       gregale ai studies start <study-id> <task-id> --app <slug>\n" +
	"       gregale ai studies outcome <study-id> <task-id> --app <slug> --status <completed|failed> [--quality <passed|failed>] [--event <uuid>]"

// aiStudyPositionals is how many positional arguments each verb takes.
var aiStudyPositionals = map[string]int{"list": 0, "create": 0, "show": 1, "start": 2, "outcome": 2}

// aiTaskConfigFlags are the settings a task study and a task canary share.
type aiTaskConfigFlags struct {
	taskType, control, candidate        *string
	minCompletion, minQuality, deadline *int
	maxP95                              *int64
}

func addAITaskConfigFlags(fs *flag.FlagSet) aiTaskConfigFlags {
	return aiTaskConfigFlags{
		taskType:      fs.String("task-type", "", "the one kind of task measured, such as support-reply"),
		control:       fs.String("control", "", "the AI route tasks use today"),
		candidate:     fs.String("candidate", "", "the AI route to compare with it"),
		minCompletion: fs.Int("min-completion", 0, "lowest acceptable share of tasks completed, 1 to 100 percent"),
		minQuality:    fs.Int("min-quality", 0, "lowest acceptable share of completed tasks that pass their quality check, 1 to 100 percent"),
		maxP95:        fs.Int64("max-p95-ms", 0, "highest acceptable p95 time to complete a task, in milliseconds"),
		deadline:      fs.Int("deadline-minutes", 0, "how long to wait for a task's outcome, 1 to 10080 minutes"),
	}
}

func (f aiTaskConfigFlags) config() aitasks.Config {
	return aitasks.Config{TaskType: *f.taskType, Control: *f.control, Candidate: *f.candidate, MinCompletion: *f.minCompletion,
		MinQuality: *f.minQuality, MaxP95MS: *f.maxP95, DeadlineMinutes: *f.deadline}
}

// aiPilotOut prints the response of a pilot AI API: the JSON as the API sent
// it with --json, otherwise text.
func aiPilotOut[T any](raw json.RawMessage, err error, failure string, text func(T)) int {
	if err != nil {
		return printErr(failure, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(raw))
	}
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		return printErr(failure, fmt.Errorf("decode the response: %w", err))
	}
	text(value)
	return 0
}

func cmdAIStudies(args []string) int {
	if len(args) == 0 {
		return printErr("Invalid ai studies arguments", errors.New(aiStudiesUsage))
	}
	verb := args[0]
	fs := newFlagSet("ai studies "+verb, flag.ContinueOnError)
	slug := fs.String("app", "", "the app whose tasks are measured (required)")
	config := addAITaskConfigFlags(fs)
	status := fs.String("status", "", "outcome: completed or failed")
	quality := fs.String("quality", "", "outcome: passed or failed, for a completed task")
	event := fs.String("event", "", "outcome: the event's UUID, so a retry is not a second report (default: a new one)")
	want, known := aiStudyPositionals[verb]
	if err := parseInterspersed(fs, args[1:]); err != nil || !known || *slug == "" || fs.NArg() != want {
		return printErr("Invalid ai studies arguments", errors.New(aiStudiesUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "list":
		raw, err := client.ListAITaskStudies(ctx, *slug)
		return aiPilotOut(raw, err, "Could not list task studies", printAITaskStudies)
	case "create":
		return cmdAIStudiesCreate(ctx, client, *slug, config.config())
	case "show":
		raw, err := client.GetAITaskReport(ctx, *slug, fs.Arg(0))
		return aiPilotOut(raw, err, "Could not read the task study", func(report aitasks.Report) {
			printAITaskStudy(report.Study)
			printAITaskReport(report)
		})
	case "start":
		raw, err := client.StartAITask(ctx, *slug, fs.Arg(0), fs.Arg(1))
		return aiPilotOut(raw, err, "Could not start the task", printAITaskAssignment)
	}
	return cmdAIStudiesOutcome(ctx, client, *slug, fs.Arg(0), fs.Arg(1), aitasks.Outcome{EventID: *event, Status: *status}, *quality)
}

func cmdAIStudiesCreate(ctx context.Context, client *api.Client, slug string, config aitasks.Config) int {
	if !config.Valid() {
		return printErr("Invalid task study", errors.New("--task-type is a lowercase name, --control and --candidate are two different route IDs, "+
			"--min-completion and --min-quality are 1 to 100, --deadline-minutes is 1 to 10080 and --max-p95-ms fits within the deadline"))
	}
	body, err := json.Marshal(config)
	if err != nil {
		return printErr("Could not create the task study", err)
	}
	raw, err := client.CreateAITaskStudy(ctx, slug, body)
	return aiPilotOut(raw, err, "Could not create the task study", func(study aitasks.Study) {
		printAITaskStudy(study)
		_, _ = fmt.Fprintf(osStdout, "Start each task with: gregale ai studies start %s <task-id> --app %s\n", study.ID, slug)
	})
}

// cmdAIStudiesOutcome reports how one task ended. A task's outcome is final;
// reporting the same event again changes nothing.
func cmdAIStudiesOutcome(ctx context.Context, client *api.Client, slug, study, task string, outcome aitasks.Outcome, quality string) int {
	switch quality {
	case "passed", "failed":
		passed := quality == "passed"
		outcome.Quality = &passed
	case "":
	default:
		return printErr("Invalid outcome", errors.New("--quality is passed or failed"))
	}
	if outcome.EventID == "" {
		outcome.EventID = uuid.NewString()
	}
	if !outcome.Valid() {
		return printErr("Invalid outcome", errors.New("--status completed needs --quality passed or failed; --status failed takes no --quality; --event is a UUID"))
	}
	body, err := json.Marshal(outcome)
	if err != nil {
		return printErr("Could not report the outcome", err)
	}
	if _, err := client.ReportAITaskOutcome(ctx, slug, study, task, body); err != nil {
		return printErr("Could not report the outcome", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(outcome))
	}
	_, _ = fmt.Fprintf(osStdout, "Task %s reported %s (event %s)\n", task, outcome.Status, outcome.EventID)
	return 0
}

func printAITaskStudies(list struct {
	Items []aitasks.Study `json:"items"`
}) {
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no task studies)")
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tTASK TYPE\tCONTROL\tCANDIDATE\tCREATED\tROUTES")
	for _, study := range list.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", study.ID, study.TaskType, study.Control, study.Candidate,
			study.Created.UTC().Format(time.RFC3339), aiStudyRoutes(study))
	}
	_ = tw.Flush()
}

// aiStudyRoutes says whether a study can still start tasks: it stops when
// either route changes after the study pinned it.
func aiStudyRoutes(study aitasks.Study) string {
	if study.RoutesCurrent {
		return "current"
	}
	return "changed"
}

func printAITaskStudy(study aitasks.Study) {
	_, _ = fmt.Fprintf(osStdout, "Study %s: %s, control route %s, candidate route %s (routes %s)\n", study.ID, study.TaskType,
		study.Control, study.Candidate, aiStudyRoutes(study))
	_, _ = fmt.Fprintf(osStdout, "  needs %d%% completed, %d%% quality passed, p95 within %d ms; outcomes awaited %d minutes\n",
		study.MinCompletion, study.MinQuality, study.MaxP95MS, study.DeadlineMinutes)
}

func printAITaskAssignment(a aitasks.Assignment) {
	_, _ = fmt.Fprintf(osStdout, "Task %s: %s arm, route %s\n  send its AI calls to that route with the header %s: %s\n",
		a.TaskID, a.Arm, a.Route, api.OutboundAITraceHeader, a.Trace)
}

// printAITaskReport prints both arms of a study or a task canary and the
// recommendation drawn from them.
func printAITaskReport(report aitasks.Report) {
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "  ARM\tTASKS\tCOMPLETED\tFAILED\tPENDING\tMISSING\tQUALITY\tP95\tCALLS\tAI SPEND\tPER COMPLETION")
	for _, arm := range []struct {
		name string
		m    aitasks.Metrics
	}{{"control", report.Control}, {"candidate", report.Candidate}} {
		quality, p95, each := "-", "-", "-"
		if arm.m.Quality != nil {
			quality = fmt.Sprintf("%.1f%%", *arm.m.Quality)
		}
		if arm.m.P95 != nil {
			p95 = fmt.Sprintf("%d ms", *arm.m.P95)
		}
		if arm.m.PerCompletion != nil {
			each = financialMoney(*arm.m.PerCompletion)
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%d\t%d (%.1f%%)\t%d\t%d\t%d\t%s\t%s\t%d\t%s\t%s\n", arm.name, arm.m.Tasks, arm.m.Completed, arm.m.Completion,
			arm.m.Failed, arm.m.Pending, arm.m.Missing, quality, p95, arm.m.Calls, financialMoney(arm.m.Spend), each)
	}
	_ = tw.Flush()
	rec := report.Recommendation
	_, _ = fmt.Fprintf(osStdout, "Recommendation: %s", rec.Action)
	if len(rec.Reasons) > 0 {
		_, _ = fmt.Fprintf(osStdout, " (%s)", strings.Join(rec.Reasons, ", "))
	}
	if rec.Savings != nil {
		_, _ = fmt.Fprintf(osStdout, "; estimated saving %s per completed task", financialMoney(*rec.Savings))
	}
	_, _ = fmt.Fprintln(osStdout)
}
