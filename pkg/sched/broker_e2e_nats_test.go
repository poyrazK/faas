// adr: 20261231200000 — NATS JetStream triggers from the server to the app
// and back. The server is the official one, in this process, unless
// FAAS_TEST_NATS_URL names another.
package sched_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/onebox-faas/faas/pkg/sched"
)

func startNATS(t *testing.T, dir string, port int) *server.Server {
	t.Helper()
	srv, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: port, JetStream: true, StoreDir: dir, NoSigs: true, NoLog: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		t.Fatal("the NATS server did not start")
	}
	t.Cleanup(func() { srv.Shutdown(); srv.WaitForShutdown() })
	return srv
}

func natsE2EURL(t *testing.T) string {
	if url := os.Getenv("FAAS_TEST_NATS_URL"); url != "" {
		return url
	}
	return startNATS(t, t.TempDir(), server.RANDOM_PORT).ClientURL()
}

func natsClient(t *testing.T, url string) jetstream.JetStream {
	t.Helper()
	conn, err := nats.Connect(url, nats.MaxReconnects(-1), nats.ReconnectWait(100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(conn.Close)
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	return js
}

func newNATSE2E(t *testing.T, batch, attempts int32) (*brokerE2E, jetstream.JetStream, string) {
	t.Helper()
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	f := newBrokerE2E(t, "nats", map[string]any{"url": url, "stream": stream, "subject": stream + ".>", "durable": "faas"}, batch, attempts)
	if err := f.tick(); err != nil { // creates the consumer
		t.Fatal(err)
	}
	return f, js, stream
}

func natsStream(t *testing.T, js jetstream.JetStream, stream string) {
	t.Helper()
	if _, err := js.CreateStream(context.Background(), jetstream.StreamConfig{Name: stream, Subjects: []string{stream + ".>"}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = js.DeleteStream(context.Background(), stream) })
}

func natsPublish(t *testing.T, js jetstream.JetStream, subject, body string, headers nats.Header) uint64 {
	t.Helper()
	ack, err := js.PublishMsg(context.Background(), &nats.Msg{Subject: subject, Data: []byte(body), Header: headers})
	if err != nil {
		t.Fatal(err)
	}
	return ack.Sequence
}

func natsConsumer(t *testing.T, js jetstream.JetStream, stream string) *jetstream.ConsumerInfo {
	t.Helper()
	consumer, err := js.Consumer(context.Background(), stream, "faas")
	if err != nil {
		t.Fatal(err)
	}
	info, err := consumer.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func TestBrokerE2ENATSDeliversAnyPayload(t *testing.T) {
	f, js, stream := newNATSE2E(t, 100, 3)
	bodies := []string{"plain text", "", "\xff\xfe\x00avro", `{"a":"x\u0000y"}`, `{"n":1}`}
	for i, body := range bodies {
		natsPublish(t, js, fmt.Sprintf("%s.created.%d", stream, i), body, nats.Header{"X-Tenant": {"acme"}, "Bad": {"a\x00b"}})
	}
	f.until("every payload", 15*time.Second, func() bool { return f.count("succeeded") >= len(bodies) })
	if got := f.bodies(); !slices.Equal(got, bodies) {
		t.Fatalf("delivered %q, want %q unchanged", got, bodies)
	}
	for i, d := range f.got {
		if d.Headers["X-Tenant"] != "acme" || d.Headers["X-Gregale-Record-Subject"] != fmt.Sprintf("%s.created.%d", stream, i) {
			t.Errorf("record %d headers = %v, want its tenant and subject", i, d.Headers)
		}
	}
	f.until("acknowledgements", 5*time.Second, func() bool {
		info := natsConsumer(t, js, stream)
		return info.NumAckPending == 0 && info.NumPending == 0
	})
}

// The stream drops the message while its record waits for a retry.
func TestBrokerE2ENATSRemovedRetryIsDeliveredFromStorage(t *testing.T) {
	f, js, stream := newNATSE2E(t, 10, 5)
	calls := 0
	f.fail = func(string) bool { calls++; return calls == 1 }
	seq := natsPublish(t, js, stream+".a", "first try fails", nil)
	f.until("first delivery", 10*time.Second, func() bool { return len(f.bodies()) == 1 })
	s, err := js.Stream(context.Background(), stream)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteMsg(context.Background(), seq); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(context.Background(), `update trigger_records set next_fire_at = now() - interval '10 minutes'`); err != nil {
		t.Fatal(err)
	}
	f.loop.RescueOverdueTriggerRecordsNow()
	f.until("retry of the removed message", 20*time.Second, func() bool { return f.count("succeeded") == 1 })
}

func TestBrokerE2ENATSFailingBatchDoesNotBlock(t *testing.T) {
	f, js, stream := newNATSE2E(t, 2, 10)
	f.fail = func(body string) bool { return strings.HasPrefix(body, "bad") }
	for _, body := range []string{"bad 1", "bad 2", "good"} {
		natsPublish(t, js, stream+".a", body, nil)
	}
	f.until("record behind a failing batch", 5*time.Second, f.hasBody("good"))
}

// The consumer is deleted: it is created again and nothing that was handled
// runs again, also when its record is gone.
func TestBrokerE2ENATSConsumerDeletionDoesNotReplay(t *testing.T) {
	f, js, stream := newNATSE2E(t, 10, 5)
	natsPublish(t, js, stream+".a", "before", nil)
	f.until("first delivery", 10*time.Second, func() bool { return f.count("succeeded") == 1 })
	if _, err := f.pool.Exec(context.Background(), `delete from trigger_records`); err != nil { // as retention does
		t.Fatal(err)
	}
	if err := js.DeleteConsumer(context.Background(), stream, "faas"); err != nil {
		t.Fatal(err)
	}
	natsPublish(t, js, stream+".a", "after", nil)
	f.until("delivery after the consumer was deleted", 20*time.Second, f.hasBody("after"))
	if got := f.bodies(); !slices.Equal(got, []string{"before", "after"}) {
		t.Fatalf("delivered %q", got)
	}
}

func TestBrokerE2ENATSSurvivesStreamDeletion(t *testing.T) {
	f, js, stream := newNATSE2E(t, 10, 5)
	natsPublish(t, js, stream+".a", "before", nil)
	f.until("first delivery", 10*time.Second, f.hasBody("before"))
	if err := js.DeleteStream(context.Background(), stream); err != nil {
		t.Fatal(err)
	}
	var tickErr error
	for end := time.Now().Add(10 * time.Second); tickErr == nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		tickErr = f.tick()
	}
	if tickErr == nil {
		t.Error("a trigger whose stream is gone looks healthy")
	}
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "after", nil)
	f.until("delivery after the stream was created again", 20*time.Second, f.hasBody("after"))
}

// While the server is down the poll fails, so the trigger's health shows it;
// once it is back delivery goes on.
func TestBrokerE2ENATSServerRestart(t *testing.T) {
	dir, stream := t.TempDir(), e2eName("orders")
	srv := startNATS(t, dir, server.RANDOM_PORT)
	url := srv.ClientURL()
	js := natsClient(t, url)
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "before", nil)
	f := newBrokerE2E(t, "nats", map[string]any{"url": url, "stream": stream, "subject": stream + ".>", "durable": "faas"}, 10, 5)
	f.until("first delivery", 10*time.Second, f.hasBody("before"))
	port := srv.Addr().(*net.TCPAddr).Port
	srv.Shutdown()
	srv.WaitForShutdown()
	var down error
	for end := time.Now().Add(8 * time.Second); down == nil && time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		down = f.tick()
	}
	if down == nil {
		t.Error("a trigger whose server is down looks healthy")
	}
	startNATS(t, dir, port)
	natsPublish(t, js, stream+".a", "after", nil)
	f.until("delivery after the server came back", 45*time.Second, f.hasBody("after"))
}

