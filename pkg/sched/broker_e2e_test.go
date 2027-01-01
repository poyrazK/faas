// adr: 20261231180000 — Kafka and Redis Streams triggers from the broker to
// the app and back, with their records in Postgres. The brokers are in-process
// fakes unless a real one is named:
//
//	FAAS_TEST_KAFKA_ADDR=127.0.0.1:9092 FAAS_TEST_REDIS_ADDR=127.0.0.1:6379 \
//	DATABASE_URL=... go test -run TestBrokerE2E ./pkg/sched
package sched_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/twmb/franz-go/pkg/kfake"
	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type delivered struct {
	Body    string
	Headers map[string]string
}

// brokerE2E is one trigger on a real broker, dispatched by the real loop to
// a gateway stub.
type brokerE2E struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *state.PgStore
	trig  sqlc.Trigger
	loop  *sched.Loop

	mu   sync.Mutex
	src  sched.TriggerSource
	got  []delivered
	fail func(body string) bool
}

func newBrokerE2E(t *testing.T, kind string, cfg map[string]any, batch, attempts int32) *brokerE2E {
	t.Helper()
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	f := &brokerE2E{t: t, pool: pool, store: state.NewPgStore(pool)}
	name := fmt.Sprint(time.Now().UnixNano())
	acct, err := f.store.CreateAccount(ctx, "broker-"+name+"@example.test", api.PlanScale)
	if err != nil {
		t.Fatal(err)
	}
	app, err := f.store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "broker-" + name, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	f.trig, err = f.store.CreateTriggerIfUnderQuota(ctx, app.ID, kind, "events", true, raw, "", batch, 1000, attempts, 16<<20, "commit", api.MustLimitsFor(api.PlanScale))
	if err != nil {
		t.Fatal(err)
	}
	sched.InstallPollerFactory(t, kind, func(trig sqlc.Trigger) (sched.TriggerSource, error) {
		build := sched.NewRedisPollerWithoutEgressGuard
		switch kind {
		case "kafka":
			build = sched.NewKafkaPollerWithoutEgressGuard
		case "nats":
			build = sched.NewNATSPollerWithoutEgressGuard
		}
		src, err := build(trig)
		if err == nil {
			f.src = src
			t.Cleanup(func() { _ = src.Close() })
		}
		return src, err
	})
	gateway := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(gateway.Close)
	f.loop = sched.MakeLoopForDLQ()
	(*f.loop.GatewayHTTPClient()), (*f.loop.GatewayBaseURL()) = gateway.Client(), gateway.URL
	return f
}

func (f *brokerE2E) serve(w http.ResponseWriter, r *http.Request) {
	var req sched.TriggerDispatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var resp sched.TriggerDispatchResponse
	for _, rec := range req.Records {
		body, _ := base64.StdEncoding.DecodeString(rec.PayloadB64)
		status := "succeeded"
		if f.fail != nil && f.fail(string(body)) {
			status = "failed"
		}
		f.got = append(f.got, delivered{Body: string(body), Headers: rec.Headers})
		resp.Results = append(resp.Results, sched.TriggerDispatchResult{ItemIdentifier: rec.ItemIdentifier, Status: status})
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (f *brokerE2E) tick() error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return f.loop.DispatchOneTrigger(ctx, f.trig, f.store, func(string) api.Plan { return api.PlanScale })
}

// until ticks until done holds, or fails the test after limit.
func (f *brokerE2E) until(what string, limit time.Duration, done func() bool) {
	f.t.Helper()
	var last error
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if err := f.tick(); err != nil {
			last = err
		}
		if done() {
			return
		}
	}
	f.t.Fatalf("no %s within %s; delivered %+v, last tick error %v", what, limit, f.bodies(), last)
}

func (f *brokerE2E) bodies() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.got))
	for i, d := range f.got {
		out[i] = d.Body
	}
	return out
}

func (f *brokerE2E) hasBody(body string) func() bool {
	return func() bool { return slices.Contains(f.bodies(), body) }
}

