package receivers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type consumerTelemetryStore struct {
	account    state.Account
	inserted   []sqlc.InsertRequestTelemetryParams
	eventIDs   []string
	usage      []state.APIConsumerUsageEvent
	journal    []state.RequestIDJournalEntry
	journalErr error
	members    []state.APIConsumerMemberUsageDay
}

func (s *consumerTelemetryStore) AddAPIConsumerMemberUsage(_ context.Context, _ string, u state.APIConsumerMemberUsageDay) error {
	s.members = append(s.members, u)
	return nil
}

// adr: 20261209184216 — an applied event with a member rolls into the
// member's day once; a redelivery and a memberless event add nothing.
func TestConsumerUsageRollsUpTeamMember(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	window := time.Date(2026, 12, 16, 23, 59, 0, 0, time.UTC)
	event := &apidpb.ConsumerUsageEvent{
		EventId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(), ConsumerId: uuid.NewString(),
		MemberId: uuid.NewString(), WindowStartUnixMs: window.UnixMilli(), RequestCount: 1, ErrorCount: 1, BillableUnits: 1,
	}
	for range 2 {
		if _, err := receiver.RecordConsumerUsage(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	solo := proto.Clone(event).(*apidpb.ConsumerUsageEvent)
	solo.EventId, solo.MemberId = uuid.NewString(), ""
	if _, err := receiver.RecordConsumerUsage(context.Background(), solo); err != nil {
		t.Fatal(err)
	}
	if len(store.members) != 1 {
		t.Fatalf("member days = %+v, want one", store.members)
	}
	if u := store.members[0]; u.ConsumerID != event.ConsumerId || u.MemberID != event.MemberId || !u.Day.Equal(window) ||
		u.Requests != 1 || u.Errors != 1 || u.BillableUnits != 1 {
		t.Fatalf("member day = %+v", u)
	}
}

func TestRequestIDJournalPersistsIndependentlyOfTelemetryKillSwitch(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	store := &consumerTelemetryStore{account: state.Account{ID: accountID, Plan: api.PlanPro}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	now := time.Now().UTC().Truncate(time.Millisecond)
	request := &apidpb.RecordRequestIDJournalRequest{
		RecordId: uuid.NewString(), AccountId: accountID, AppId: appID,
		RequestId: "public-correlation-id", TraceId: "4bf92f3577b34da6a3ce929d0e0e4736",
		ReceivedAtUnixMs: now.UnixMilli(),
	}
	receipt, err := receiver.RecordRequestIDJournal(context.Background(), request)
	if err != nil || !receipt.GetRecorded() {
		t.Fatalf("journal receipt=%v err=%v", receipt, err)
	}
	if len(store.journal) != 1 {
		t.Fatalf("journal entries=%d, want 1", len(store.journal))
	}
	entry := store.journal[0]
	if entry.RequestID != request.RequestId || entry.TraceID != request.TraceId || entry.AccountID != accountID || entry.AppID != appID {
		t.Fatalf("journal entry=%+v", entry)
	}
	if want := now.Add(7 * 24 * time.Hour); !entry.ExpiresAt.Equal(want) {
		t.Fatalf("expiry=%s, want %s", entry.ExpiresAt, want)
	}
}

func TestRequestIDJournalFreePlanDoesNotPersist(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanFree}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	receipt, err := receiver.RecordRequestIDJournal(context.Background(), &apidpb.RecordRequestIDJournalRequest{
		RecordId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(),
		RequestId: "free-request-id", ReceivedAtUnixMs: time.Now().UTC().UnixMilli(),
	})
	if err != nil || receipt.GetRecorded() || len(store.journal) != 0 {
		t.Fatalf("receipt=%v journal=%+v err=%v", receipt, store.journal, err)
	}
}

func TestRequestIDJournalRejectsMalformedIdentifiersAndFailsClosed(t *testing.T) {
	accountID, appID := uuid.NewString(), uuid.NewString()
	valid := &apidpb.RecordRequestIDJournalRequest{
		RecordId: uuid.NewString(), AccountId: accountID, AppId: appID,
		RequestId: "public-id", TraceId: "4bf92f3577b34da6a3ce929d0e0e4736",
		ReceivedAtUnixMs: time.Now().UTC().UnixMilli(),
	}
	for _, mutate := range []func(*apidpb.RecordRequestIDJournalRequest){
		func(r *apidpb.RecordRequestIDJournalRequest) { r.RequestId = strings.Repeat("x", 129) },
		func(r *apidpb.RecordRequestIDJournalRequest) { r.RequestId = "bad\nvalue" },
		func(r *apidpb.RecordRequestIDJournalRequest) { r.TraceId = "not-a-trace-id" },
		func(r *apidpb.RecordRequestIDJournalRequest) {
			r.ReceivedAtUnixMs = time.Now().Add(2 * time.Minute).UnixMilli()
		},
	} {
		request := proto.Clone(valid).(*apidpb.RecordRequestIDJournalRequest)
		mutate(request)
		receiver := NewRequestTelemetryReceiver(&consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}, nil, nil, false)
		if _, err := receiver.RecordRequestIDJournal(context.Background(), request); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("malformed request error=%v, want InvalidArgument", err)
		}
	}

	dbErr := errors.New("journal database unavailable")
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}, journalErr: dbErr}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	if _, err := receiver.RecordRequestIDJournal(context.Background(), valid); status.Code(err) != codes.Unavailable {
		t.Fatalf("journal write error=%v, want Unavailable", err)
	}
}

