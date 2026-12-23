package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func cmdSandboxSessionEvents(args []string) int {
	var q api.SandboxEventQuery
	fs := newFlagSet("sandbox session events", flag.ContinueOnError)
	fs.Int64Var(&q.After, "after", 0, "exclusive event cursor")
	fs.StringVar(&q.Service, "service", "", "service name")
	fs.StringVar(&q.Handle, "handle", "", "command handle")
	fs.StringVar(&q.Type, "type", "", "event type")
	fs.IntVar(&q.Limit, "limit", api.SandboxEventPageSize, "page size")
	wait := fs.Duration("wait", 0, "maximum wait per page")
	follow := fs.Bool("follow", false, "follow new events")
	flags, pos := splitArgsForFlags(args, "follow")
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || q.Limit == 0 || *wait < 0 || *wait%time.Millisecond != 0 {
		PrintUsage(os.Stderr, "usage: gregale sandbox session events <id> [--after N] [--service NAME] [--handle HANDLE] [--type TYPE] [--limit N] [--wait DURATION] [--follow]", "sandbox-sessions")
		return 1
	}
	id, err := uuid.Parse(pos[0])
	if err != nil {
		return printErr("Invalid sandbox session ID", err)
	}
	q.WaitMillis = wait.Milliseconds()
	if *follow && q.WaitMillis == 0 {
		q.WaitMillis = api.SandboxEventMaxWaitMillis
	}
	if prob := q.Validate(); prob != nil {
		return printErr("Invalid sandbox event query", prob)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	session, err := openSandboxCommandSession(ctx, client, id.String())
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	for {
		var raw json.RawMessage
		if err := session.call(ctx, http.MethodGet, "/events", q.Values(), nil, &raw); err != nil {
			if ctx.Err() != nil {
				return 0
			}
			if *follow && q.WaitMillis > 0 && sandboxWaitsBusy(err) {
				// Other clients hold every event wait: poll from here on.
				q.WaitMillis = 0
				continue
			}
			return printErr("Could not read sandbox events", err)
		}
		page, err := api.DecodeSandboxEvents(raw, q)
		if err != nil {
			return printErr("Could not read sandbox events", err)
		}
		if err := writeSandboxEvents(page, *follow); err != nil {
			return jsonOut(err)
		}
		if !*follow || ctx.Err() != nil {
			return 0
		}
		q.After = page.NextAfter
		if q.WaitMillis == 0 && len(page.Items) == 0 && !page.HasMore {
			select {
			case <-ctx.Done():
				return 0
			case <-time.After(sandboxLogPollInterval):
			}
		}
	}
}

func writeSandboxEvents(page api.SandboxEventPage, follow bool) error {
	if jsonOutput {
		if follow {
			return json.NewEncoder(osStdout).Encode(page)
		}
		return writeJSON(page)
	}
	if page.Dropped > 0 {
		_, _ = fmt.Fprintf(osStderr, "Sandbox history lost %d events before filtering.\n", page.Dropped)
	}
	for _, e := range page.Items {
		var details string
		if e.ExitCode != nil {
			details += fmt.Sprintf(" exit=%d", *e.ExitCode)
		}
		if e.HTTPStatus != 0 {
			details += fmt.Sprintf(" HTTP %d", e.HTTPStatus)
		}
		if e.Reason != "" {
			details += " " + e.Reason
		}
		if e.Attempt != 0 {
			details += fmt.Sprintf(" attempt=%d", e.Attempt)
		}
		if e.Dependency != "" {
			details += " dependency=" + e.Dependency
		}
		if _, err := fmt.Fprintf(osStdout, "%d\t%s\t%s\t%s\t%s%s\n", e.Sequence, time.UnixMilli(e.AtUnix).UTC().Format(time.RFC3339Nano), e.Type, e.Service, e.Handle, details); err != nil {
			return err
		}
	}
	if !follow {
		_, err := fmt.Fprintf(osStdout, "Next cursor %d\n", page.NextAfter)
		return err
	}
	return nil
}
