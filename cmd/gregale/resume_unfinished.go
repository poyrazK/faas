package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// resumeItem is one unfinished flow with the command that continues it
// (ADR-20261219224215). Local items are first-deploy reviews saved on this
// machine that apid cannot see until a deployment is accepted.
type resumeItem struct {
	api.UnfinishedItem
	RunID   string `json:"run_id,omitempty"`
	Local   bool   `json:"local,omitempty"`
	Command string `json:"command"`
	// Run marks a command resume may run for you: one that reviews or
	// reads. Promotions and inspections are printed, never run.
	Run bool `json:"-"`
}

type resumeList struct {
	Items     []resumeItem `json:"items"`
	Truncated bool         `json:"truncated,omitempty"`
}

// cmdResumeUnfinished serves `gregale resume` without a URL: every deploy
// flow left in progress, from the server and from this machine.
func cmdResumeUnfinished() (code int) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	defer func() {
		if ctx.Err() != nil {
			code = 130
		}
	}()
	client, err := authedClient()
	if err != nil {
		return printErr("Sign in to Gregale", err)
	}
	work, err := client.ListUnfinished(ctx)
	if isNotFound(err) {
		// An older server: keep the first Git preview recovery it has.
		return runGitStart("", "", "", "", "resume")
	}
	if err != nil {
		return printErr("Could not list unfinished work", err)
	}
	list := resumeList{Items: []resumeItem{}, Truncated: work.Truncated}
	for _, item := range work.Items {
		list.Items = append(list.Items, serverResumeItem(item))
	}
	local, err := localFirstDeployRuns(ctx, client, time.Now())
	if err != nil {
		return printErr("Could not read first deploys saved on this machine", err)
	}
	list.Items = append(local, list.Items...)
	slices.SortStableFunc(list.Items, func(a, b resumeItem) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		PrintProgress(osStdout, "No unfinished deploy work. Start one with gregale start.")
		return 0
	}
	labels := make([]string, len(list.Items))
	for i, item := range list.Items {
		labels[i] = resumeLabel(item)
	}
	interactive := !nonInteractive && stdinIsTTY()
	if !interactive {
		for i, label := range labels {
			_, _ = fmt.Fprintf(osStdout, "%s\n    %s\n", label, terminalSafe(list.Items[i].Command))
			if page := list.Items[i].Next.URL; page != "" {
				_, _ = fmt.Fprintf(osStdout, "    %s\n", terminalSafe(page))
			}
		}
		if list.Truncated {
			_, _ = fmt.Fprintln(osStdout, "More unfinished work exists than is listed.")
		}
		return 0
	}
	prompt := startPrompt{reader: bufio.NewReader(osStdin), writer: osStdout}
	index, err := prompt.choose(ctx, "Unfinished deploy work", labels, -1)
	if err != nil {
		return startInputExit(err)
	}
	chosen := list.Items[index]
	if chosen.Next.URL != "" {
		_, _ = fmt.Fprintf(osStdout, "\n%s: %s\n", terminalSafe(chosen.Next.Label), terminalSafe(chosen.Next.URL))
	}
	if !chosen.Run {
		_, _ = fmt.Fprintf(osStdout, "\nNext: %s\n", terminalSafe(chosen.Command))
		return 0
	}
	// run() resets the connection flags before it parses; carry the ones
	// this list was read with so the step acts on the same account and API.
	var connection []string
	if profileOverride != "" {
		connection = append(connection, "--profile", profileOverride)
	}
	if projectOrganization != "" {
		connection = append(connection, "--org", projectOrganization)
	}
	return run(append(connection, resumeArgs(chosen)...))
}

func resumeLabel(item resumeItem) string {
	age := time.Since(item.UpdatedAt).Round(time.Minute)
	label := fmt.Sprintf("%s · %s ago", item.Summary, age)
	if item.Next.Label != "" {
		label += " · next: " + strings.ToLower(item.Next.Label[:1]) + item.Next.Label[1:]
	}
	return terminalSafe(safetext.Truncate(label, 240))
}

