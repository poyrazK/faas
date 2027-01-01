package main

// ADR-20261225073835 slice 1: `gregale agent mission start, join, invite,
// task …`. Missions started without a hosted agent, and tasks that people,
// scripts and any coding agent claim and settle.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	missionTasksUsage = "usage: gregale agent mission start --title TEXT --budget USD | finish <mission-id> | participants <mission-id> | join <mission-id> --as NAME | invite <mission-id> --key KEY-ID|--app SLUG | worker create <mission-id> --agent NAME [--label KEY=VALUE] [--max N] | revoke <mission-id> <name> | watch <mission-id> | feed <mission-id> [--after CURSOR] [--wait SECONDS] | task <verb>"
	missionTaskUsage  = "usage: gregale agent mission task create|list|get|claim|renew|comment|block|answer|complete|fail|release|reopen|cancel|accept|attach|download|detach|redact|run <mission-id> [<number>] [flags]"
	// `task run` gives these to its command, so the command's own `task`
	// calls need no arguments.
	envMissionID   = "GREGALE_MISSION_ID"
	envMissionTask = "GREGALE_MISSION_TASK"
	envMissionAs   = "GREGALE_MISSION_AS"
	// The longest text or plan file read into memory.
	missionFileMaxBytes = 2 << 20
)

// missionVerbs are the `agent mission` verbs of mission tasks.
var missionVerbs = []string{"start", "finish", "participants", "join", "invite", "worker", "revoke", "feed", "watch", "task"}

