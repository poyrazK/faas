package main

// `gregale agent mission task run <mission> --label k=v -- <command>`
// (ADR-20261225073835 §7): claims a task, runs the command with the task on
// its stdin, renews the claim while it runs and settles by its exit code.
import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	missionRunPoll      = 5 * time.Second
	missionRunStopGrace = 10 * time.Second
	missionSettleWait   = 30 * time.Second
)

func missionTaskRun(ctx context.Context, client *api.Client, mission string, f missionTaskFlags, command []string) int {
	ctx, stop := signal.NotifyContext(ctx, testTerminationSignals()...)
	defer stop()
	if f.lease == 0 {
		f.lease = api.AgentMissionTaskDefaultLease * time.Second
	}
	deadline, worst := time.Now().Add(f.wait), 0
	for ran := 0; ; {
		hold, err := claimMissionTask(ctx, client, mission, 0, f)
		if err != nil {
			return printErr("Could not claim a task", err)
		}
		if hold == nil {
			if ran > 0 && f.wait == 0 || !time.Now().Before(deadline) {
				if ran == 0 {
					_, _ = fmt.Fprintln(osStderr, "No task is ready.")
				}
				return worst
			}
			select {
			case <-ctx.Done():
				return max(worst, 130)
			case <-time.After(missionRunPoll):
			}
			continue
		}
		code, started := runMissionTask(ctx, client, mission, hold, f, command)
		worst = max(worst, code)
		// A command that did not start gives its task back, so going on would
		// claim the same task again.
		if ran++; !f.all || !started || ctx.Err() != nil {
			return worst
		}
		deadline = time.Now().Add(f.wait)
	}
}

// missionTaskPrompt is the task as text, for a command that reads stdin,
// such as `claude -p` or `codex exec -`.
func missionTaskPrompt(t api.AgentMissionTaskDetail, thread []api.AgentMissionTaskMessage) string {
	var b strings.Builder
	_, _ = fmt.Fprintf(&b, "# Task #%d: %s\n\n%s\n", t.Number, t.Title, t.Brief)
	if len(t.ResultSchema) > 0 {
		_, _ = fmt.Fprintf(&b, "\n## Result\n\nThe result must be JSON that matches this schema. Settle the task with `gregale agent mission task complete --result FILE`.\n\n%s\n", t.ResultSchema)
	}
	for _, n := range t.NeedResults {
		if len(n.Result) > 0 {
			_, _ = fmt.Fprintf(&b, "\n## Result of #%d: %s\n\n%s\n", n.Number, n.Title, n.Result)
		}
	}
	if len(t.OutputFiles) > 0 {
		_, _ = fmt.Fprintf(&b, "\n## Files to hand over\n\nPut these files on the task before you settle it, with `gregale agent mission task attach FILE`: %s\n", strings.Join(t.OutputFiles, ", "))
	}
	heading := "\n## Files\n\nSave one with `gregale agent mission task download NUMBER NAME`.\n\n"
	for _, f := range t.Files {
		_, _ = fmt.Fprintf(&b, "%s- #%d %s (%s, by %s)\n", heading, f.Task, f.Name, api.FileSizeText(f.Bytes), f.Author)
		heading = ""
	}
	heading = "\n## Thread so far\n"
	for _, m := range thread {
		_, _ = fmt.Fprintf(&b, "%s\n%s (%s, %s):\n%s\n", heading, m.Author, m.AuthorKind, m.Kind, m.Body)
		heading = ""
	}
	return b.String()
}

// missionThreadMax is how many of a task's newest messages a command gets.
const missionThreadMax = 100

// newestMissionMessages reads a task's whole thread and keeps its newest
// texts, so the answer to a question is always among them.
func newestMissionMessages(ctx context.Context, client *api.Client, mission string, number int) ([]api.AgentMissionTaskMessage, error) {
	var out []api.AgentMissionTaskMessage
	for after := int64(0); ; {
		page, err := client.ListAgentMissionTaskMessages(ctx, mission, number, after)
		if err != nil {
			return nil, err
		}
		for _, m := range page.Messages {
			if m.Body != "" && m.Kind != "state" {
				out = append(out, m)
			}
		}
		out = out[max(0, len(out)-missionThreadMax):]
		if page.NextAfter <= after {
			return out, nil
		}
		after = page.NextAfter
	}
}

