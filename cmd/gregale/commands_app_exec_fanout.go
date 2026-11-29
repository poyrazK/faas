package main

// `app exec --count N` fan-out (ADR-230): one command submitted as N app
// tasks, each told its shard through {index} and {count} placeholders in the
// command, e.g.
//
//	gregale app exec my-app --count 4 -- bin/backfill --shard {index}/{count}
//
// The tasks are ordinary app tasks: each counts toward the account's
// concurrency cap and shows in `app tasks`. The CLI waits for all of them
// unless --detach is given.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// appExecFanOutCommand substitutes the task's zero-based index and the total
// count into every argument (or the one --shell string).
func appExecFanOutCommand(command []string, index, count int) []string {
	out := make([]string, len(command))
	replacer := strings.NewReplacer("{index}", strconv.Itoa(index), "{count}", strconv.Itoa(count))
	for i, arg := range command {
		out[i] = replacer.Replace(arg)
	}
	return out
}

type appExecFanOut struct {
	client       *Client
	slug         string
	request      api.CreateAppTaskRequest
	count        int
	detach       bool
	pollInterval time.Duration
	waitTimeout  time.Duration
}

func runAppExecFanOut(f appExecFanOut) int {
	tasks := make([]api.AppTaskResponse, 0, f.count)
	for index := range f.count {
		request := f.request
		request.Command = appExecFanOutCommand(f.request.Command, index, f.count)
		task, err := f.client.CreateAppTask(context.Background(), f.slug, request)
		if err != nil {
			// printErr renders an API problem in its own shape, so the
			// fan-out's own context goes first.
			reportAppExecFanOutSubmitted(f.slug, tasks)
			var apiErr *api.APIError
			if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodePlanLimitAppTasks {
				PrintWarn(osStderr, "Submitted %d of %d tasks before the plan's task limit; lower --count to fit, or wait for these to finish", len(tasks), f.count)
			} else {
				PrintWarn(osStderr, "Submitted %d of %d tasks; task %d failed", len(tasks), f.count, index+1)
			}
			return printErr("App command submission failed", err)
		}
		tasks = append(tasks, task)
	}
	if f.detach {
		if jsonOutput {
			return jsonOut(writeJSON(tasks))
		}
		PrintOK(osStdout, "%d tasks queued for %s.", len(tasks), f.slug)
		reportAppExecFanOutSubmitted(f.slug, tasks)
		return 0
	}
	tasks, code := waitAppExecFanOut(f, tasks)
	if code != 0 {
		return code
	}
	return renderAppExecFanOut(tasks)
}

func reportAppExecFanOutSubmitted(slug string, tasks []api.AppTaskResponse) {
	if jsonOutput || len(tasks) == 0 {
		return
	}
	for index, task := range tasks {
		_, _ = fmt.Fprintf(osStderr, "  [%d] %s  %s\n", index, task.ID, appTaskCommandLine(task, 60))
	}
	_, _ = fmt.Fprintf(osStderr, "Follow one with gregale app tasks show %s <task-id> --follow\n", quoteCLIArg(slug))
}

// waitAppExecFanOut polls until every task is terminal. Ctrl-C requests
// cancellation of the unfinished ones, as attached app exec does.
func waitAppExecFanOut(f appExecFanOut, tasks []api.AppTaskResponse) ([]api.AppTaskResponse, int) {
	interrupt, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(interrupt, f.waitTimeout)
	defer cancel()
	for !allAppTasksTerminal(tasks) {
		select {
		case <-ctx.Done():
			if errors.Is(interrupt.Err(), context.Canceled) {
				for _, task := range tasks {
					if !task.Status.Terminal() {
						if _, err := f.client.CancelAppTask(context.Background(), f.slug, task.ID); err != nil {
							PrintWarn(osStderr, "could not request cancellation for task %s: %v", task.ID, err)
						}
					}
				}
				PrintWarn(osStderr, "cancellation requested for the unfinished tasks")
				return tasks, 130
			}
			reportAppExecFanOutSubmitted(f.slug, tasks)
			return tasks, printErr("App command wait timed out; some tasks are still running", ctx.Err())
		case <-time.After(f.pollInterval):
		}
		for i, task := range tasks {
			if task.Status.Terminal() {
				continue
			}
			next, err := f.client.GetAppTask(ctx, f.slug, task.ID)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				return tasks, printErr("App command status failed", err)
			}
			tasks[i] = next
		}
	}
	return tasks, 0
}

func allAppTasksTerminal(tasks []api.AppTaskResponse) bool {
	for _, task := range tasks {
		if !task.Status.Terminal() {
			return false
		}
	}
	return true
}

// renderAppExecFanOut prints each task's output under an [index] header and
// exits 0 only when every task succeeded, else with the first failure's code.
func renderAppExecFanOut(tasks []api.AppTaskResponse) int {
	code, succeeded := 0, 0
	for _, task := range tasks {
		if task.Status == api.AppTaskStatusSucceeded {
			succeeded++
		} else if code == 0 {
			code = appTaskExitCode(task)
		}
	}
	if jsonOutput {
		if err := writeJSON(tasks); err != nil {
			return jsonOut(err)
		}
		return code
	}
	for index, task := range tasks {
		_, _ = fmt.Fprintf(osStdout, "=== [%d] %s %s (%s) ===\n", index, task.ID, task.Status, appTaskExitLabel(task))
		if task.StdoutTail != "" {
			_, _ = fmt.Fprint(osStdout, task.StdoutTail)
			if !strings.HasSuffix(task.StdoutTail, "\n") {
				_, _ = fmt.Fprintln(osStdout)
			}
		}
		if task.StderrTail != "" {
			_, _ = fmt.Fprintf(osStderr, "[%d] %s", index, task.StderrTail)
		}
	}
	if code == 0 {
		PrintOK(osStderr, "All %d tasks succeeded.", len(tasks))
	} else {
		PrintFail(osStderr, "%d of %d tasks succeeded.", succeeded, len(tasks))
	}
	return code
}