func cmdAgentMissionTasks(args []string) int {
	if args[0] == "task" {
		return cmdAgentMissionTask(args[1:])
	}
	if args[0] == "worker" {
		return cmdAgentMissionWorker(args[1:])
	}
	if args[0] == "watch" {
		return cmdAgentMissionWatch(args[1:])
	}
	verb := args[0]
	fs := newFlagSet("agent mission "+verb, flag.ContinueOnError)
	var title, budget, org, as, key, app, name, after string
	var deadline time.Duration
	var maxJobs, wait int
	switch verb {
	case "start":
		fs.StringVar(&title, "title", "", "what the mission is for")
		fs.StringVar(&budget, "budget", "", "most the mission may spend, in US dollars")
		fs.StringVar(&org, "org", "", "organization whose people may read it")
		fs.DurationVar(&deadline, "deadline", 0, "end the mission after this long, up to 720h (default 72h)")
		fs.IntVar(&maxJobs, "max-jobs", 0, "most tasks and jobs in the mission")
	case "join":
		fs.StringVar(&as, "as", "", "name to take part under")
	case "invite":
		fs.StringVar(&key, "key", "", "ID of the API or agent key to add")
		fs.StringVar(&app, "app", "", "hosted agent app to add")
		fs.StringVar(&name, "name", "", "its name in the mission")
	case "feed":
		fs.StringVar(&after, "after", "", "continue after this cursor")
		fs.IntVar(&wait, "wait", 0, "seconds to wait for something new")
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	want := map[string]int{"start": 0, "revoke": 2}
	n, ok := want[verb]
	if !ok {
		n = 1
	}
	if fs.NArg() != n || verb == "start" && (title == "" || budget == "") || verb == "join" && as == "" || verb == "invite" && (key == "") == (app == "") {
		PrintUsage(os.Stderr, missionTasksUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, id := context.Background(), fs.Arg(0)
	switch verb {
	case "start":
		cents, err := parseUSDCents(budget)
		if err != nil || cents < 1 || cents > api.AgentMissionMaxBudgetCents {
			_, _ = fmt.Fprintf(os.Stderr, "--budget must be a dollar amount from 0.01 to %.2f\n", float64(api.AgentMissionMaxBudgetCents)/100)
			return 1
		}
		m, err := client.StartAgentMission(ctx, uuid.NewString(), api.StartAgentMissionRequest{Title: title, BudgetCents: cents, Org: org,
			DeadlineSeconds: int(deadline / time.Second), MaxJobs: maxJobs})
		return printMissionResult(m, err, "start the mission")
	case "finish":
		m, err := client.FinishAgentMission(ctx, id)
		return printMissionResult(m, err, "finish the mission")
	case "participants":
		out, err := client.ListAgentMissionParticipants(ctx, id)
		if err != nil {
			return printErr("Could not list the mission's participants", err)
		}
		return printMissionParticipants(out)
	case "revoke":
		if err := client.RemoveAgentMissionParticipant(ctx, id, fs.Arg(1)); err != nil {
			return printErr("Could not remove the participant", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"removed": fs.Arg(1)}))
		}
		_, _ = fmt.Fprintf(osStdout, "Removed %s. Its tasks are ready for the others.\n", terminalSafe(fs.Arg(1)))
		return 0
	case "feed":
		out, err := client.GetAgentMissionFeed(ctx, id, after, wait)
		if err != nil {
			return printErr("Could not read the mission's feed", err)
		}
		return printMissionFeed(out)
	}
	p, err := client.AddAgentMissionParticipant(ctx, id, api.AddAgentMissionParticipantRequest{As: as, KeyID: key, App: app, Name: name})
	if err != nil {
		return printErr("Could not add the participant", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	_, _ = fmt.Fprintf(osStdout, "%s takes part as %s.\n", p.Kind, terminalSafe(p.Name))
	return 0
}

// cmdAgentMissionWorker is `gregale agent mission worker create`: a hosted agent
// whose runs take the mission's tasks.
func cmdAgentMissionWorker(args []string) int {
	fs := newFlagSet("agent mission worker create", flag.ContinueOnError)
	var in api.AddAgentMissionParticipantRequest
	var labels stringList
	fs.StringVar(&in.Agent, "agent", "", "hosted agent whose runs take tasks")
	fs.StringVar(&in.Name, "name", "", "its name in the mission")
	fs.Var(&labels, "label", "take only tasks with this key=value label (repeatable)")
	fs.IntVar(&in.MaxRuns, "max", 1, "most tasks it works on at once")
	if len(args) == 0 || args[0] != "create" {
		PrintUsage(os.Stderr, missionTasksUsage, "agents")
		return 1
	}
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	if fs.NArg() != 1 || in.Agent == "" {
		PrintUsage(os.Stderr, missionTasksUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	in.Labels = labels
	p, err := client.AddAgentMissionParticipant(context.Background(), fs.Arg(0), in)
	if err != nil {
		return printErr("Could not add the worker", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(p))
	}
	_, _ = fmt.Fprintf(osStdout, "%s takes tasks as %s, up to %d at once. Its runs are billed to this account.\n", terminalSafe(p.Agent), terminalSafe(p.Name), p.MaxRuns)
	return 0
}

func printMissionResult(m api.AgentMission, err error, what string) int {
	if err != nil {
		return printErr("Could not "+what, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	printAgentMission(m)
	return 0
}

func printMissionParticipants(out api.AgentMissionParticipantList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tKIND\tVIA\tADDED BY\tJOINED")
	for _, p := range out.Items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", terminalSafe(p.Name), p.Kind, terminalSafe(p.Via), terminalSafe(p.AddedBy), p.JoinedAt.UTC().Format(time.RFC3339))
	}
	_ = tw.Flush()
	for _, p := range out.Items {
		if p.Stopped != "" {
			_, _ = fmt.Fprintf(osStdout, "%s stopped taking tasks: %s\nFix the agent, then create it again.\n", terminalSafe(p.Name), terminalSafe(p.Stopped))
		}
	}
	return 0
}

func printMissionFeed(out api.AgentMissionFeed) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	for _, i := range out.Items {
		printMissionFeedItem(i)
	}
	_, _ = fmt.Fprintf(osStdout, "Mission is %s. Continue: --after %s\n", out.MissionState, out.Next)
	return 0
}

func printMissionFeedItem(i api.AgentMissionFeedItem) {
	if e := i.Event; e != nil {
		_, _ = fmt.Fprintf(osStdout, "%s  mission  %s %s\n", e.At.UTC().Format(time.RFC3339), e.Kind, terminalSafe(strings.TrimSpace(e.App+" "+e.Reason+" "+e.Ref)))
	} else if i.Message != nil {
		printTaskMessage(*i.Message)
	}
}

func printTaskMessage(m api.AgentMissionTaskMessage) {
	what := m.Kind
	if m.State != "" {
		what += " → " + m.State
	}
	_, _ = fmt.Fprintf(osStdout, "%s  #%d  %s  %s\n", m.At.UTC().Format(time.RFC3339), m.Task, terminalSafe(m.Author), what)
	if m.Redacted {
		_, _ = fmt.Fprintln(osStdout, "    (redacted)")
	} else if m.Body != "" {
		_ = printTerminalSafeLines(osStdout, "    ", m.Body)
	}
}

// missionTaskFlags are the flags of every `task` verb; each verb declares
// the ones it takes.
type missionTaskFlags struct {
	as, state, title, brief, briefFile, assignee, schemaFile, planFile string
	text, resultFile, token, cost, dir                                 string
	labels, needs, outputFiles                                         stringList
	lease, wait                                                        time.Duration
	after                                                              int64
	progress, all                                                      bool
}

var missionTaskVerbs = map[string]string{ // verb → flags it takes
	"create":   "as title brief brief-file label need assignee schema output-file file",
	"list":     "state label after",
	"get":      "after",
	"claim":    "as label lease",
	"renew":    "as token lease message cost-usd",
	"comment":  "as message progress",
	"block":    "as token message cost-usd",
	"answer":   "as message",
	"complete": "as token message result cost-usd",
	"fail":     "as token message cost-usd",
	"release":  "as token message cost-usd",
	"reopen":   "as message",
	"cancel":   "as message",
	"accept":   "as message",
	"attach":   "as",
	"download": "dir",
	"detach":   "as",
	"redact":   "",
	"run":      "as label lease wait all",
}

func (f *missionTaskFlags) set(verb string) *flag.FlagSet {
	fs := newFlagSet("agent mission task "+verb, flag.ContinueOnError)
	for _, name := range strings.Fields(missionTaskVerbs[verb]) {
		switch name {
		case "as":
			fs.StringVar(&f.as, name, os.Getenv(envMissionAs), "profile to act as")
		case "state":
			fs.StringVar(&f.state, name, "", "only tasks in this state")
		case "title":
			fs.StringVar(&f.title, name, "", "what the task is")
		case "brief":
			fs.StringVar(&f.brief, name, "", "what to do, in Markdown")
		case "brief-file":
			fs.StringVar(&f.briefFile, name, "", "read the brief from this file, or - for stdin")
		case "assignee":
			fs.StringVar(&f.assignee, name, "", "participant who alone may claim it")
		case "schema":
			fs.StringVar(&f.schemaFile, name, "", "JSON Schema file the result must match")
		case "file":
			fs.StringVar(&f.planFile, name, "", "YAML plan of up to 50 tasks")
		case "label":
			fs.Var(&f.labels, name, "key=value (repeatable)")
		case "need":
			fs.Var(&f.needs, name, "number of a task that must be done first (repeatable)")
		case "output-file":
			fs.Var(&f.outputFiles, name, "name of a file the task must have before it can be completed (repeatable)")
		case "dir":
			fs.StringVar(&f.dir, name, ".", "folder to save the files in")
		case "message":
			fs.StringVar(&f.text, name, "", "text for the task's thread")
		case "result":
			fs.StringVar(&f.resultFile, name, "", "JSON result file, or - for stdin")
		case "token":
			fs.StringVar(&f.token, name, "", "claim token (default: the one this machine keeps)")
		case "cost-usd":
			fs.StringVar(&f.cost, name, "", "what this claim has cost so far, in US dollars")
		case "lease":
			fs.DurationVar(&f.lease, name, 0, "how long to hold the task, 30s to 1h (default 5m)")
		case "wait":
			fs.DurationVar(&f.wait, name, 0, "wait this long for a task to be ready")
		case "after":
			fs.Int64Var(&f.after, name, 0, "continue after this number")
		case "progress":
			fs.BoolVar(&f.progress, name, false, "mark it as progress, not a comment")
		case "all":
			fs.BoolVar(&f.all, name, false, "keep taking tasks until none is ready")
		}
	}
	return fs
}

func cmdAgentMissionTask(args []string) int {
	if len(args) == 0 || missionTaskVerbs[args[0]] == "" && args[0] != "redact" {
		PrintUsage(os.Stderr, missionTaskUsage, "agents")
		return 1
	}
	verb, rest := args[0], args[1:]
	var command []string
	if i := slices.Index(rest, "--"); verb == "run" && i >= 0 {
		rest, command = rest[:i], rest[i+1:]
	}
	var f missionTaskFlags
	fs := f.set(verb)
	if err := parseInterspersed(fs, rest); err != nil {
		return 1
	}
	if verb == "attach" || verb == "download" || verb == "detach" {
		return cmdAgentMissionFiles(verb, fs.Args(), f)
	}
	mission, number, extra, ok := missionTaskArgs(verb, fs.Args())
	if !ok || verb == "run" && len(command) == 0 {
		PrintUsage(os.Stderr, missionTaskUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "create":
		return missionTaskCreate(ctx, client, mission, f)
	case "list":
		out, err := client.ListAgentMissionTasks(ctx, mission, f.state, f.labels, int(f.after))
		if err != nil {
			return printErr("Could not list the mission's tasks", err)
		}
		return printMissionTasks(out)
	case "get":
		return missionTaskShow(ctx, client, mission, number, f.after)
	case "claim":
		hold, err := claimMissionTask(ctx, client, mission, number, f)
		if err != nil {
			return printErr("Could not claim a task", err)
		}
		return printMissionHold(hold)
	case "redact":
		m, err := client.RedactAgentMissionTaskMessage(ctx, mission, number, extra)
		if err != nil {
			return printErr("Could not redact the message", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(m))
		}
		_, _ = fmt.Fprintf(osStdout, "Redacted message %d of #%d.\n", m.Seq, m.Task)
		return 0
	case "run":
		return missionTaskRun(ctx, client, mission, f, command)
	}
	return missionTaskChange(ctx, client, mission, number, verb, f)
}

// missionTaskArgs reads <mission-id> [<number>] [<seq>]. Inside `task run`
// the mission and task come from the environment when left out.
func missionTaskArgs(verb string, args []string) (mission string, number int, seq int64, ok bool) {
	mission, task := os.Getenv(envMissionID), os.Getenv(envMissionTask)
	if len(args) > 0 {
		if _, err := uuid.Parse(args[0]); err == nil {
			mission, task, args = args[0], "", args[1:]
		}
	}
	takesNumber := verb != "create" && verb != "list" && verb != "run"
	if takesNumber && len(args) > 0 {
		task, args = args[0], args[1:]
	}
	if verb == "redact" && len(args) > 0 {
		n, err := strconv.ParseInt(args[0], 10, 64)
		if err != nil || n < 1 {
			return "", 0, 0, false
		}
		seq, args = n, args[1:]
	}
	if _, err := uuid.Parse(mission); err != nil || len(args) > 0 || verb == "redact" && seq == 0 {
		return "", 0, 0, false
	}
	if !takesNumber || verb == "claim" && task == "" {
		return mission, 0, 0, true
	}
	number, err := strconv.Atoi(strings.TrimPrefix(task, "#"))
	return mission, number, seq, err == nil && number > 0
}

func readMissionFile(path string) ([]byte, error) { return readFileUpTo(path, missionFileMaxBytes) }

func readFileUpTo(path string, limit int64) ([]byte, error) {
	var in io.Reader = os.Stdin
	if path != "-" {
		file, err := openCustomerFile(path)
		if err != nil {
			return nil, err
		}
		defer func() { _ = file.Close() }()
		in = file
	}
	raw, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err == nil && int64(len(raw)) > limit {
		err = fmt.Errorf("%s is over %d bytes", path, limit)
	}
	return raw, err
}

type missionPlan struct {
	Tasks []struct {
		api.AgentMissionTaskInput `yaml:",inline"`
		Schema                    any `yaml:"result_schema"`
	} `yaml:"tasks"`
}

func readMissionPlan(path string) ([]api.AgentMissionTaskInput, error) {
	raw, err := readMissionFile(path)
	if err != nil {
		return nil, err
	}
	var plan missionPlan
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(&plan); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := make([]api.AgentMissionTaskInput, 0, len(plan.Tasks))
	for i, t := range plan.Tasks {
		if t.Schema != nil {
			if t.ResultSchema, err = json.Marshal(t.Schema); err != nil {
				return nil, fmt.Errorf("%s: task %d: result_schema: %w", path, i+1, err)
			}
		}
		out = append(out, t.AgentMissionTaskInput)
	}
	return out, nil
}

func missionTaskCreate(ctx context.Context, client *api.Client, mission string, f missionTaskFlags) int {
	one := api.AgentMissionTaskInput{Title: f.title, Brief: f.brief, Labels: f.labels, Needs: f.needs, Assignee: f.assignee, OutputFiles: f.outputFiles}
	tasks := []api.AgentMissionTaskInput{one}
	var err error
	switch {
	case f.planFile != "" && (f.title != "" || f.brief != "" || f.briefFile != "" || f.schemaFile != "" || f.assignee != "" || len(f.labels)+len(f.needs)+len(f.outputFiles) > 0):
		err = errors.New("--file holds the whole plan; leave out the flags for a single task")
	case f.planFile != "":
		tasks, err = readMissionPlan(f.planFile)
	case f.title == "":
		err = errors.New("give the task a --title, or a plan with --file")
	case f.brief != "" && f.briefFile != "":
		err = errors.New("use --brief or --brief-file, not both")
	default:
		var raw []byte
		if f.briefFile != "" {
			raw, err = readMissionFile(f.briefFile)
			tasks[0].Brief = string(raw)
		}
		if err == nil && f.schemaFile != "" {
			tasks[0].ResultSchema, err = readMissionFile(f.schemaFile)
			if err == nil && !json.Valid(tasks[0].ResultSchema) {
				err = fmt.Errorf("%s is not JSON", f.schemaFile)
			}
		}
	}
	if err != nil {
		return printErr("Could not read the task", err)
	}
	out, err := client.CreateAgentMissionTasks(ctx, mission, api.CreateAgentMissionTasksRequest{As: f.as, Tasks: tasks})
	if err != nil {
		return printErr("Could not create the tasks", err)
	}
	return printMissionTasks(out)
}

func printMissionTasks(out api.AgentMissionTaskList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No tasks.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TASK\tSTATE\tHELD BY\tNEEDS\tLABELS\tTITLE")
	for _, t := range out.Items {
		needs := make([]string, len(t.Needs))
		for i, n := range t.Needs {
			needs[i] = "#" + strconv.Itoa(n)
		}
		holder := t.ClaimedBy
		if holder == "" && t.Assignee != "" {
			holder = "for " + t.Assignee
		}
		_, _ = fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\t%s\n", t.Number, t.State, terminalSafe(holder), strings.Join(needs, " "),
			terminalSafe(strings.Join(t.Labels, " ")), terminalSafe(terminalSafeLine(t.Title, api.AgentMissionTitleMaxBytes)))
	}
	_ = tw.Flush()
	if out.NextAfter != 0 {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent mission task list <mission-id> --after %d\n", out.NextAfter)
	}
	return 0
}

func missionTaskShow(ctx context.Context, client *api.Client, mission string, number int, after int64) int {
	t, err := client.GetAgentMissionTask(ctx, mission, number)
	if err != nil {
		return printErr("Could not read the task", err)
	}
	thread, err := client.ListAgentMissionTaskMessages(ctx, mission, number, after)
	if err != nil {
		return printErr("Could not read the task's thread", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.AgentMissionTaskDetail
			api.AgentMissionTaskMessageList
		}{t, thread}))
	}
	printMissionTaskDetail(t)
	for _, m := range thread.Messages {
		printTaskMessage(m)
	}
	if thread.NextAfter != 0 {
		_, _ = fmt.Fprintf(osStdout, "More: --after %d\n", thread.NextAfter)
	}
	return 0
}

func printMissionTaskDetail(t api.AgentMissionTaskDetail) {
	_, _ = fmt.Fprintf(osStdout, "#%d  %s  %s\n", t.Number, t.State, terminalSafe(terminalSafeLine(t.Title, api.AgentMissionTitleMaxBytes)))
	_, _ = fmt.Fprintf(osStdout, "  Created by %s  attempts %d/%d", terminalSafe(t.CreatedBy), t.Attempts, api.AgentMissionTaskAttempts)
	if t.ClaimedBy != "" {
		_, _ = fmt.Fprintf(osStdout, "  held by %s until %s", terminalSafe(t.ClaimedBy), t.LeaseUntil.UTC().Format(time.RFC3339))
	}
	if t.Assignee != "" {
		_, _ = fmt.Fprintf(osStdout, "  for %s", terminalSafe(t.Assignee))
	}
	_, _ = fmt.Fprintln(osStdout)
	if t.Brief != "" {
		_ = printTerminalSafeLines(osStdout, "  ", t.Brief)
	}
	if len(t.ResultSchema) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Result must match: %s\n", terminalSafe(string(t.ResultSchema)))
	}
	printTeamTask(t.AgentMissionTask)
	if len(t.OutputFiles) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Needs these files to complete: %s\n", terminalSafe(strings.Join(t.OutputFiles, ", ")))
	}
	for _, f := range t.Files {
		_, _ = fmt.Fprintf(osStdout, "  File #%d %s  %s  by %s\n", f.Task, terminalSafe(f.Name), api.FileSizeText(f.Bytes), terminalSafe(f.Author))
	}
	for _, n := range t.NeedResults {
		_, _ = fmt.Fprintf(osStdout, "  Needs #%d (%s) %s\n", n.Number, n.State, terminalSafe(string(n.Result)))
	}
	if len(t.Result) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  Result: %s\n", terminalSafe(string(t.Result)))
	}
	for _, c := range t.Claims {
		cost := "cost not reported"
		if c.ReportedMillicents != nil {
			cost = "reported " + centsUSD(*c.ReportedMillicents/api.MillicentsPerCent)
		}
		outcome := c.Outcome
		if outcome == "" {
			outcome = "working"
		}
		_, _ = fmt.Fprintf(osStdout, "  Claim %d  %s  %s  %s\n", c.Number, terminalSafe(c.Participant), outcome, cost)
	}
}