// count returns how many of the trigger's records are in recordState.
func (f *brokerE2E) count(recordState string) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `select count(*) from trigger_records where trigger_id = $1 and state = $2`, f.trig.ID, recordState).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *brokerE2E) stats() sched.BrokerStats {
	return f.src.(interface {
		BrokerStats(context.Context, sqlc.Trigger) sched.BrokerStats
	}).BrokerStats(context.Background(), f.trig)
}

func redisE2EAddr(t *testing.T) string {
	t.Helper()
	if addr := os.Getenv("FAAS_TEST_REDIS_ADDR"); addr != "" {
		return addr
	}
	return miniredis.RunT(t).Addr()
}

func kafkaE2EAddr(t *testing.T) string {
	t.Helper()
	if addr := os.Getenv("FAAS_TEST_KAFKA_ADDR"); addr != "" {
		return addr
	}
	cluster, err := kfake.NewCluster(kfake.NumBrokers(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cluster.Close)
	return cluster.ListenAddrs()[0]
}

func e2eName(prefix string) string { return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()) }

func newRedisE2E(t *testing.T, batch, attempts int32) (*brokerE2E, *redis.Client, string) {
	t.Helper()
	addr, stream := redisE2EAddr(t), e2eName("orders")
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	f := newBrokerE2E(t, "redis_streams", map[string]any{"addr": addr, "stream": stream, "group": "faas"}, batch, attempts)
	if err := f.tick(); err != nil { // creates the group
		t.Fatal(err)
	}
	return f, client, stream
}

