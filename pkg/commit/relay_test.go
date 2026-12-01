package commit

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

type acceptFunc func(context.Context, Event) (Receipt, error)

func (f acceptFunc) Accept(ctx context.Context, e Event) (Receipt, error) { return f(ctx, e) }

type retainedPayloadAcceptor struct {
	acceptFunc
	size func(string) int
}

func (a retainedPayloadAcceptor) RetainedPayloadBytes(_ context.Context, id string) (int, error) {
	return a.size(id), nil
}

func TestPostgresRelayBoundsNewPayloadsAndRecoversRetainedIdentity(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	legacy, large, changed, boundary := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, length := range map[string]int{
		legacy: ReceiptPayloadLimit + 5, large: ReceiptPayloadLimit + 5, changed: ReceiptPayloadLimit + 6, boundary: ReceiptPayloadLimit - 2,
	} {
		if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload)
 VALUES ($1::uuid,'order.created',to_jsonb(repeat('a',$2)))`, id, length); err != nil {
			t.Fatal(err)
		}
	}
	receipt := Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}
	accepts := make(map[string]int)
	relay := Relay{Pool: pool, PayloadLimit: ReceiptPayloadLimit, Acceptor: retainedPayloadAcceptor{
		acceptFunc: func(_ context.Context, e Event) (Receipt, error) {
			accepts[e.ID] = len(e.Data)
			if e.ID == legacy && string(e.Data) != `"`+strings.Repeat("a", ReceiptPayloadLimit+5)+`"` {
				t.Fatalf("retained payload did not reach the acceptor intact")
			}
			return receipt, nil
		},
		size: func(id string) int {
			if id == legacy || id == changed {
				return ReceiptPayloadLimit + 7
			}
			return 0
		},
	}}
	n, err := relay.Tick(ctx)
	var permanent *PermanentError
	if n != 2 || !errors.As(err, &permanent) || permanent.Code != "payload_too_large" {
		t.Fatalf("accepted=%d err=%v", n, err)
	}
	if len(accepts) != 2 || accepts[legacy] != ReceiptPayloadLimit+7 || accepts[boundary] != ReceiptPayloadLimit {
		t.Fatalf("acceptor received sizes %v", accepts)
	}
	var blocked int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM gregale_outbox WHERE blocked_code='payload_too_large'
 AND accepted_at IS NULL AND lease_token IS NULL`).Scan(&blocked); err != nil || blocked != 2 {
		t.Fatalf("blocked=%d err=%v", blocked, err)
	}
}

func TestPostgresRelayRecoversEquivalentJSONWithinRetainedSize(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	for _, padding := range []int{ReceiptPayloadLimit - 140, ReceiptPayloadLimit + 20} {
		event := uuid.NewString()
		var retained int
		if err := pool.QueryRow(ctx, `WITH original AS (
 SELECT jsonb_build_object('padding',repeat('x',$1),'scales',jsonb_build_array(1,-2.5,0),
  'text', $3::text) AS payload
 ), retry AS (
 INSERT INTO public.gregale_outbox(event_id,event_type,payload)
 SELECT $2::uuid,'order.created',jsonb_set(payload,'{scales}','[1.0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000,-2.500000,0.00]'::jsonb) FROM original
 RETURNING event_id
 ) SELECT octet_length(payload::text) FROM original,retry`, padding, event, `-20.00 "\" [1.00] café`).Scan(&retained); err != nil {
			t.Fatal(err)
		}
		receipt := Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}
		relay := Relay{Pool: pool, PayloadLimit: ReceiptPayloadLimit, Acceptor: retainedPayloadAcceptor{
			acceptFunc: func(_ context.Context, e Event) (Receipt, error) {
				var matches bool
				err := pool.QueryRow(ctx, `SELECT payload=$1::jsonb FROM public.gregale_outbox WHERE event_id=$2::uuid`, e.Data, event).Scan(&matches)
				if err != nil || !matches || len(e.Data) > retained {
					t.Fatalf("replayed JSON does not match within the retained size: %t %v, %d vs %d", matches, err, len(e.Data), retained)
				}
				return receipt, nil
			},
			size: func(id string) int {
				if id != event {
					t.Fatalf("unexpected size lookup for %s", id)
				}
				return retained
			},
		}}
		if accepted, err := relay.Tick(ctx); err != nil || accepted != 1 {
			t.Fatalf("scale-equivalent replay accepted %d: %v", accepted, err)
		}
	}
}