func printMissionHold(hold *api.AgentMissionTaskHold) int {
	if jsonOutput {
		// The token stays in the claims folder; scripts pass it with --token
		// only when they claimed on another machine.
		return jsonOut(writeJSON(api.AgentMissionTaskClaimResponse{Claim: hold}))
	}
	if hold == nil {
		_, _ = fmt.Fprintln(osStdout, "No task is ready for you.")
		return 0
	}
	printMissionTaskDetail(hold.Task)
	_, _ = fmt.Fprintf(osStdout, "You hold #%d. Settle it with task complete, block, fail or release.\n", hold.Task.Number)
	return 0
}

func claimMissionTask(ctx context.Context, client *api.Client, mission string, number int, f missionTaskFlags) (*api.AgentMissionTaskHold, error) {
	hold, err := client.ClaimAgentMissionTask(ctx, mission, api.ClaimAgentMissionTaskRequest{As: f.as, Number: number, Labels: f.labels, LeaseSeconds: int(f.lease / time.Second)})
	if err != nil || hold == nil {
		return nil, err
	}
	if err := saveMissionClaim(mission, hold.Task.Number, missionClaim{Token: hold.Token, As: f.as}); err != nil {
		// Without the token nobody can settle it; give it back now.
		_, _ = client.ChangeAgentMissionTask(ctx, mission, hold.Task.Number, "release", api.ChangeAgentMissionTaskRequest{As: f.as, Token: hold.Token})
		return nil, fmt.Errorf("keep the claim token: %w", err)
	}
	return hold, nil
}

