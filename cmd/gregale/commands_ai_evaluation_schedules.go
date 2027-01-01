// commands_ai_evaluation_schedules.go — `gregale ai evaluate --every`
// (ADR-20261223220000): repeat an evaluation on newly captured calls.

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func scheduleAIEvaluation(routeID string, position int, every time.Duration, req api.PutOutboundAIEvaluationScheduleRequest) int {
	hours := int(every / time.Hour)
	req.EveryHours = &hours
	if every%time.Hour != 0 || !req.Valid(position) {
		return printErr("Invalid evaluation schedule", errors.New(aiEvaluateUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	schedule, err := client.PutOutboundAIEvaluationSchedule(context.Background(), routeID, position, req)
	if err != nil {
		return printErr("Could not schedule the evaluation", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(schedule))
	}
	_, _ = fmt.Fprintf(osStdout, "Target %d of route %s is evaluated every %dh, up to %d calls each time; next run %s\n",
		schedule.Target, schedule.RouteID, schedule.EveryHours, schedule.SampleSize, aiScheduleNext(schedule))
	return 0
}

func cmdAIEvaluateSchedules(action string, args []string) int {
	fs := newFlagSet("ai evaluate "+action, flag.ContinueOnError)
	position := 0
	if action == "unschedule" {
		fs.IntVar(&position, "position", 0, "the route target (2 to 5) to stop evaluating")
	}
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || (action == "unschedule" && position < 2) {
		return printErr("Invalid ai evaluate arguments", errors.New(aiEvaluateUsage))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if action == "unschedule" {
		if err := client.DeleteOutboundAIEvaluationSchedule(context.Background(), fs.Arg(0), position); err != nil {
			return printErr("Could not stop the schedule", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"route_id": fs.Arg(0), "target": position, "deleted": true}))
		}
		_, _ = fmt.Fprintf(osStdout, "Target %d of route %s is no longer evaluated on a schedule\n", position, fs.Arg(0))
		return 0
	}
	list, err := client.ListOutboundAIEvaluationSchedules(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not list evaluation schedules", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no evaluation schedules)")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TARGET\tEVERY\tSAMPLE\tNEXT\tLAST EVALUATION\tNOTE")
	for _, s := range list.Items {
		last, note := "-", "-"
		if s.LastEvaluationID != nil {
			last = *s.LastEvaluationID
		}
		switch {
		case s.PausedReason != nil:
			note = "paused: " + *s.PausedReason
		case s.SkipReason != nil:
			note = "last run skipped: " + *s.SkipReason
		}
		_, _ = fmt.Fprintf(tw, "%d\t%dh\t%d\t%s\t%s\t%s\n", s.Target, s.EveryHours, s.SampleSize, aiScheduleNext(s), last, note)
	}
	_ = tw.Flush()
	return 0
}

func aiScheduleNext(s api.OutboundAIEvaluationSchedule) string {
	if s.NextRunAt == nil {
		return "-"
	}
	return s.NextRunAt.UTC().Format(time.RFC3339)
}