// A handler that runs longer than the ack wait keeps its message.
func TestBrokerE2ENATSLongDeliveryKeepsItsMessage(t *testing.T) {
	sched.SetNATSProgressInterval(t, 200*time.Millisecond)
	f, js, stream := newNATSE2E(t, 10, 5)
	consumer, err := js.Consumer(context.Background(), stream, "faas")
	if err != nil {
		t.Fatal(err)
	}
	cfg := consumer.CachedInfo().Config
	cfg.AckWait = time.Second
	if _, err := js.UpdateConsumer(context.Background(), stream, cfg); err != nil {
		t.Fatal(err)
	}
	redelivered := 0
	f.fail = func(string) bool {
		time.Sleep(3 * time.Second)
		redelivered = natsConsumer(t, js, stream).NumRedelivered
		msgs, err := consumer.Fetch(1, jetstream.FetchMaxWait(500*time.Millisecond))
		if err == nil {
			for range msgs.Messages() {
				redelivered++
			}
		}
		return false
	}
	natsPublish(t, js, stream+".a", "slow", nil)
	f.until("slow delivery", 15*time.Second, func() bool { return f.count("succeeded") == 1 })
	if redelivered != 0 {
		t.Fatal("the server handed the message out again while it was being handled")
	}
}

func TestBrokerE2ENATSLag(t *testing.T) {
	f, js, stream := newNATSE2E(t, 1, 5)
	for i := range 20 {
		natsPublish(t, js, stream+".a", fmt.Sprint(i), nil)
	}
	if got := f.stats(); !got.Available || got.Lag != 20 {
		t.Fatalf("stats = %+v, want 20 unread messages", got)
	}
	f.until("drained stream", 30*time.Second, func() bool { return f.count("succeeded") == 20 })
	if got := f.stats(); !got.Available || got.Lag != 0 {
		t.Fatalf("stats of a drained stream = %+v, want 0", got)
	}
}

// A durable consumer its owner created keeps where it starts.
func TestBrokerE2ENATSUsesAnExistingConsumer(t *testing.T) {
	url, stream := natsE2EURL(t), e2eName("orders")
	js := natsClient(t, url)
	natsStream(t, js, stream)
	natsPublish(t, js, stream+".a", "old", nil)
	if _, err := js.CreateConsumer(context.Background(), stream, jetstream.ConsumerConfig{Durable: "faas", FilterSubject: stream + ".>",
		AckPolicy: jetstream.AckExplicitPolicy, DeliverPolicy: jetstream.DeliverNewPolicy, MaxAckPending: 50}); err != nil {
		t.Fatal(err)
	}
	f := newBrokerE2E(t, "nats", map[string]any{"url": url, "stream": stream, "subject": stream + ".>", "durable": "faas"}, 10, 5)
	natsPublish(t, js, stream+".a", "new", nil)
	f.until("new message", 10*time.Second, f.hasBody("new"))
	if got := f.bodies(); !slices.Equal(got, []string{"new"}) {
		t.Fatalf("delivered %q, want only what came after the consumer", got)
	}
	if cfg := natsConsumer(t, js, stream).Config; cfg.DeliverPolicy != jetstream.DeliverNewPolicy || cfg.MaxAckPending != 50 || cfg.MaxDeliver != -1 {
		t.Fatalf("consumer config = %+v", cfg)
	}
}