// serverResumeItem maps an action to this CLI's command. An unknown action
// or kind is shown as an inspection, never run.
func serverResumeItem(item api.UnfinishedItem) resumeItem {
	out := resumeItem{UnfinishedItem: item}
	switch {
	case item.Kind == api.UnfinishedKindFirstGitPreview && validResumeOperation(item.OperationID):
		args := []string{"preview", "first", "run", "--resume", item.OperationID}
		switch {
		case item.Next.Arguments["activate_production"]:
			args = append(args, "--activate-production")
		case item.Next.Arguments["stage_production"]:
			args = append(args, "--stage-production")
		}
		// Never --yes: the command shows the review and asks again.
		out.Command, out.Run = "gregale "+shellArgs(args), true
	case item.Kind == api.UnfinishedKindRelease && api.ValidAppSlug(item.App) && item.DeploymentID != "":
		app := shellArgs([]string{item.App})
		id := shellArgs([]string{item.DeploymentID})
		switch item.Next.Action {
		case api.UnfinishedActionPromote:
			out.Command = "gregale release traffic promote --app " + app + " --deployment " + id
		default:
			out.Command, out.Run = "gregale deployment "+id+" --app "+app, true
		}
	default:
		if args := waitingResumeArgs(item); args != nil {
			out.Command, out.Run = "gregale "+shellArgs(args), true
		} else {
			out.Command = "gregale resume --json"
		}
	}
	return out
}

// waitingResumeArgs reads the approval, promotion or schedule an item of
// amendment 1 names. Approving happens on the page in Next.URL, never here.
func waitingResumeArgs(item api.UnfinishedItem) []string {
	switch item.Kind {
	case api.UnfinishedKindReleaseApproval:
		if api.ValidAppSlug(item.App) && item.DeploymentID != "" {
			return []string{"release", "approval", "status", item.DeploymentID, "--app", item.App}
		}
	case api.UnfinishedKindEnvironmentPromotion:
		if item.Project != "" && item.ID != "" && api.ValidProjectEnvironmentSlug(item.Environment) {
			return []string{"environment", "status", item.Project, item.ID, "--to", item.Environment}
		}
	case api.UnfinishedKindAgentApproval:
		return []string{"mcp", "connection", "status"}
	case api.UnfinishedKindScheduledRelease:
		return []string{"release", "schedule", "list"}
	}
	return nil
}

// resumeArgs rebuilds the command for run() from the item, never by
// splitting the printed string.
func resumeArgs(item resumeItem) []string {
	switch {
	case item.Local:
		return []string{"start", "--resume", item.RunID}
	case item.Kind == api.UnfinishedKindFirstGitPreview:
		args := []string{"preview", "first", "run", "--resume", item.OperationID}
		switch {
		case item.Next.Arguments["activate_production"]:
			args = append(args, "--activate-production")
		case item.Next.Arguments["stage_production"]:
			args = append(args, "--stage-production")
		}
		return args
	default:
		if args := waitingResumeArgs(item.UnfinishedItem); args != nil {
			return args
		}
		return []string{"deployment", item.DeploymentID, "--app", item.App}
	}
}

func shellArgs(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=") == "" {
			quoted[i] = a
		} else {
			quoted[i] = safetext.ShellSingleQuote(a)
		}
	}
	return strings.Join(quoted, " ")
}

// localFirstDeployRuns lists reviewed first deploys this machine saved for
// the signed-in account and API that were never submitted and have not
// expired. An accepted run is a release the server lists.
func localFirstDeployRuns(ctx context.Context, client *Client, now time.Time) ([]resumeItem, error) {
	home, _, err := gregaleStateHome()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, "gregale", "first-deploy")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []firstDeployRun
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || entry.IsDir() || !validDeploySessionID(id) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var r firstDeployRun
		if json.Unmarshal(data, &r) != nil || r.ID != id || r.DeploymentID != "" || r.API != client.BaseURL() ||
			!api.ValidAppSlug(r.App) || !now.Before(r.ExpiresAt) {
			continue
		}
		runs = append(runs, r)
	}
	if len(runs) == 0 {
		return nil, nil
	}
	account, err := client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	var items []resumeItem
	for _, r := range runs {
		if r.AccountID != account.ID {
			continue
		}
		items = append(items, resumeItem{
			UnfinishedItem: api.UnfinishedItem{
				Kind: "first_deploy", App: r.App, Status: "review_required",
				UpdatedAt: r.ExpiresAt.Add(-firstDeployReviewTTL).UTC(),
				Summary:   fmt.Sprintf("First deploy of %s as %s", r.Source, r.App),
				Next:      api.UnfinishedNext{Action: api.UnfinishedActionApply, Label: "Review and deploy", RequiresApproval: true, ExpiresAt: &r.ExpiresAt},
			},
			RunID: r.ID, Local: true, Run: true,
			Command: "gregale start --resume " + r.ID,
		})
	}
	return items, nil
}

// Operation IDs are signed base64url bodies; refuse anything a shell or a
// terminal could read differently.
func validResumeOperation(id string) bool {
	return id != "" && len(id) <= 4096 && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.=") == ""
}
