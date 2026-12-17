package receivers

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
	"github.com/onebox-faas/faas/pkg/routeresources"
	"github.com/onebox-faas/faas/pkg/state"
)

// routeResourceRecorder keeps the rows the receivers store.
type routeResourceRecorder struct {
	mu        sync.Mutex
	resources []state.InstanceResourceMinuteRow
	routes    []state.InstanceRouteMinuteRow
}

func (r *routeResourceRecorder) AddInstanceResourceMinutes(_ context.Context, rows []state.InstanceResourceMinuteRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resources = append(r.resources, rows...)
	return nil
}

func (r *routeResourceRecorder) AddInstanceRouteMinutes(_ context.Context, rows []state.InstanceRouteMinuteRow) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes = append(r.routes, rows...)
	return nil
}

func (r *routeResourceRecorder) InstanceResourceMinutes(context.Context, uuid.UUID, time.Time, time.Time, int) ([]routeresources.InstanceMinute, bool, error) {
	return nil, false, nil
}

func (r *routeResourceRecorder) InstanceRouteMinutes(context.Context, uuid.UUID, time.Time, time.Time, int) ([]routeresources.RouteMinute, bool, error) {
	return nil, false, nil
}

// A purged app's last minutes reach apid after its row is gone. They are
// refused on their own; the batch's other apps keep theirs (prod 2026-12-17:
// the whole batch was answered unavailable and dropped).
func TestRouteResourceMinutesSkipAPurgedApp(t *testing.T) {
	w := newSpansTenancyWorld()
	recorder := &routeResourceRecorder{}
	rr := NewRouteResources(recorder, func(platformflags.Subject) bool { return true })
	minute := time.Now().Truncate(time.Minute).Add(-time.Minute).Unix()
	live, gone := w.companyApp.ID, uuid.NewString()
	ctx := context.Background()

	ingester := NewGuestSpansIngester(w.store, nil, nil).WithRouteResources(rr)
	resource := func(app string) *apidpb.InstanceResourceMinute {
		return &apidpb.InstanceResourceMinute{AccountId: w.creator.ID, AppId: app, DeploymentId: uuid.NewString(),
			InstanceId: "i-" + app[:8], MinuteUnix: minute, Samples: 60, MemStartMb: 100, MemPeakMb: 300, MemEndMb: 200}
	}
	res, err := ingester.ingestResourceMinutes(ctx, &apidpb.IngestInstanceResourceMinutesRequest{
		Minutes: []*apidpb.InstanceResourceMinute{resource(gone), resource(live), resource(gone)}})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetOutcome() != guestSpansAccepted || res.GetAccepted() != 1 || res.GetInvalid() != 2 {
		t.Fatalf("resource minutes: outcome %q accepted %d invalid %d", res.GetOutcome(), res.GetAccepted(), res.GetInvalid())
	}
	if len(recorder.resources) != 1 || recorder.resources[0].AppID.String() != live {
		t.Fatalf("stored resource minutes: %+v", recorder.resources)
	}

	receiver := &requestTelemetryReceiver{plans: newTelemetryPlans(w.store, peraccount.NewLimiter()), routeResources: rr}
	route := func(app string) *apidpb.InstanceRouteMinute {
		return &apidpb.InstanceRouteMinute{AccountId: w.creator.ID, AppId: app, InstanceId: "i-1",
			MinuteUnix: minute, Route: "GET /", Method: "GET", Requests: 3, BusyMs: 5}
	}
	routes, err := receiver.AddInstanceRouteMinutes(ctx, &apidpb.AddInstanceRouteMinutesRequest{
		Rows: []*apidpb.InstanceRouteMinute{route(gone), route(live)}})
	if err != nil {
		t.Fatal(err)
	}
	if routes.GetAccepted() != 1 || routes.GetInvalid() != 1 {
		t.Fatalf("route minutes: accepted %d invalid %d", routes.GetAccepted(), routes.GetInvalid())
	}
	if len(recorder.routes) != 1 || recorder.routes[0].AppID.String() != live {
		t.Fatalf("stored route minutes: %+v", recorder.routes)
	}
}