func TestConsumerUsageReceiptIndependentOfDebuggerAndIdempotent(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanFree}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	event := &apidpb.ConsumerUsageEvent{
		EventId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(),
		ConsumerId: uuid.NewString(), PlatformTenantId: uuid.NewString(),
		WindowStartUnixMs: time.Date(2026, 9, 24, 12, 34, 0, 0, time.UTC).UnixMilli(),
		RequestCount:      1, BillableUnits: 1, SubjectHash: api.SubjectHash("user-1"),
	}
	first, err := receiver.RecordConsumerUsage(context.Background(), event)
	if err != nil || !first.GetApplied() || !first.GetSurfaceAttributionSupported() {
		t.Fatalf("first receipt=%v err=%v", first, err)
	}
	second, err := receiver.RecordConsumerUsage(context.Background(), event)
	if err != nil || second.GetApplied() || !second.GetSurfaceAttributionSupported() {
		t.Fatalf("duplicate receipt=%v err=%v", second, err)
	}
	if len(store.usage) != 1 || store.usage[0].PlatformTenantID != event.GetPlatformTenantId() ||
		store.usage[0].SubjectHash != event.GetSubjectHash() {
		t.Fatalf("usage=%+v", store.usage)
	}
}

// adr: 239
func TestConsumerUsageReceiptSupportsAnonymousTenantSurface(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	event := &apidpb.ConsumerUsageEvent{EventId: uuid.NewString(), AccountId: uuid.NewString(),
		AppId: uuid.NewString(), PlatformTenantId: uuid.NewString(), PlatformTenantSurfaceId: uuid.NewString(),
		WindowStartUnixMs: time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC).UnixMilli(),
		RequestCount:      1, BillableUnits: 1}
	receipt, err := receiver.RecordConsumerUsage(context.Background(), event)
	if err != nil || !receipt.GetApplied() || !receipt.GetSurfaceAttributionSupported() || len(store.usage) != 1 ||
		store.usage[0].ConsumerKey != state.AnonymousConsumerKey || store.usage[0].PlatformTenantSurfaceID != event.PlatformTenantSurfaceId {
		t.Fatalf("surface receipt=%+v usage=%+v err=%v", receipt, store.usage, err)
	}
	event.ConsumerId = uuid.NewString()
	event.EventId = uuid.NewString()
	if _, err := receiver.RecordConsumerUsage(context.Background(), event); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("mixed consumer/surface event err=%v", err)
	}
}