func xadd(t *testing.T, client *redis.Client, stream string, fields ...any) string {
	t.Helper()
	id, err := client.XAdd(context.Background(), &redis.XAddArgs{Stream: stream, Values: fields}).Result()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func pendingCount(t *testing.T, client *redis.Client, stream string) int64 {
	t.Helper()
	p, err := client.XPending(context.Background(), stream, "faas").Result()
	if err != nil {
		t.Fatal(err)
	}
	return p.Count
}

func TestBrokerE2ERedisDeliversAnyPayload(t *testing.T) {
	f, client, stream := newRedisE2E(t, 100, 3)
	bodies := []string{"plain text", "", "\xff\xfe\x00avro", `{"a":"x\u0000y"}`, `{"a":"\ud800"}`, `{"n":1}`}
	for _, body := range bodies {
		xadd(t, client, stream, "payload", body, "note", "a\x00b")
	}
	f.until("delivery of every payload", 15*time.Second, func() bool { return len(f.bodies()) >= len(bodies) })
	if got := f.bodies(); !slices.Equal(got, bodies) {
		t.Fatalf("delivered %q, want %q unchanged", got, bodies)
	}
	if n := f.count("succeeded"); n != len(bodies) || pendingCount(t, client, stream) != 0 {
		t.Fatalf("%d records succeeded, %d still pending at Redis", n, pendingCount(t, client, stream))
	}
}

// The entry is trimmed while its record waits for a retry: the stored record
// is delivered.
func TestBrokerE2ERedisTrimmedRetryIsDeliveredFromStorage(t *testing.T) {
	f, client, stream := newRedisE2E(t, 10, 5)
	var failing sync.Once
	fail := true
	f.fail = func(string) bool { now := fail; failing.Do(func() { fail = false }); return now }
	xadd(t, client, stream, "payload", "first try fails")
	f.until("first delivery", 10*time.Second, func() bool { return len(f.bodies()) == 1 })
	if err := client.XTrimMaxLen(context.Background(), stream, 0).Err(); err != nil {
		t.Fatal(err)
	}
	f.until("retry of the trimmed record", 15*time.Second, func() bool { return f.count("succeeded") == 1 })
	if got := f.bodies(); !slices.Equal(got, []string{"first try fails", "first try fails"}) {
		t.Fatalf("delivered %q", got)
	}
}

// The entry is trimmed after it was read and before it was stored.
func TestBrokerE2ERedisTrimmedBeforeStorageIsDeadLettered(t *testing.T) {
	f, client, stream := newRedisE2E(t, 10, 5)
	xadd(t, client, stream, "payload", "lost")
	consumer := "faas-" + strings.ReplaceAll(f.trig.ID.String(), "-", "")
	if err := client.XReadGroup(context.Background(), &redis.XReadGroupArgs{Group: "faas", Consumer: consumer, Streams: []string{stream, ">"}}).Err(); err != nil {
		t.Fatal(err)
	}
	if err := client.XTrimMaxLen(context.Background(), stream, 0).Err(); err != nil {
		t.Fatal(err)
	}
	f.until("dead letter", 10*time.Second, func() bool { return f.count("dead_letter") == 1 })
	if got := f.bodies(); len(got) != 0 || pendingCount(t, client, stream) != 0 {
		t.Fatalf("delivered %q with %d pending; a lost record must not reach the app", got, pendingCount(t, client, stream))
	}
}

func TestBrokerE2ERedisFailingBatchDoesNotBlock(t *testing.T) {
	f, client, stream := newRedisE2E(t, 2, 25)
	f.fail = func(body string) bool { return strings.HasPrefix(body, "bad") }
	for _, body := range []string{"bad 1", "bad 2", "good"} {
		xadd(t, client, stream, "payload", body)
	}
	f.until("record behind a failing batch", 5*time.Second, f.hasBody("good"))
}

func TestBrokerE2ERedisSurvivesStreamDeletion(t *testing.T) {
	f, client, stream := newRedisE2E(t, 10, 5)
	xadd(t, client, stream, "payload", "before")
	f.until("first delivery", 10*time.Second, f.hasBody("before"))
	if err := client.Del(context.Background(), stream).Err(); err != nil {
		t.Fatal(err)
	}
	xadd(t, client, stream, "payload", "after")
	f.until("delivery after the stream was deleted", 10*time.Second, f.hasBody("after"))
	if got := f.bodies(); !slices.Equal(got, []string{"before", "after"}) {
		t.Fatalf("delivered %q", got)
	}
	if err := client.XGroupDestroy(context.Background(), stream, "faas").Err(); err != nil {
		t.Fatal(err)
	}
	xadd(t, client, stream, "payload", "after the group")
	f.until("delivery after the group was destroyed", 10*time.Second, f.hasBody("after the group"))
	if got := f.bodies(); len(got) != 3 {
		t.Fatalf("delivered %q, want no record twice", got)
	}
}

func TestBrokerE2ERedisLag(t *testing.T) {
	f, client, stream := newRedisE2E(t, 1, 5)
	var ids []string
	for i := range 20 {
		ids = append(ids, xadd(t, client, stream, "payload", fmt.Sprint(i)))
	}
	if got := f.stats(); !got.Available || got.Lag != 20 {
		t.Fatalf("stats = %+v, want 20 unread entries", got)
	}
	if err := client.XDel(context.Background(), stream, ids[10]).Err(); err != nil {
		t.Fatal(err)
	}
	if got := f.stats(); !got.Available || got.Lag != 19 {
		t.Fatalf("stats after deleting an unread entry = %+v, want 19", got)
	}
	f.until("drained stream", 30*time.Second, func() bool { return f.count("succeeded") == 19 })
	if os.Getenv("FAAS_TEST_REDIS_ADDR") == "" {
		return // miniredis reports the stream's length as every group's lag
	}
	if got := f.stats(); !got.Available || got.Lag != 0 {
		t.Fatalf("stats of a drained stream = %+v, want 0", got)
	}
}

func newKafkaE2E(t *testing.T, batch, attempts int32) (*brokerE2E, *kgo.Client, string, string) {
	t.Helper()
	addr, topic := kafkaE2EAddr(t), e2eName("orders")
	client, err := kgo.NewClient(kgo.SeedBrokers(addr), kgo.RecordPartitioner(kgo.ManualPartitioner()), kgo.MetadataMinAge(100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	f := newBrokerE2E(t, "kafka", map[string]any{"brokers": []string{addr}, "topic": topic, "group": topic + "-group"}, batch, attempts)
	return f, client, topic, addr
}

func createTopic(t *testing.T, client *kgo.Client, topic string, partitions int32) {
	t.Helper()
	req := kmsg.NewPtrCreateTopicsRequest()
	req.Topics = append(req.Topics, kmsg.CreateTopicsRequestTopic{Topic: topic, NumPartitions: partitions, ReplicationFactor: 1,
		Configs: []kmsg.CreateTopicsRequestTopicConfig{{Name: "max.message.bytes", Value: kmsg.StringPtr("33554432")}}})
	resp, err := req.RequestWith(context.Background(), client)
	if err != nil || resp.Topics[0].ErrorCode != 0 {
		t.Fatalf("create topic: %+v, %v", resp, err)
	}
}

func produce(t *testing.T, client *kgo.Client, records ...*kgo.Record) {
	t.Helper()
	if err := client.ProduceSync(context.Background(), records...).FirstErr(); err != nil {
		t.Fatal(err)
	}
}

func committed(t *testing.T, client *kgo.Client, topic string, partition int32) int64 {
	t.Helper()
	req := kmsg.NewPtrOffsetFetchRequest()
	req.Group = topic + "-group"
	req.Topics = []kmsg.OffsetFetchRequestTopic{{Topic: topic, Partitions: []int32{partition}}}
	resp, err := req.RequestWith(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	topics := resp.Topics
	if len(topics) == 0 && len(resp.Groups) > 0 && len(resp.Groups[0].Topics) > 0 {
		return resp.Groups[0].Topics[0].Partitions[0].Offset
	}
	return topics[0].Partitions[0].Offset
}

func TestBrokerE2EKafkaDeliversAnyPayload(t *testing.T) {
	f, client, topic, _ := newKafkaE2E(t, 100, 3)
	createTopic(t, client, topic, 1)
	bodies := []string{"plain text", "", "\xff\xfe\x00avro", `{"a":"x\u0000y"}`, `{"n":1}`}
	for i, body := range bodies {
		rec := &kgo.Record{Topic: topic, Key: []byte(fmt.Sprint("k", i)), Value: []byte(body),
			Headers: []kgo.RecordHeader{{Key: "x-tenant", Value: []byte("acme")}, {Key: "not a header", Value: []byte("a\x00b")}}}
		if body == "" {
			rec.Value = nil // a tombstone
		}
		produce(t, client, rec)
	}
	f.until("commit past every payload", 20*time.Second, func() bool { return committed(t, client, topic, 0) == int64(len(bodies)) })
	if got := f.bodies(); !slices.Equal(got, bodies) {
		t.Fatalf("delivered %q, want %q unchanged", got, bodies)
	}
	for i, d := range f.got {
		if d.Headers[api.TriggerRecordKeyHeader] != fmt.Sprint("k", i) || d.Headers["x-tenant"] != "acme" || len(d.Headers) != 2 {
			t.Fatalf("record %d headers = %v", i, d.Headers)
		}
	}
}

func TestBrokerE2EKafkaLargeAndCompressed(t *testing.T) {
	f, _, topic, addr := newKafkaE2E(t, 10, 3)
	want := 0
	for i, codec := range []kgo.CompressionCodec{kgo.NoCompression(), kgo.GzipCompression(), kgo.SnappyCompression(), kgo.Lz4Compression(), kgo.ZstdCompression()} {
		client, err := kgo.NewClient(kgo.SeedBrokers(addr), kgo.ProducerBatchCompression(codec), kgo.ProducerBatchMaxBytes(20<<20))
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			createTopic(t, client, topic, 1)
			produce(t, client, &kgo.Record{Topic: topic, Value: []byte(`{"b":"` + strings.Repeat("x", 12<<20) + `"}`)})
			want++
		}
		produce(t, client, &kgo.Record{Topic: topic, Value: []byte(`{"codec":` + fmt.Sprint(i) + `}`)})
		want++
		client.Close()
	}
	f.until("every record", 40*time.Second, func() bool { return f.count("succeeded") == want })
}

func TestBrokerE2EKafkaReadsNewTopicsAndPartitions(t *testing.T) {
	f, client, topic, _ := newKafkaE2E(t, 10, 3)
	var tickErr error
	for end := time.Now().Add(15 * time.Second); tickErr == nil && time.Now().Before(end); {
		tickErr = f.tick()
	}
	if tickErr == nil || !strings.Contains(tickErr.Error(), "Unknown Topic") {
		t.Fatalf("a trigger on a topic that does not exist looked healthy: %v", tickErr)
	}
	createTopic(t, client, topic, 1)
	produce(t, client, &kgo.Record{Topic: topic, Value: []byte("new topic")})
	f.until("record of a topic created later", 50*time.Second, f.hasBody("new topic"))

	req := kmsg.NewPtrCreatePartitionsRequest()
	req.Topics = append(req.Topics, kmsg.CreatePartitionsRequestTopic{Topic: topic, Count: 2})
	if resp, err := req.RequestWith(context.Background(), client); err != nil || resp.Topics[0].ErrorCode != 0 {
		t.Fatalf("add a partition: %+v, %v", resp, err)
	}
	client.PurgeTopicsFromClient(topic)
	time.Sleep(500 * time.Millisecond)
	produce(t, client, &kgo.Record{Topic: topic, Partition: 1, Value: []byte("new partition")})
	f.until("record of a partition added later", 50*time.Second, f.hasBody("new partition"))
}

func TestBrokerE2EKafkaTransactions(t *testing.T) {
	f, client, topic, addr := newKafkaE2E(t, 10, 3)
	createTopic(t, client, topic, 1)
	producer, err := kgo.NewClient(kgo.SeedBrokers(addr), kgo.TransactionalID(topic))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	for _, tx := range []struct {
		body   string
		commit kgo.TransactionEndTry
	}{{"aborted", kgo.TryAbort}, {"committed", kgo.TryCommit}} {
		if err := producer.BeginTransaction(); err != nil {
			t.Fatal(err)
		}
		produce(t, producer, &kgo.Record{Topic: topic, Value: []byte(tx.body)})
		if err := producer.EndTransaction(context.Background(), tx.commit); err != nil {
			t.Fatal(err)
		}
	}
	// aborted, its marker, committed, its marker.
	f.until("commit past the last marker", 20*time.Second, func() bool { return committed(t, client, topic, 0) == 4 })
	if got := f.bodies(); !slices.Equal(got, []string{"committed"}) {
		t.Fatalf("delivered %q, want only the committed record", got)
	}
	f.until("no lag", 15*time.Second, func() bool { got := f.stats(); return got.Available && got.Lag == 0 })
}

// Another consumer joins, takes a partition whose first record was waiting
// for a retry here, and commits past it. This trigger must not move the
// partition's commit back.
func TestBrokerE2EKafkaRebalanceKeepsTheOtherConsumersCommits(t *testing.T) {
	f, client, topic, addr := newKafkaE2E(t, 10, 25)
	createTopic(t, client, topic, 2)
	for p := range int32(2) {
		for _, body := range []string{"stuck", "a", "b"} {
			produce(t, client, &kgo.Record{Topic: topic, Partition: p, Value: []byte(fmt.Sprintf("%s-%d", body, p))})
		}
	}
	f.fail = func(body string) bool { return strings.HasPrefix(body, "stuck") }
	f.until("first deliveries", 20*time.Second, func() bool { return len(f.bodies()) >= 6 })

	other, err := kgo.NewClient(kgo.SeedBrokers(addr), kgo.ConsumerGroup(topic+"-group"), kgo.ConsumeTopics(topic),
		kgo.Balancers(kgo.RangeBalancer()), kgo.DisableAutoCommit(), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	theirs := int32(-1)
	f.until("partition for the other consumer", 40*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		fetches := other.PollFetches(ctx)
		fetches.EachRecord(func(rec *kgo.Record) { theirs = rec.Partition })
		return theirs >= 0 && other.CommitUncommittedOffsets(context.Background()) == nil
	})
	f.mu.Lock()
	f.fail = nil
	f.mu.Unlock()
	f.until("commit of this trigger's partition", 60*time.Second, func() bool { return committed(t, client, topic, 1-theirs) == 3 })
	if got := committed(t, client, topic, theirs); got != 3 {
		t.Fatalf("the other consumer's partition is committed at %d, want its 3", got)
	}
}
