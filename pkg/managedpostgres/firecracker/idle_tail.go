package firecracker

import (
	"context"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.IdleTailReporter = (*Provider)(nil)

// restartGap separates a restart (a resize, a move, a recovery) from a park
// that a client's next connection ends.
const restartGap = 5 * time.Second

// IdleTail reports the window's starts and suspends from schedd's usage
// ledger, and the idle time before its suspends. A run that lasted at least
// the idle timeout and was not restarted ended idle; one parked early to make
// room for another database is counted as if it had waited the full timeout.
// It sends one request.
func (p *Provider) IdleTail(ctx context.Context, providerResourceID string, window managedpostgres.UsageWindow, maxRequests int) (managedpostgres.IdleTail, []managedpostgres.ComputeEvent, error) {
	if providerResourceID == "" || window.From.IsZero() || !window.To.After(window.From) || maxRequests < 1 {
		return managedpostgres.IdleTail{}, nil, managedpostgres.ErrInvalid
	}
	tail := managedpostgres.IdleTail{Requests: 1}
	resp, err := p.scheduler.DatabaseComputeRuns(ctx, &scheddpb.DatabaseUsageRequest{
		DatabaseId: providerResourceID, From: timestamppb.New(window.From), To: timestamppb.New(window.To),
	})
	if status.Code(err) == codes.Unimplemented {
		return tail, nil, managedpostgres.ErrUnsupported // a schedd that predates it
	}
	if err != nil {
		return tail, nil, providerError(err)
	}
	idle := time.Duration(resp.GetIdleTimeoutSeconds()) * time.Second
	runs := resp.GetRuns()
	var events []managedpostgres.ComputeEvent
	var idleUnits time.Duration
	for i, run := range runs {
		start := run.GetStartedAt().AsTime()
		if inWindow(start, window) {
			events = append(events, computeEvent(managedpostgres.ComputeEventStart, start))
		}
		if run.GetEndedAt() == nil {
			continue
		}
		end := run.GetEndedAt().AsTime()
		if inWindow(end, window) {
			events = append(events, computeEvent(managedpostgres.ComputeEventSuspend, end))
		}
		restarted := i+1 < len(runs) && runs[i+1].GetStartedAt().AsTime().Sub(end) <= restartGap
		if idle <= 0 || restarted || end.Sub(start) < idle {
			continue
		}
		if inWindow(end, window) {
			tail.Suspends++
		}
		idleUnits += overlap(end.Add(-idle), end, window) * time.Duration(run.GetComputeUnits())
	}
	tail.ComputeUnitSeconds = int64(idleUnits.Round(time.Second) / time.Second)
	return tail, events, nil
}

func inWindow(at time.Time, window managedpostgres.UsageWindow) bool {
	return !at.Before(window.From) && at.Before(window.To)
}

// overlap is how much of [from, to) lies inside the window.
func overlap(from, to time.Time, window managedpostgres.UsageWindow) time.Duration {
	if from.Before(window.From) {
		from = window.From
	}
	if to.After(window.To) {
		to = window.To
	}
	return max(0, to.Sub(from))
}

// computeEvent names an event by its instant: a database's VM starts and
// stops one at a time, and the ledger never changes a past instant.
func computeEvent(kind managedpostgres.ComputeEventKind, at time.Time) managedpostgres.ComputeEvent {
	return managedpostgres.ComputeEvent{OperationID: string(kind) + "-" + strconv.FormatInt(at.UnixMicro(), 10), Kind: kind, At: at}
}
