package main

// ADR-20261225073835 slice 4: `gregale agent mission watch` follows a mission
// in the terminal: its tasks and open questions first, then what happens.
import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	missionWatchRetry = 3 * time.Second
	// How long the watch keeps trying while Gregale cannot be reached.
	missionWatchPatience = 5 * time.Minute
)

func cmdAgentMissionWatch(args []string) int {
	fs := newFlagSet("agent mission watch", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, missionTasksUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	return (&missionWatch{client: client, id: fs.Arg(0), retry: missionWatchRetry, patience: missionWatchPatience}).run(ctx)
}

type missionWatch struct {
	client          *api.Client
	id              string
	spent           int64
	retry, patience time.Duration
}

func (w *missionWatch) run(ctx context.Context) int {
	// The cursor comes first: what happens while the tasks are read is
	// printed again rather than missed.
	var start api.AgentMissionFeed
	err := w.try(ctx, func() (err error) {
		start, err = w.client.GetAgentMissionFeed(ctx, w.id, api.AgentMissionFeedLatest, 0)
		return err
	})
	if err == nil {
		err = w.overview(ctx)
	}
	next := start.Next
	for err == nil {
		var page api.AgentMissionFeed
		err = w.try(ctx, func() (err error) {
			page, err = w.client.GetAgentMissionFeed(ctx, w.id, next, api.AgentMissionFeedMaxWaitSeconds)
			return err
		})
		if err != nil {
			break
		}
		next = page.Next
		for _, i := range page.Items {
			if err := w.item(i); err != nil {
				return printErr("Could not print the mission", err)
			}
		}
		if len(page.Items) == 0 && page.MissionState != "open" {
			return w.ended(ctx)
		}
		err = w.spend(ctx)
	}
	if ctx.Err() != nil {
		return 130
	}
	return printErr("Could not follow the mission", err)
}

// try repeats a read that failed for a passing reason.
func (w *missionWatch) try(ctx context.Context, read func() error) error {
	for start := time.Now(); ; {
		err := read()
		var problem *api.APIError
		if err == nil || ctx.Err() != nil || time.Since(start) > w.patience ||
			errors.As(err, &problem) && problem.Problem.Status < 500 && problem.Problem.Status != http.StatusTooManyRequests {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.retry):
		}
	}
}

func (w *missionWatch) mission(ctx context.Context) (m api.AgentMission, err error) {
	return m, w.try(ctx, func() (err error) {
		m, err = w.client.GetAgentMission(ctx, w.id)
		return err
	})
}

// overview prints the mission's tasks and the questions that wait for an
// answer. Scripts get only what happens.
func (w *missionWatch) overview(ctx context.Context) error {
	m, err := w.mission(ctx)
	if err != nil {
		return err
	}
	w.spent = m.SpentMillicents
	if jsonOutput {
		return nil
	}
	printAgentMission(m)
	var all api.AgentMissionTaskList
	for after := 0; ; after = all.NextAfter {
		var page api.AgentMissionTaskList
		if err := w.try(ctx, func() (err error) {
			page, err = w.client.ListAgentMissionTasks(ctx, w.id, "", nil, after)
			return err
		}); err != nil {
			return err
		}
		all.Items, all.NextAfter = append(all.Items, page.Items...), page.NextAfter
		if page.NextAfter <= after {
			break
		}
	}
	all.NextAfter = 0
	printMissionTasks(all)
	for _, t := range all.Items {
		if t.State != "blocked" {
			continue
		}
		var thread []api.AgentMissionTaskMessage
		if err := w.try(ctx, func() (err error) {
			thread, err = newestMissionMessages(ctx, w.client, w.id, t.Number)
			return err
		}); err != nil {
			return err
		}
		for i := len(thread) - 1; i >= 0; i-- {
			if thread[i].Kind == "question" {
				w.question(thread[i])
				break
			}
		}
	}
	return nil
}

func (w *missionWatch) question(m api.AgentMissionTaskMessage) {
	printTaskMessage(m)
	_, _ = fmt.Fprintf(osStdout, "    Answer: gregale agent mission task answer %s %d --message \"…\"\n", w.id, m.Task)
}

func (w *missionWatch) item(i api.AgentMissionFeedItem) error {
	switch {
	case jsonOutput:
		return writeNDJSON([]api.AgentMissionFeedItem{i})
	case i.Message != nil && i.Message.Kind == "question":
		w.question(*i.Message)
	default:
		printMissionFeedItem(i)
	}
	return nil
}

// spend prints the mission's spend when it changed by a cent.
func (w *missionWatch) spend(ctx context.Context) error {
	if jsonOutput {
		return nil
	}
	m, err := w.mission(ctx)
	if err != nil || m.SpentMillicents/api.MillicentsPerCent == w.spent/api.MillicentsPerCent {
		return err
	}
	w.spent = m.SpentMillicents
	_, _ = fmt.Fprintf(osStdout, "%s  mission  spent %s of %s\n", time.Now().UTC().Format(time.RFC3339), centsUSD(m.SpentMillicents/api.MillicentsPerCent), centsUSD(m.BudgetCents))
	return nil
}

func (w *missionWatch) ended(ctx context.Context) int {
	m, err := w.mission(ctx)
	if err != nil {
		return printErr("Could not read the mission", err)
	}
	code := 0
	if m.State != "finished" {
		code = 1
	}
	if jsonOutput {
		if err := writeNDJSON([]map[string]any{{"mission": m}}); err != nil {
			return jsonOut(err)
		}
		return code
	}
	_, _ = fmt.Fprintf(osStdout, "The mission is %s. It spent %s of %s.\n", m.State, centsUSD(m.SpentMillicents/api.MillicentsPerCent), centsUSD(m.BudgetCents))
	return code
}