func missionTaskChange(ctx context.Context, client *api.Client, mission string, number int, verb string, f missionTaskFlags) int {
	req := api.ChangeAgentMissionTaskRequest{As: f.as, Token: f.token, Text: f.text, LeaseSeconds: int(f.lease / time.Second)}
	holder := strings.Contains(missionTaskVerbs[verb], "token")
	if holder && req.Token == "" {
		claim, err := loadMissionClaim(mission, number)
		if err != nil {
			return printErr("Could not "+verb+" the task", fmt.Errorf("this machine holds no claim on #%d: %w", number, err))
		}
		req.Token = claim.Token
		if req.As == "" {
			req.As = claim.As
		}
	}
	if f.cost != "" {
		usd, err := strconv.ParseFloat(strings.TrimPrefix(f.cost, "$"), 64)
		if err != nil {
			return printErr("Could not read --cost-usd", fmt.Errorf("%q is not a dollar amount", f.cost))
		}
		req.CostUSD = &usd
	}
	if f.resultFile != "" {
		raw, err := readMissionFile(f.resultFile)
		if err == nil && !json.Valid(raw) {
			err = fmt.Errorf("%s is not JSON", f.resultFile)
		}
		if err != nil {
			return printErr("Could not read the result", err)
		}
		req.Result = raw
	}
	action := verb
	if verb == "comment" && f.progress {
		action = "progress"
	}
	t, err := client.ChangeAgentMissionTask(ctx, mission, number, action, req)
	lost := missionProblemIs(err, api.CodeAgentMissionTaskClaimLost)
	if holder && verb != "renew" && (err == nil || lost) {
		dropMissionClaim(mission, number, req.Token)
	}
	if err != nil {
		return printErr("Could not "+verb+" the task", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(t))
	}
	_, _ = fmt.Fprintf(osStdout, "#%d is %s.\n", t.Number, t.State)
	return 0
}