func TestConsumerUsageRejectsMalformedEventWithoutAcknowledgement(t *testing.T) {
	store := &consumerTelemetryStore{}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	_, err := receiver.RecordConsumerUsage(context.Background(), &apidpb.ConsumerUsageEvent{EventId: "not-a-uuid"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("code=%v err=%v", status.Code(err), err)
	}
	if len(store.usage) != 0 {
		t.Fatal("malformed event was recorded")
	}
}

func TestConsumerUsageAuditReceiptRequiresEvidence(t *testing.T) {
	store := &consumerTelemetryStore{}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	event := &apidpb.ConsumerUsageEvent{
		EventId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(),
		WindowStartUnixMs: time.Now().UTC().Truncate(time.Minute).UnixMilli(),
		RequestCount:      1, BillableUnits: 1,
		Audit: &apidpb.RequestAuditEvidence{
			RouteTemplate: "GET /orders/{id}", Method: "GET", HttpStatus: 200,
			LatencyMs: 12, OccurredAtUnixMs: time.Now().UTC().UnixMilli(),
		},
	}
	receipt, err := receiver.RecordConsumerUsage(context.Background(), event)
	if err != nil || !receipt.GetAuditRecorded() || len(store.usage) != 1 || store.usage[0].Audit == nil {
		t.Fatalf("audit receipt=%+v usage=%+v err=%v", receipt, store.usage, err)
	}
}

func TestConsumerUsageDiscoveryReceiptWithoutAudit(t *testing.T) {
	store := &consumerTelemetryStore{}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, false)
	now := time.Now().UTC()
	event := &apidpb.ConsumerUsageEvent{
		EventId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(),
		WindowStartUnixMs: now.Truncate(time.Minute).UnixMilli(), RequestCount: 1, BillableUnits: 1,
		DiscoveredRoute: "GET /profiles/{id}", DiscoveredAtUnixMs: now.UnixMilli(),
	}
	receipt, err := receiver.RecordConsumerUsage(context.Background(), event)
	if err != nil || !receipt.GetDiscoveryRecorded() || receipt.GetAuditRecorded() || len(store.usage) != 1 || store.usage[0].DiscoveredRoute != event.DiscoveredRoute {
		t.Fatalf("discovery receipt=%+v usage=%+v err=%v", receipt, store.usage, err)
	}
}

func TestOutboxedDebuggerRowDoesNotWriteSecondUsageFact(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
	receiver := NewRequestTelemetryReceiver(store, nil, nil, true)
	req := &apidpb.IncrementRequestTelemetryRequest{
		EventId: uuid.NewString(), AccountId: uuid.NewString(), AppId: uuid.NewString(),
		DeploymentId: uuid.NewString(), RouteTemplate: "GET /v1/items", Method: "GET",
		HttpStatus: 200, LatencyMs: 10, ReceivedAtUnixMs: time.Now().UTC().UnixMilli(),
		Count: 2, UsageOutboxed: true,
	}
	out := receiver.HandleOne(context.Background(), req)
	if out.GetOutcome() != RtOutcomeInserted {
		t.Fatalf("outcome=%q", out.GetOutcome())
	}
	if len(store.usage) != 0 {
		t.Fatalf("debugger wrote usage=%+v", store.usage)
	}
	if len(store.inserted) != 1 {
		t.Fatalf("debugger rows=%d", len(store.inserted))
	}
}

func (s *consumerTelemetryStore) AccountByID(context.Context, string) (state.Account, error) {
	return s.account, nil
}

func (s *consumerTelemetryStore) InsertRequestTelemetryWithLogEvent(_ context.Context, arg sqlc.InsertRequestTelemetryParams, eventID string) error {
	s.inserted = append(s.inserted, arg)
	s.eventIDs = append(s.eventIDs, eventID)
	return nil
}

func (s *consumerTelemetryStore) RecordRequestIDJournal(_ context.Context, entry state.RequestIDJournalEntry) error {
	if s.journalErr != nil {
		return s.journalErr
	}
	s.journal = append(s.journal, entry)
	return nil
}

func (s *consumerTelemetryStore) RecordAPIConsumerUsage(_ context.Context, event state.APIConsumerUsageEvent) (bool, error) {
	for _, existing := range s.usage {
		if existing.EventID == event.EventID {
			return false, nil
		}
	}
	s.usage = append(s.usage, event)
	return true, nil
}