func TestPostgresRelayOffersClaimedRowsInDueOrder(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	// Insert in reverse physical order, then favor a hash join so RETURNING's
	// row order does not inherit the candidate selection order by accident.
	if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,created_at,next_attempt_at)
		SELECT gen_random_uuid(),'order.created',to_jsonb(n),now()-interval '1 hour'+n*interval '1 second',now()-interval '1 hour'
		FROM generate_series(1,40) AS n ORDER BY n DESC`); err != nil {
		t.Fatal(err)
	}
	cfg := pool.Config()
	cfg.ConnConfig.RuntimeParams["enable_nestloop"] = "off"
	cfg.ConnConfig.RuntimeParams["enable_mergejoin"] = "off"
	ordered, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ordered.Close()
	next := 1
	relay := Relay{Pool: ordered, Acceptor: acceptFunc(func(_ context.Context, event Event) (Receipt, error) {
		got, err := strconv.Atoi(string(event.Data))
		if err != nil || got != next {
			t.Fatalf("event offered in position %d: got %s (%v)", next, event.Data, err)
		}
		next++
		return Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}, nil
	})}
	for _, want := range []int{32, 8, 0} {
		if got, err := relay.Tick(ctx); got != want || err != nil {
			t.Fatalf("claimed batch accepted %d, want %d: %v", got, want, err)
		}
	}
}

func TestPostgresRelayCommitRollbackAndLostAcceptance(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	event := Event{ID: uuid.NewString(), Type: "order.created", Data: []byte(`{"order":"one"}`)}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Insert(ctx, tx, event); err != nil {
		t.Fatal(err)
	}
	calls := 0
	receipt := Receipt{ID: uuid.NewString(), OperationID: uuid.NewString()}
	lost := true
	relay := Relay{Pool: pool, Acceptor: acceptFunc(func(_ context.Context, e Event) (Receipt, error) {
		calls++
		if e.ID != event.ID {
			t.Fatal("event identity changed")
		}
		if lost {
			lost = false
			return Receipt{}, errors.New("response lost after durable acceptance")
		}
		return receipt, nil
	})}
	if n, err := relay.Tick(ctx); err != nil || n != 0 || calls != 0 {
		t.Fatalf("uncommitted event visible: %d %v calls=%d", n, err, calls)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	rolledBack := event
	rolledBack.ID = uuid.NewString()
	tx, err = pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Insert(ctx, tx, rolledBack); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if n, err := relay.Tick(ctx); err == nil || n != 0 {
		t.Fatalf("lost response: %d %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE gregale_outbox SET next_attempt_at=now()-interval '1 second'`); err != nil {
		t.Fatal(err)
	}
	// A new relay instance models restart with no process-local checkpoint.
	recovered := relay
	if n, err := recovered.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("recovery: %d %v", n, err)
	}
	var got Receipt
	if err := pool.QueryRow(ctx, `SELECT receipt_id::text,COALESCE(invocation_id::text,''),COALESCE(operation_id::text,'') FROM gregale_outbox WHERE event_id=$1`, event.ID).Scan(&got.ID, &got.InvocationID, &got.OperationID); err != nil {
		t.Fatal(err)
	}
	if got != receipt || calls != 2 {
		t.Fatalf("checkpoint=%+v calls=%d", got, calls)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM gregale_outbox`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("rollback leaked event: count=%d err=%v", count, err)
	}
	if n, err := recovered.Tick(ctx); err != nil || n != 0 {
		t.Fatalf("accepted event resent: %d %v", n, err)
	}
	backlog, err := recovered.Backlog(ctx)
	if err != nil || backlog.Accepted != 1 || backlog.Pending != 0 || backlog.Blocked != 0 {
		t.Fatalf("backlog: %+v %v", backlog, err)
	}
	live, err := recovered.ObserveBacklog(ctx, time.Now().Add(time.Second))
	if err != nil || live.Pending != 0 || live.Blocked != 0 || live.OldestPending != nil ||
		live.CleanupEligible == nil || *live.CleanupEligible != 1 {
		t.Fatalf("live backlog observation: %+v %v", live, err)
	}
	if n, err := recovered.Cleanup(ctx, time.Now().Add(time.Second), 32); err != nil || n != 1 {
		t.Fatalf("cleanup: %d %v", n, err)
	}
}

func TestPostgresRelayCleanupRechecksSourceBinding(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	source, replacement := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_commit_binding(source_id) VALUES ($1::uuid)`, source); err != nil {
		t.Fatal(err)
	}
	relay := Relay{Pool: pool, SourceID: source}
	if err := QualifySource(ctx, pool, source); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE public.gregale_commit_binding SET source_id=$1::uuid`, replacement); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,accepted_at,receipt_id,operation_id)
 VALUES (gen_random_uuid(),'order.created','{}',now()-interval '1 day',gen_random_uuid(),gen_random_uuid())`); err != nil {
		t.Fatal(err)
	}
	cutoff := time.Now()
	if n, err := relay.Cleanup(ctx, cutoff, 32); n != 0 || !errors.Is(err, ErrSourceBindingChanged) {
		t.Fatalf("cleanup after a changed binding: removed=%d err=%v", n, err)
	}
	relay.SourceID = replacement
	if n, err := relay.Cleanup(ctx, cutoff, 32); n != 1 || err != nil {
		t.Fatalf("cleanup by the new source: removed=%d err=%v", n, err)
	}
}

