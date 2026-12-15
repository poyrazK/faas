package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const (
	postgresIncidentWatchDefaultInterval = 5 * time.Second
	postgresIncidentWatchDefaultTimeout  = 2 * time.Minute
)

type postgresIncidentWatchOptions struct {
	interval, timeout time.Duration
}

type postgresIncidentWatchEvent struct {
	SchemaVersion int                                     `json:"schema_version"`
	Type          string                                  `json:"type"`
	ObservedAt    time.Time                               `json:"observed_at"`
	DatabaseID    string                                  `json:"database_id"`
	App           string                                  `json:"app"`
	Scope         string                                  `json:"scope"`
	Organization  string                                  `json:"organization,omitempty"`
	LivePressure  *postgresdiagnosis.IncidentLivePressure `json:"live_pressure"`
}

func validatePostgresIncidentWatch(fs *flag.FlagSet, watch bool, options postgresIncidentWatchOptions) error {
	switch {
	case !watch && (flagWasSet(fs, "interval") || flagWasSet(fs, "timeout")):
		return errors.New("--interval and --timeout require --watch")
	case !watch:
		return nil
	case flagWasSet(fs, "since") || flagWasSet(fs, "promotion"):
		return errors.New("--watch samples live locks and cannot be combined with --since or --promotion")
	case options.interval < time.Second || options.interval > time.Minute:
		return errors.New("--interval must be between 1s and 1m")
	case options.timeout <= 0 || options.timeout > 30*time.Minute:
		return errors.New("--timeout must be positive and at most 30m")
	default:
		return nil
	}
}

func cmdPostgresIncidentWatch(client *Client, slug, scope, ref string, options postgresIncidentWatchOptions) int {
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, options.timeout)
	defer cancel()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, scope, ref)
	if err != nil {
		if ctx.Err() != nil {
			return postgresIncidentWatchExitCode(ctx.Err())
		}
		return printErr("Could not select the incident target", err)
	}
	err = runPostgresIncidentWatch(ctx, target, options.interval, func(ctx context.Context) *postgresdiagnosis.IncidentLivePressure {
		return postgresdiagnosis.ReadIncidentLivePressure(ctx, client, target, true)
	}, func(event postgresIncidentWatchEvent) error {
		if jsonOutput {
			return json.NewEncoder(osStdout).Encode(event)
		}
		return renderPostgresIncidentWatchEvent(osStdout, event)
	})
	return postgresIncidentWatchExitCode(err)
}

func postgresIncidentWatchExitCode(err error) int {
	switch {
	case errors.Is(err, context.Canceled):
		return 130
	case errors.Is(err, context.DeadlineExceeded):
		_, _ = fmt.Fprintln(os.Stderr, "PostgreSQL incident watch duration elapsed.")
		return 124
	case err != nil:
		return printErr("PostgreSQL incident watch stopped", err)
	default:
		return 0
	}
}

func runPostgresIncidentWatch(ctx context.Context, target postgresdiagnosis.IncidentTarget, interval time.Duration,
	collect func(context.Context) *postgresdiagnosis.IncidentLivePressure, emit func(postgresIncidentWatchEvent) error,
) error {
	var previous *postgresdiagnosis.IncidentLivePressure
	var unavailableCode string
	for ctx.Err() == nil {
		pressure := collect(ctx)
		if err := ctx.Err(); err != nil {
			return err
		}
		var kind string
		switch pressure.Status {
		case "observed":
			kind = postgresIncidentLockChange(previous, pressure)
			if kind == "" && unavailableCode != "" {
				kind = "sample_recovered"
			}
			previous, unavailableCode = pressure, ""
		case "parked":
			kind = "database_parked"
		default:
			if unavailableCode != pressure.Code {
				kind = "sample_unavailable"
			}
			unavailableCode = pressure.Code
		}
		if kind != "" {
			event := postgresIncidentWatchEvent{
				SchemaVersion: 1, Type: kind, ObservedAt: time.Now().UTC(), DatabaseID: target.DatabaseID,
				App: target.App, Scope: target.Scope, Organization: target.Organization, LivePressure: pressure,
			}
			if err := emit(event); err != nil {
				return err
			}
		}
		if pressure.Status == "parked" {
			return nil
		}
		switch pressure.Code {
		case "live_pressure_access_required":
			return errors.New("live diagnostics require account-wide PostgreSQL read access")
		case "live_pressure_unsupported":
			return errors.New("live diagnostics are unavailable for this PostgreSQL provider")
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

func postgresIncidentLockChange(previous, current *postgresdiagnosis.IncidentLivePressure) string {
	if previous == nil {
		return "snapshot"
	}
	before, after := previous.Transactions.LockWaits, current.Transactions.LockWaits
	switch {
	case before == 0 && after > 0:
		return "lock_waits_started"
	case before > 0 && after == 0:
		return "lock_waits_cleared"
	case after > 0 && (before != after || !reflect.DeepEqual(postgresIncidentWatchGraph(previous.LockDetails), postgresIncidentWatchGraph(current.LockDetails))):
		return "lock_chain_changed"
	default:
		return ""
	}
}

// The projection sorts the relationships. Session metadata can change while
// those relationships and their resolved or unresolved endpoints stay intact.
func postgresIncidentWatchGraph(details *postgresdiagnosis.IncidentLockDetails) *postgresdiagnosis.IncidentLockDetails {
	if details == nil {
		return nil
	}
	graph := *details
	graph.Blockers = slices.Clone(details.Blockers)
	for i := range graph.Blockers {
		graph.Blockers[i].Session = postgresdiagnosis.IncidentLockSession{}
	}
	return &graph
}

func renderPostgresIncidentWatchEvent(w io.Writer, event postgresIncidentWatchEvent) error {
	var out bytes.Buffer
	_, _ = fmt.Fprintf(&out, "[%s] ", event.ObservedAt.Format(time.RFC3339))
	pressure := event.LivePressure
	switch event.Type {
	case "database_parked":
		_, _ = fmt.Fprintln(&out, "Database parked. Watch ended.")
	case "sample_unavailable":
		_, _ = fmt.Fprintf(&out, "Live lock sample unavailable (%s).\n", pressure.Code)
	default:
		message := "Initial lock sample"
		switch event.Type {
		case "lock_waits_started":
			message = "Lock waits observed"
		case "lock_waits_cleared":
			message = "Lock waits cleared"
		case "lock_chain_changed":
			message = "Lock waits or blocker chains changed"
		case "sample_recovered":
			message = "Live lock sample available again"
		}
		_, _ = fmt.Fprintf(&out, "%s · %d waiting\n", message, pressure.Transactions.LockWaits)
		if pressure.LockDetails != nil && pressure.Transactions.LockWaits > 0 {
			renderIncidentLockDetails(&out, *pressure.LockDetails)
		}
	}
	_, err := out.WriteTo(w)
	return err
}