func TestRequestTelemetryReceiverPersistsConsumerID(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
	r := NewRequestTelemetryReceiver(store, nil, nil, true)
	accountID, appID, deploymentID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	consumerID, tenantID := uuid.NewString(), uuid.NewString()

	out := r.HandleOne(context.Background(), &apidpb.IncrementRequestTelemetryRequest{
		AccountId: accountID, AppId: appID, DeploymentId: deploymentID,
		RouteTemplate: "GET /v1/usage", Method: "GET", HttpStatus: 200,
		LatencyMs: 20, ReceivedAtUnixMs: 1, ConsumerId: consumerID, PlatformTenantId: tenantID,
	})
	if out.GetOutcome() != RtOutcomeInserted {
		t.Fatalf("outcome = %q, want %q", out.GetOutcome(), RtOutcomeInserted)
	}
	if len(store.inserted) != 1 {
		t.Fatalf("insert count = %d, want 1", len(store.inserted))
	}
	if got := store.inserted[0].ConsumerID.String(); got != consumerID {
		t.Fatalf("ConsumerID = %q, want %q", got, consumerID)
	}
	if got := uuid.UUID(store.inserted[0].PlatformTenantID.Bytes).String(); !store.inserted[0].PlatformTenantID.Valid || got != tenantID {
		t.Fatalf("PlatformTenantID = %q (valid=%t), want %q", got, store.inserted[0].PlatformTenantID.Valid, tenantID)
	}
	if _, err := uuid.Parse(store.eventIDs[0]); err != nil {
		t.Fatalf("log event id %q is not a UUID: %v", store.eventIDs[0], err)
	}
}

func TestRequestTelemetryReceiverRejectsMalformedConsumerID(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}
	r := NewRequestTelemetryReceiver(store, nil, nil, true)
	out := r.HandleOne(context.Background(), &apidpb.IncrementRequestTelemetryRequest{
		AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(),
		RouteTemplate: "GET /v1/usage", Method: "GET", HttpStatus: 200,
		LatencyMs: 20, ReceivedAtUnixMs: 1, ConsumerId: "not-a-uuid",
	})
	if out.GetOutcome() != rtOutcomeInvalid {
		t.Fatalf("outcome = %q, want %q", out.GetOutcome(), rtOutcomeInvalid)
	}
	if len(store.inserted) != 0 {
		t.Fatal("malformed consumer identity must not reach the database")
	}
}

func TestRequestTelemetryReceiverRecordsDurableConsumerUsageBeforeTelemetryGate(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanFree}}
	r := NewRequestTelemetryReceiver(store, nil, nil, true)
	accountID, appID, deploymentID, eventID, consumerID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	req := &apidpb.IncrementRequestTelemetryRequest{
		AccountId: accountID, AppId: appID, DeploymentId: deploymentID,
		RouteTemplate: "GET /v1/usage", Method: "GET", HttpStatus: 503,
		LatencyMs: 20, ReceivedAtUnixMs: time.Date(2026, 9, 11, 12, 34, 10, 0, time.UTC).UnixMilli(),
		ConsumerId: consumerID, Count: 2, EventId: eventID,
	}
	first := r.HandleOne(context.Background(), req)
	if first.GetOutcome() != rtOutcomeNotRetained {
		t.Fatalf("first outcome = %q, want %q for Free debug telemetry", first.GetOutcome(), rtOutcomeNotRetained)
	}
	if len(store.usage) != 1 || store.usage[0].RequestCount != 2 || store.usage[0].ErrorCount != 2 || store.usage[0].ConsumerKey != consumerID {
		t.Fatalf("usage = %#v, want one consumer event with 2 requests and 2 errors", store.usage)
	}
	second := r.HandleOne(context.Background(), req)
	if second.GetOutcome() != rtOutcomeNotRetained || len(store.usage) != 1 {
		t.Fatalf("retry outcome/usage = %q/%d, want not_retained/1", second.GetOutcome(), len(store.usage))
	}
}