func missionProblemIs(err error, codes ...string) bool {
	var p *api.APIError
	return errors.As(err, &p) && slices.Contains(codes, p.Problem.Code)
}

// missionClaim is a held task's token, kept in a file only this user reads.
type missionClaim struct {
	Token string `json:"token"`
	As    string `json:"as,omitempty"`
}

func missionClaimPath(mission string, number int) (string, error) {
	token, err := tokenPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(token), "mission-claims", fmt.Sprintf("%s-%d.json", mission, number)), nil
}

func saveMissionClaim(mission string, number int, c missionClaim) error {
	path, err := missionClaimPath(mission, number)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	// A new file, so an older one's looser mode is not kept.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func loadMissionClaim(mission string, number int) (missionClaim, error) {
	var c missionClaim
	path, err := missionClaimPath(mission, number)
	if err != nil {
		return c, err
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- built from a checked UUID and number
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal(raw, &c)
}

// dropMissionClaim removes the token of a claim that ended. Another worker on
// this machine may hold the task by now, so its token stays.
func dropMissionClaim(mission string, number int, token string) {
	if held, err := loadMissionClaim(mission, number); err != nil || held.Token != token {
		return
	}
	if path, err := missionClaimPath(mission, number); err == nil {
		_ = os.Remove(path)
	}
}
