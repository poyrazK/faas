// adr: 20261231200000 — the durable consumer behind a NATS trigger, against
// the official server in this process.
package sched_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func natsTriggerConfig(url, stream string) map[string]any {
	return map[string]any{"url": url, "stream": stream, "subject": stream + ".>", "durable": "faas"}
}

func openNATSPoller(t *testing.T, url, stream string) (sched.TriggerSource, sqlc.Trigger) {
	t.Helper()
	raw, err := json.Marshal(natsTriggerConfig(url, stream))
	if err != nil {
		t.Fatal(err)
	}
	trig := sqlc.Trigger{Kind: "nats", Config: raw, BatchSizeMax: 1}
	src, err := sched.NewNATSPollerWithoutEgressGuard(trig)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = src.Close() })
	return src, trig
}

// pollOne reads the next message.
func pollOne(t *testing.T, src sched.TriggerSource, trig sqlc.Trigger) sched.SourceRecord {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		res := src.Poll(context.Background(), trig)
		if res.Error != nil {
			t.Fatal(res.Error)
		}
		if len(res.Records) > 0 {
			return res.Records[0]
		}
	}
	t.Fatal("no message")
	return sched.SourceRecord{}
}

func holdMessage(t *testing.T, src sched.TriggerSource, trig sqlc.Trigger, rec sched.SourceRecord, until time.Time) {
	t.Helper()
	if err := src.(reliabilityRetryScheduler).NackUntil(context.Background(), trig, []string{rec.ItemIdentifier}, []time.Time{until}); err != nil {
		t.Fatal(err)
	}
}

// A consumer that settles more than the message it is told to is refused.
func TestNATSConsumerNeedsExplicitAcks(t *testing.T) {
	url := natsE2EURL(t)
	js := natsClient(t, url)
	for _, policy := range []jetstream.AckPolicy{jetstream.AckAllPolicy, jetstream.AckNonePolicy} {
		t.Run(policy.String(), func(t *testing.T) {
			stream := e2eName("orders")
			natsStream(t, js, stream)
			if _, err := js.CreateConsumer(context.Background(), stream, jetstream.ConsumerConfig{Durable: "faas", AckPolicy: policy}); err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(natsTriggerConfig(url, stream))
			if err != nil {
				t.Fatal(err)
			}
			src, err := sched.NewNATSPollerWithoutEgressGuard(sqlc.Trigger{Kind: "nats", Config: raw})
			if err == nil {
				_ = src.Close()
			}
			if err == nil || !strings.Contains(err.Error(), "ack policy") {
				t.Fatalf("error = %v, want the ack policy refused", err)
			}
			if got := natsConsumer(t, js, stream).Config.AckPolicy; got != policy {
				t.Fatalf("ack policy = %v, want the owner's consumer untouched", got)
			}
		})
	}
}

// A message an earlier poller left unsettled is not skipped when the consumer
// is deleted under the next one.
func TestNATSRecreatedConsumerKeepsEarlierUnsettledMessages(t *testing.T) {
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "unsettled", nil)
	natsPublish(t, js, stream+".a", "settled", nil)

	first, trig := openNATSPoller(t, url, stream)
	holdMessage(t, first, trig, pollOne(t, first, trig), time.Now().Add(time.Hour))

	second, trig := openNATSPoller(t, url, stream)
	_ = first.Close()
	rec := pollOne(t, second, trig)
	if string(rec.Payload) != "settled" {
		t.Fatalf("second poller read %q", rec.Payload)
	}
	if err := second.Ack(context.Background(), trig, []string{rec.ItemIdentifier}); err != nil {
		t.Fatal(err)
	}
	if err := js.DeleteConsumer(context.Background(), stream, "faas"); err != nil {
		t.Fatal(err)
	}
	third, trig := openNATSPoller(t, url, stream)
	if rec := pollOne(t, third, trig); string(rec.Payload) != "unsettled" {
		t.Fatalf("after the deletion the first message is %q, want the unsettled one", rec.Payload)
	}
}

// A consumer its owner created for new messages only, deleted before it
// handled any, does not go on with the old ones.
func TestNATSRecreatedConsumerKeepsItsOwnersStart(t *testing.T) {
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "old", nil)
	if _, err := js.CreateConsumer(context.Background(), stream, jetstream.ConsumerConfig{Durable: "faas",
		AckPolicy: jetstream.AckExplicitPolicy, DeliverPolicy: jetstream.DeliverNewPolicy}); err != nil {
		t.Fatal(err)
	}
	openNATSPoller(t, url, stream)
	if err := js.DeleteConsumer(context.Background(), stream, "faas"); err != nil {
		t.Fatal(err)
	}
	natsPublish(t, js, stream+".a", "new", nil)
	src, trig := openNATSPoller(t, url, stream)
	if rec := pollOne(t, src, trig); string(rec.Payload) != "new" {
		t.Fatalf("read %q, want only what came after the owner's start", rec.Payload)
	}
}

// A lookup that fails is an error, not a reason to read the stream again.
func TestNATSResumeNeedsTheStream(t *testing.T) {
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "handled", nil)
	if got, err := sched.NATSResumeSequence(context.Background(), url, stream, 2); err != nil || got != 2 {
		t.Fatalf("resume = %d, %v, want 2", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := sched.NATSResumeSequence(ctx, url, stream, 2); err == nil {
		t.Fatalf("resume = %d without the stream, want an error", got)
	}
}

// A message the stream dropped leaves the list of unsettled ones.
func TestNATSForgetsMessagesTheStreamDropped(t *testing.T) {
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	seq := natsPublish(t, js, stream+".a", "dropped", nil)
	src, trig := openNATSPoller(t, url, stream)
	holdMessage(t, src, trig, pollOne(t, src, trig), time.Now().Add(time.Second))
	if got := sched.NATSUnsettled(src); got != 1 {
		t.Fatalf("unsettled = %d, want the held message", got)
	}
	s, err := js.Stream(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMsg(context.Background(), seq); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(15 * time.Second); sched.NATSUnsettled(src) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the dropped message is still unsettled; consumer = %+v", natsConsumer(t, js, stream))
		}
		src.Poll(context.Background(), trig)
		src.(interface {
			BrokerStats(context.Context, sqlc.Trigger) sched.BrokerStats
		}).BrokerStats(context.Background(), trig)
	}
}

// A NATS user that may not look up consumers or streams still gets its
// messages, as before the trigger looked them up.
func TestBrokerE2ENATSUserWithoutLookups(t *testing.T) {
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: server.RANDOM_PORT, JetStream: true, StoreDir: t.TempDir(), NoSigs: true, NoLog: true,
		Users: []*server.User{{Username: "admin", Password: "admin"}, {Username: "app", Password: "app", Permissions: &server.Permissions{
			Publish: &server.SubjectPermission{Deny: []string{"$JS.API.CONSUMER.INFO.>", "$JS.API.STREAM.INFO.>"}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("the NATS server did not start")
	}
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	as := func(user string) string {
		return strings.Replace(srv.ClientURL(), "nats://", "nats://"+user+":"+user+"@", 1)
	}
	stream := e2eName("orders")
	js := natsClient(t, as("admin"))
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "allowed", nil)
	f := newBrokerE2E(t, "nats", natsTriggerConfig(as("app"), stream), 10, 5)
	f.until("delivery", 30*time.Second, func() bool { return f.count("succeeded") == 1 })
	if got := f.bodies(); !slices.Equal(got, []string{"allowed"}) {
		t.Fatalf("delivered %q", got)
	}
}