func TestRequestTelemetryReceiverPreservesPlatformTenantSnapshot(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanFree}}
	r := NewRequestTelemetryReceiver(store, nil, nil, true)
	tenantID := uuid.NewString()
	req := &apidpb.IncrementRequestTelemetryRequest{
		AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(),
		ConsumerId: uuid.NewString(), PlatformTenantId: tenantID, EventId: uuid.NewString(),
		RouteTemplate: "GET /", Method: "GET", HttpStatus: 200,
		LatencyMs: 1, ReceivedAtUnixMs: time.Now().UnixMilli(),
	}
	if got := r.HandleOne(context.Background(), req).GetOutcome(); got != rtOutcomeNotRetained {
		t.Fatalf("outcome = %q, want not_retained after durable usage", got)
	}
	if len(store.usage) != 1 || store.usage[0].PlatformTenantID != tenantID {
		t.Fatalf("usage lost immutable tenant snapshot: %+v", store.usage)
	}
	for _, tc := range []struct{ name, consumerID, tenantID string }{
		{"anonymous", "", uuid.NewString()},
		{"malformed", uuid.NewString(), "not-a-uuid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := proto.Clone(req).(*apidpb.IncrementRequestTelemetryRequest)
			invalid.EventId = uuid.NewString()
			invalid.ConsumerId, invalid.PlatformTenantId = tc.consumerID, tc.tenantID
			if got := r.HandleOne(context.Background(), invalid).GetOutcome(); got != rtOutcomeInvalid || len(store.usage) != 1 {
				t.Fatalf("invalid attribution outcome=%q usage=%+v", got, store.usage)
			}
		})
	}
}

func TestRequestTelemetryLegacyEventIDSeparatesTenantTransition(t *testing.T) {
	store := &consumerTelemetryStore{account: state.Account{Plan: api.PlanFree}}
	r := NewRequestTelemetryReceiver(store, nil, nil, true)
	req := &apidpb.IncrementRequestTelemetryRequest{
		AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(),
		ConsumerId: uuid.NewString(), RouteTemplate: "GET /", Method: "GET", HttpStatus: 200,
		LatencyMs: 1, ReceivedAtUnixMs: time.Now().UnixMilli(),
	}
	_ = r.HandleOne(context.Background(), req)
	linked := proto.Clone(req).(*apidpb.IncrementRequestTelemetryRequest)
	linked.PlatformTenantId = uuid.NewString()
	_ = r.HandleOne(context.Background(), linked)
	if len(store.usage) != 2 || store.usage[0].EventID == store.usage[1].EventID ||
		store.usage[0].PlatformTenantID != "" || store.usage[1].PlatformTenantID != linked.PlatformTenantId {
		t.Fatalf("fallback event IDs conflated link transition: %+v", store.usage)
	}
}

// digestingTelemetryStore also implements state.SubjectDigester.
type digestingTelemetryStore struct {
	*consumerTelemetryStore
	calls int
}

func (d *digestingTelemetryStore) SubjectDigest(_ context.Context, _, hash string) ([]byte, error) {
	d.calls++
	return []byte(hash[:32]), nil
}

// adr: 20261209093623 — slice 3c: an exact row with a tenant stores its
// user's digest; a collapsed row or one without a tenant stores none.
func TestRequestTelemetryReceiverStoresSubjectDigest(t *testing.T) {
	hash := api.SubjectHash("user-1")
	for _, tc := range []struct {
		name   string
		tenant bool
		count  int32
		hash   string
		want   bool
	}{
		{"exact row with tenant", true, 1, hash, true},
		{"collapsed row", true, 3, hash, false},
		{"no tenant", false, 1, hash, false},
		{"malformed hash", true, 1, "user-1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &digestingTelemetryStore{consumerTelemetryStore: &consumerTelemetryStore{account: state.Account{Plan: api.PlanPro}}}
			r := NewRequestTelemetryReceiver(store, nil, nil, true)
			req := &apidpb.IncrementRequestTelemetryRequest{AccountId: uuid.NewString(), AppId: uuid.NewString(), DeploymentId: uuid.NewString(),
				RouteTemplate: "GET /v1/usage", Method: "GET", HttpStatus: 200, LatencyMs: 20, ReceivedAtUnixMs: 1,
				ConsumerId: uuid.NewString(), Count: tc.count, SubjectHash: tc.hash}
			if tc.tenant {
				req.PlatformTenantId = uuid.NewString()
			}
			if out := r.HandleOne(context.Background(), req); out.GetOutcome() != RtOutcomeInserted {
				t.Fatalf("outcome = %q", out.GetOutcome())
			}
			got := store.inserted[0].SubjectDigest
			if tc.want != (got != nil) || (tc.want && string(got) != hash[:32]) {
				t.Fatalf("digest = %q, want present %v", got, tc.want)
			}
		})
	}
}