func runMissionTask(ctx context.Context, client *api.Client, mission string, hold *api.AgentMissionTaskHold, f missionTaskFlags, command []string) (code int, started bool) {
	number := hold.Task.Number
	settle := func(action, text string) int {
		// The run may have been interrupted; the claim still has to end.
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), missionSettleWait)
		defer cancel()
		defer dropMissionClaim(mission, number, hold.Token)
		now, err := client.GetAgentMissionTask(done, mission, number)
		if err == nil && (now.State != "claimed" || now.ClaimNumber != hold.Task.ClaimNumber) {
			_, _ = fmt.Fprintf(osStderr, "#%d is %s.\n", number, now.State)
			return 0 // the command settled it itself
		}
		req := api.ChangeAgentMissionTaskRequest{As: f.as, Token: hold.Token, Text: text}
		t, err := client.ChangeAgentMissionTask(done, mission, number, action, req)
		if missionProblemIs(err, api.CodeAgentMissionTaskResultInvalid) {
			_ = printErr("The command left no valid result", err)
			req.Text = "the command finished without a result that matches the task's schema"
			_, _ = client.ChangeAgentMissionTask(done, mission, number, "fail", req)
			return 1
		}
		if err != nil {
			return printErr("Could not "+action+" the task", err)
		}
		_, _ = fmt.Fprintf(osStderr, "#%d is %s.\n", number, t.State)
		return 0
	}
	thread, err := newestMissionMessages(ctx, client, mission, number)
	if err != nil {
		_ = settle("release", "could not read the thread")
		return printErr("Could not read the task's thread", err), false
	}
	cmd := exec.Command(command[0], command[1:]...) // #nosec G204 -- the operator's own command
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(missionTaskPrompt(hold.Task, thread)), osStdout, osStderr
	cmd.Env = append(os.Environ(), envMissionID+"="+mission, envMissionTask+"="+strconv.Itoa(number), envMissionAs+"="+f.as)
	if err = configureLocalAppProcess(cmd); err == nil {
		_, _ = fmt.Fprintf(osStderr, "Working on #%d: %s\n", number, terminalSafeLine(hold.Task.Title, api.AgentMissionTitleMaxBytes))
		err = cmd.Start()
	}
	if err != nil {
		_ = settle("release", "the command did not start")
		return printErr("Could not start the command", err), false
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	lost, runErr := watchMissionTask(ctx, client, mission, hold, f, exited)
	if lost != nil || ctx.Err() != nil {
		stopMissionCommand(cmd, exited, runErr)
	}
	switch {
	case lost != nil:
		dropMissionClaim(mission, number, hold.Token)
		_ = printErr(fmt.Sprintf("Stopped the command: the claim on #%d was lost", number), lost)
		return 1, true
	case ctx.Err() != nil:
		_ = settle("release", "the worker was stopped")
		return 130, true
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		_ = settle("fail", fmt.Sprintf("the command exited with status %d", code))
		return max(code, 1), true
	}
	return settle("complete", ""), true
}

var errMissionStopped = errors.New("stopped")

// watchMissionTask renews the claim until the command exits, the run is
// interrupted or the claim is lost. A renewal that cannot reach Gregale is
// tried again until the lease has run out.
func watchMissionTask(ctx context.Context, client *api.Client, mission string, hold *api.AgentMissionTaskHold, f missionTaskFlags, exited <-chan error) (lost, runErr error) {
	until := time.Now().Add(f.lease)
	tick := time.NewTicker(f.lease / 4)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			return nil, err
		case <-ctx.Done():
			return nil, errMissionStopped
		case <-tick.C:
		}
		sent := time.Now()
		try, cancel := context.WithTimeout(ctx, f.lease/4)
		_, err := client.ChangeAgentMissionTask(try, mission, hold.Task.Number, "renew", api.ChangeAgentMissionTaskRequest{As: f.as, Token: hold.Token, LeaseSeconds: int(f.lease / time.Second)})
		cancel()
		switch {
		case err == nil:
			until = sent.Add(f.lease)
		case missionProblemIs(err, api.CodeAgentMissionTaskClaimLost, api.CodeAgentMissionClosed, api.CodeNotFound, api.CodeForbidden):
			// The command may have settled the task itself and still be
			// finishing. Only a claim that ended another way stops it.
			if now, getErr := client.GetAgentMissionTask(ctx, mission, hold.Task.Number); getErr == nil && settledByHolder(now, hold.Task.ClaimNumber) {
				select {
				case err := <-exited:
					return nil, err
				case <-ctx.Done():
					return nil, errMissionStopped
				}
			}
			return err, errMissionStopped
		case time.Now().After(until):
			return err, errMissionStopped
		}
	}
}

func settledByHolder(t api.AgentMissionTaskDetail, claim int) bool {
	for _, c := range t.Claims {
		if c.Number == claim {
			return c.Outcome == "done" || c.Outcome == "failed" || c.Outcome == "blocked" || c.Outcome == "released"
		}
	}
	return false
}

// stopMissionCommand asks the command and its children to stop, then makes
// them.
func stopMissionCommand(cmd *exec.Cmd, exited <-chan error, runErr error) {
	if !errors.Is(runErr, errMissionStopped) {
		return // it already exited
	}
	_ = signalLocalAppProcess(cmd, false)
	select {
	case <-exited:
	case <-time.After(missionRunStopGrace):
		_ = signalLocalAppProcess(cmd, true)
		<-exited
	}
}