func TestPostgresRelayBoundsBacklogObservation(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := t.Context()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	total := backlogObservationLimit + 11
	if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_outbox(event_id,event_type,payload,next_attempt_at)
 SELECT gen_random_uuid(),'order.created','{}', now()+interval '1 day' FROM generate_series(1,$1::int)`, total); err != nil {
		t.Fatal(err)
	}
	relay := Relay{Pool: pool}
	cutoff := time.Now()
	bounded, err := relay.ObserveBacklog(ctx, cutoff)
	if err != nil || !bounded.PendingTruncated || bounded.Pending != backlogObservationLimit+1 ||
		bounded.BlockedTruncated || bounded.Blocked != 0 || bounded.OldestPending == nil {
		t.Fatalf("bounded backlog: %+v %v", bounded, err)
	}
	exact, err := relay.Backlog(ctx, cutoff)
	if err != nil || exact.Pending != int64(total) || exact.PendingTruncated {
		t.Fatalf("operator backlog: %+v %v", exact, err)
	}
}

func TestPostgresRelayBlockedReplayAndPendingCleanup(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	event := Event{ID: uuid.NewString(), Type: "bad.event", Data: []byte(`{}`)}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Insert(ctx, tx, event); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	relay := Relay{Pool: pool, Acceptor: acceptFunc(func(context.Context, Event) (Receipt, error) {
		return Receipt{}, &PermanentError{Code: "schema_invalid"}
	})}
	if n, err := relay.Tick(ctx); n != 0 || err == nil {
		t.Fatalf("block: %d %v", n, err)
	}
	b, err := relay.Backlog(ctx)
	if err != nil || b.Blocked != 1 {
		t.Fatalf("backlog: %+v %v", b, err)
	}
	if n, err := relay.Cleanup(ctx, time.Now().Add(time.Hour), 32); err != nil || n != 0 {
		t.Fatalf("deleted unaccepted event: %d %v", n, err)
	}
	source := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO public.gregale_commit_binding(singleton,source_id)
 VALUES(true,$1::uuid)`, source); err != nil {
		t.Fatal(err)
	}
	relay.SourceID = uuid.NewString()
	if ok, err := relay.ReplayBlocked(ctx, event.ID); err == nil || ok {
		t.Fatalf("a relay bound to another source released the block: %v %v", ok, err)
	}
	relay.SourceID = source
	if ok, err := relay.ReplayBlocked(ctx, event.ID); err != nil || !ok {
		t.Fatalf("replay: %v %v", ok, err)
	}
	if ok, err := relay.ReplayBlocked(ctx, event.ID); err != nil || ok {
		t.Fatalf("repeated replay should be a no-op: %v %v", ok, err)
	}
	relay.Acceptor = acceptFunc(func(_ context.Context, e Event) (Receipt, error) {
		if e.ID != event.ID {
			t.Fatal("replay changed ID")
		}
		return Receipt{ID: uuid.NewString(), InvocationID: uuid.NewString()}, nil
	})
	if n, err := relay.Tick(ctx); err != nil || n != 1 {
		t.Fatalf("replayed delivery: %d %v", n, err)
	}
}

func TestPostgresRelayExpiredLeaseFencesOriginalWorker(t *testing.T) {
	pool := pgtest.OpenDatabase(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, Schema); err != nil {
		t.Fatal(err)
	}
	event := Event{ID: uuid.NewString(), Type: "order.created", Data: []byte(`{}`)}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := Insert(ctx, tx, event); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	claimed := make(chan struct{})
	releaseOriginal := make(chan struct{})
	receipt := Receipt{ID: uuid.NewString(), InvocationID: uuid.NewString()}
	original := Relay{Pool: pool, Acceptor: acceptFunc(func(context.Context, Event) (Receipt, error) { close(claimed); <-releaseOriginal; return receipt, nil })}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	go func() { n, err := original.Tick(ctx); done <- result{n, err} }()
	select {
	case <-claimed:
	case <-time.After(5 * time.Second):
		t.Fatal("original did not claim")
	}
	// A competing worker cannot claim a live lease.
	competitor := Relay{Pool: pool, Acceptor: acceptFunc(func(context.Context, Event) (Receipt, error) { return receipt, nil })}
	if n, err := competitor.Tick(ctx); err != nil || n != 0 {
		t.Fatalf("live lease stolen: %d %v", n, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE gregale_outbox SET lease_until=now()-interval '1 second' WHERE event_id=$1`, event.ID); err != nil {
		t.Fatal(err)
	}
	takeover := make(chan struct{})
	releaseTakeover := make(chan struct{})
	newDone := make(chan result, 1)
	competitor.Acceptor = acceptFunc(func(context.Context, Event) (Receipt, error) { close(takeover); <-releaseTakeover; return receipt, nil })
	go func() { n, err := competitor.Tick(ctx); newDone <- result{n, err} }()
	select {
	case <-takeover:
	case <-time.After(5 * time.Second):
		t.Fatal("expired lease not recovered")
	}
	close(releaseOriginal)
	select {
	case r := <-done:
		if r.err != nil || r.n != 0 {
			t.Fatalf("stale checkpoint: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("original hung")
	}
	close(releaseTakeover)
	select {
	case r := <-newDone:
		if r.err != nil || r.n != 1 {
			t.Fatalf("takeover checkpoint: %+v", r)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("takeover hung")
	}
}
