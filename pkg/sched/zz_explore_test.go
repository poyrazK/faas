package sched_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/segmentio/kafka-go"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const xKafka, xRedis = "127.0.0.1:29092", "127.0.0.1:26379"

type xfx struct {
	t     *testing.T
	pool  *pgxpool.Pool
	store *state.PgStore
	trig  sqlc.Trigger
	loop  *sched.Loop
	mu    sync.Mutex
	got   []string
	fail  func(sched.SourceRecord) bool
	src   sched.TriggerSource
	start time.Time
}

func xnew(t *testing.T, kind string, cfg map[string]any, batch, attempts int32) *xfx {
	if os.Getenv("XPLORE") == "" {
		t.Skip()
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, "postgres://faas@127.0.0.1:55471/brokers")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := &xfx{t: t, pool: pool, store: state.NewPgStore(pool), start: time.Now()}
	n := fmt.Sprint(time.Now().UnixNano())
	acct, err := f.store.CreateAccount(ctx, "x"+n+"@example.test", api.PlanScale)
	if err != nil {
		t.Fatal(err)
	}
	app, err := f.store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "x" + n, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cfg)
	f.trig, err = f.store.CreateTriggerIfUnderQuota(ctx, app.ID, kind, "t"+n, true, raw, "", batch, 1000, attempts, 16<<20, "commit", api.MustLimitsFor(api.PlanScale))
	if err != nil {
		t.Fatal(err)
	}
	sched.InstallPollerFactory(t, kind, func(tr sqlc.Trigger) (sched.TriggerSource, error) {
		var s sched.TriggerSource
		var err error
		if kind == "kafka" {
			s, err = sched.NewKafkaPollerWithoutEgressGuard(tr)
		} else {
			s, err = sched.NewRedisPollerWithoutEgressGuard(tr)
		}
		if err == nil {
			f.src = s
		}
		return s, err
	})
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req sched.TriggerDispatchRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		var resp sched.TriggerDispatchResponse
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, rec := range req.Records {
			st := "succeeded"
			body, _ := base64.StdEncoding.DecodeString(rec.PayloadB64)
			if f.fail != nil && f.fail(sched.SourceRecord{Payload: body}) {
				st = "failed"
			}
			p := string(body)
			if len(p) > 60 {
				p = fmt.Sprintf("%s...(%d)", p[:40], len(p))
			}
			f.got = append(f.got, fmt.Sprintf("%.1fs %s hdr=%v %s", time.Since(f.start).Seconds(), p, rec.Headers, st))
			resp.Results = append(resp.Results, sched.TriggerDispatchResult{ItemIdentifier: rec.ItemIdentifier, Status: st})
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(gw.Close)
	f.loop = sched.MakeLoopForDLQ()
	(*f.loop.GatewayHTTPClient()), (*f.loop.GatewayBaseURL()) = gw.Client(), gw.URL
	t.Cleanup(func() {
		if f.src != nil {
			_ = f.src.Close()
		}
	})
	return f
}

// ticks dispatches for d, one tick per 300 ms.
func (f *xfx) ticks(d time.Duration) {
	errs := map[string]int{}
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		ctx, c := context.WithTimeout(context.Background(), 15*time.Second)
		if err := f.loop.DispatchOneTrigger(ctx, f.trig, f.store, func(string) api.Plan { return api.PlanScale }); err != nil {
			errs[strings.ReplaceAll(err.Error(), f.trig.ID.String(), "T")]++
		}
		c()
	}
	f.report(errs)
}

func (f *xfx) report(errs map[string]int) {
	f.mu.Lock()
	for _, g := range f.got {
		f.t.Log("  delivered ", g)
	}
	if len(f.got) == 0 {
		f.t.Log("  delivered  NOTHING")
	}
	f.got = nil
	f.mu.Unlock()
	for e, n := range errs {
		f.t.Logf("  tick error x%d: %s", n, e)
	}
	rows, err := f.pool.Query(context.Background(), `select state, attempts, left(payload::text,50), coalesce(last_error,''), count(*) from trigger_records where trigger_id=$1 group by 1,2,3,4`, f.trig.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for rows.Next() {
		var s, p, e string
		var a, n int
		_ = rows.Scan(&s, &a, &p, &e, &n)
		f.t.Logf("  row %s attempts=%d payload=%s err=%q x%d", s, a, p, e, n)
	}
	var hs string
	_ = f.pool.QueryRow(context.Background(), `select row_to_json(h)::text from trigger_consumer_health h where trigger_id=$1 limit 1`, f.trig.ID).Scan(&hs)
	f.t.Log("  health ", hs)
	if s, ok := f.src.(interface {
		BrokerStats(context.Context, sqlc.Trigger) sched.BrokerStats
	}); ok {
		f.t.Logf("  stats %+v", s.BrokerStats(context.Background(), f.trig))
	}
}

func rcfg(s string) map[string]any { return map[string]any{"addr": xRedis, "stream": s, "group": "g"} }
func rcl(t *testing.T) *redis.Client {
	c := redis.NewClient(&redis.Options{Addr: xRedis})
	t.Cleanup(func() { c.Close() })
	return c
}
func radd(t *testing.T, c *redis.Client, s string, kv ...any) string {
	id, err := c.XAdd(context.Background(), &redis.XAddArgs{Stream: s, Values: kv}).Result()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
func xname(p string) string { return fmt.Sprintf("%s-%d", p, time.Now().UnixNano()) }

func TestXRedisBodies(t *testing.T) {
	for name, kv := range map[string][]any{
		"plain-text": {"payload", "hello"}, "empty": {"payload", ""}, "nul-header": {"payload", "{}", "h", "a\x00b"},
		"nul-in-json": {"payload", `{"a":"x\u0000y"}`}, "binary": {"payload", "\xff\xfe\x00"}, "fields-only": {"a", "1"},
	} {
		t.Run(name, func(t *testing.T) {
			s := xname("body")
			f, c := xnew(t, "redis_streams", rcfg(s), 10, 3), rcl(t)
			f.ticks(300 * time.Millisecond)
			radd(t, c, s, kv...)
			radd(t, c, s, "payload", `{"next":true}`)
			f.ticks(3 * time.Second)
			p, _ := c.XPending(context.Background(), s, "g").Result()
			t.Logf("  pending at redis: %d", p.Count)
		})
	}
}

func TestXRedisTrimmed(t *testing.T) {
	s := xname("trim")
	f, c := xnew(t, "redis_streams", rcfg(s), 10, 5), rcl(t)
	f.ticks(200 * time.Millisecond)
	radd(t, c, s, "payload", `{"first":true}`)
	f.fail = func(sched.SourceRecord) bool { return true }
	f.ticks(200 * time.Millisecond)
	c.XTrimMaxLen(context.Background(), s, 0)
	t.Log("trimmed while the record waits for its retry")
	f.ticks(4 * time.Second)
}

func TestXRedisTrimmedBeforeStored(t *testing.T) {
	s := xname("trimb")
	f, c := xnew(t, "redis_streams", rcfg(s), 10, 5), rcl(t)
	f.ticks(200 * time.Millisecond)
	radd(t, c, s, "payload", `{"first":true}`)
	// The trigger's own consumer read it, then schedd died before storing it.
	cons := "faas-" + strings.ReplaceAll(f.trig.ID.String(), "-", "")
	c.XReadGroup(context.Background(), &redis.XReadGroupArgs{Group: "g", Consumer: cons, Streams: []string{s, ">"}})
	c.XTrimMaxLen(context.Background(), s, 0)
	f.ticks(1 * time.Second)
}

func TestXRedisStreamDeleted(t *testing.T) {
	s := xname("del")
	f, c := xnew(t, "redis_streams", rcfg(s), 10, 5), rcl(t)
	f.ticks(200 * time.Millisecond)
	c.Del(context.Background(), s)
	radd(t, c, s, "payload", `{"after":"delete"}`)
	f.ticks(4 * time.Second)
}

func TestXRedisFailingBatchBlocks(t *testing.T) {
	s := xname("hol")
	f, c := xnew(t, "redis_streams", rcfg(s), 2, 5), rcl(t)
	f.ticks(200 * time.Millisecond)
	radd(t, c, s, "payload", `{"bad":1}`)
	radd(t, c, s, "payload", `{"bad":2}`)
	radd(t, c, s, "payload", `{"good":1}`)
	f.fail = func(r sched.SourceRecord) bool { return strings.Contains(string(r.Payload), "bad") }
	f.ticks(13 * time.Second)
}

func TestXRedisLagAfterXDel(t *testing.T) {
	s := xname("lag")
	f, c := xnew(t, "redis_streams", rcfg(s), 1, 5), rcl(t)
	f.ticks(200 * time.Millisecond)
	var ids []string
	for i := range 20 {
		ids = append(ids, radd(t, c, s, "payload", fmt.Sprintf(`{"n":%d}`, i)))
	}
	f.report(nil)
	c.XDel(context.Background(), s, ids[10])
	t.Log("one unread entry deleted")
	f.report(nil)
}

func kcfg(tp string) map[string]any {
	return map[string]any{"brokers": []string{xKafka}, "topic": tp, "group": tp + "-g"}
}
func ktopic(t *testing.T, name string, parts int, conf ...kafka.ConfigEntry) {
	if os.Getenv("XPLORE") == "" {
		t.Skip()
	}
	c := &kafka.Client{Addr: kafka.TCP(xKafka)}
	r, err := c.CreateTopics(context.Background(), &kafka.CreateTopicsRequest{Topics: []kafka.TopicConfig{{Topic: name, NumPartitions: parts, ReplicationFactor: 1, ConfigEntries: conf}}})
	if err != nil || r.Errors[name] != nil {
		t.Fatal(err, r)
	}
	time.Sleep(300 * time.Millisecond)
}
func kput(t *testing.T, tp string, comp kafka.Compression, m ...kafka.Message) {
	w := &kafka.Writer{Addr: kafka.TCP(xKafka), Topic: tp, BatchTimeout: 5 * time.Millisecond, Compression: comp, BatchBytes: 40 << 20,
		Balancer: kafka.BalancerFunc(func(m kafka.Message, p ...int) int { return p[len(m.Key)%len(p)] })}
	defer w.Close()
	if err := w.WriteMessages(context.Background(), m...); err != nil {
		t.Fatal(err)
	}
}
func kcommitted(t *testing.T, tp string) string {
	c := &kafka.Client{Addr: kafka.TCP(xKafka)}
	r, err := c.OffsetFetch(context.Background(), &kafka.OffsetFetchRequest{GroupID: tp + "-g", Topics: map[string][]int{tp: {0, 1}}})
	if err != nil {
		return err.Error()
	}
	out := ""
	for _, p := range r.Topics[tp] {
		out += fmt.Sprintf("p%d=%d ", p.Partition, p.CommittedOffset)
	}
	return out
}

func TestXKafkaBodies(t *testing.T) {
	for name, m := range map[string]kafka.Message{
		"plain-text": {Value: []byte("hello")}, "tombstone": {Value: nil}, "empty": {Value: []byte{}},
		"nul-header":    {Value: []byte("{}"), Headers: []kafka.Header{{Key: "h", Value: []byte("a\x00b")}}},
		"binary-header": {Value: []byte("{}"), Headers: []kafka.Header{{Key: "h", Value: []byte("\xff\xfe")}}},
	} {
		t.Run(name, func(t *testing.T) {
			tp := xname("body")
			ktopic(t, tp, 1)
			f := xnew(t, "kafka", kcfg(tp), 10, 3)
			kput(t, tp, 0, m, kafka.Message{Value: []byte(`{"next":true}`)})
			f.ticks(7 * time.Second)
			t.Log("  committed: ", kcommitted(t, tp))
		})
	}
}

func TestXKafkaCompression(t *testing.T) {
	tp := xname("comp")
	ktopic(t, tp, 1)
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	for _, c := range []kafka.Compression{kafka.Gzip, kafka.Snappy, kafka.Lz4, kafka.Zstd} {
		kput(t, tp, c, kafka.Message{Value: []byte(`{"c":"` + c.String() + `"}`)})
	}
	f.ticks(6 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestXKafkaLarge(t *testing.T) {
	tp := xname("large")
	ktopic(t, tp, 1, kafka.ConfigEntry{ConfigName: "max.message.bytes", ConfigValue: "33554432"})
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"b":"` + strings.Repeat("x", 12<<20) + `"}`)})
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"next":true}`)})
	f.ticks(12 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestXKafkaAbortedTransaction(t *testing.T) {
	tp := xname("tx")
	ktopic(t, tp, 1)
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	d := os.Getenv("KAFKA_DIR")
	out, err := exec.Command("java", "-cp", d+"/libs/*", d+"/Tx.java", xKafka, tp).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	f.ticks(6 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestXKafkaTopicCreatedLater(t *testing.T) {
	tp := xname("late")
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	f.ticks(6 * time.Second)
	ktopic(t, tp, 1)
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"n":1}`)})
	t.Log("topic created")
	f.ticks(15 * time.Second)
}

func TestXKafkaRebalance(t *testing.T) {
	tp := xname("reb")
	ktopic(t, tp, 2)
	f := xnew(t, "kafka", kcfg(tp), 10, 25)
	put := func(tag string, from, to int) {
		for i := from; i < to; i++ {
			kput(t, tp, 0, kafka.Message{Key: []byte{}, Value: []byte(fmt.Sprintf(`{"%s0":%d}`, tag, i))}, kafka.Message{Key: []byte("k"), Value: []byte(fmt.Sprintf(`{"%s1":%d}`, tag, i))})
		}
	}
	put("a", 0, 3)
	f.fail = func(r sched.SourceRecord) bool { return strings.Contains(string(r.Payload), `:0}`) }
	f.ticks(5 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp), " (first record of each partition keeps failing)")
	other := kafka.NewReader(kafka.ReaderConfig{Brokers: []string{xKafka}, GroupID: tp + "-g", Topic: tp, StartOffset: kafka.FirstOffset, MaxWait: 200 * time.Millisecond})
	stop, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			m, err := other.ReadMessage(stop)
			if err != nil {
				return
			}
			t.Logf("  other consumer committed p%d@%d", m.Partition, m.Offset)
		}
	}()
	t.Log("a second consumer joins the group")
	f.ticks(9 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
	f.fail = nil
	put("b", 0, 2)
	f.ticks(6 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
	cancel()
	<-done
	other.Close()
	t.Log("the second consumer left")
	put("c", 0, 2)
	f.ticks(9 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestYKafkaAllPlainText(t *testing.T) {
	tp := xname("allplain")
	ktopic(t, tp, 1)
	f := xnew(t, "kafka", kcfg(tp), 3, 3)
	for i := range 3 {
		kput(t, tp, 0, kafka.Message{Value: []byte(fmt.Sprintf("line %d", i))})
	}
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"next":true}`)})
	f.ticks(20 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestYKafkaPartitionsAdded(t *testing.T) {
	tp := xname("parts")
	ktopic(t, tp, 1)
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"p":0}`)})
	f.ticks(4 * time.Second)
	c := &kafka.Client{Addr: kafka.TCP(xKafka)}
	r, err := c.CreatePartitions(context.Background(), &kafka.CreatePartitionsRequest{Topics: []kafka.TopicPartitionsConfig{{Name: tp, Count: 2}}})
	if err != nil || r.Errors[tp] != nil {
		t.Fatal(err, r)
	}
	time.Sleep(time.Second)
	kput(t, tp, 0, kafka.Message{Key: []byte("k"), Value: []byte(`{"p":1}`)})
	t.Log("partition added")
	f.ticks(60 * time.Second)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestYKafkaTopicLate(t *testing.T) {
	tp := xname("late")
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	f.ticks(4 * time.Second)
	ktopic(t, tp, 1)
	kput(t, tp, 0, kafka.Message{Value: []byte(`{"n":1}`)})
	t.Log("topic created")
	f.ticks(75 * time.Second)
}

func TestYKafkaTx(t *testing.T) {
	tp := xname("tx")
	ktopic(t, tp, 1)
	d := os.Getenv("KAFKA_DIR")
	if out, err := exec.Command("java", "-cp", d+"/libs/*", d+"/Tx.java", xKafka, tp).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	f := xnew(t, "kafka", kcfg(tp), 10, 3)
	f.ticks(6 * time.Second)
	var ids string
	_ = f.pool.QueryRow(context.Background(), `select string_agg(item_identifier||' '||metadata::text, ' ; ') from trigger_records where trigger_id=$1`, f.trig.ID).Scan(&ids)
	t.Log("  ids: ", ids)
	t.Log("  committed: ", kcommitted(t, tp))
}

func TestYRedisOldLag(t *testing.T) {
	s := xname("old")
	cfg := rcfg(s)
	cfg["addr"] = "127.0.0.1:26380"
	f := xnew(t, "redis_streams", cfg, 1, 5)
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:26380"})
	defer c.Close()
	f.ticks(200 * time.Millisecond)
	for i := range 20 {
		radd(t, c, s, "payload", fmt.Sprintf(`{"n":%d}`, i))
	}
	t.Log("20 unread entries on Redis 6.2")
	f.report(nil)
	f.ticks(1500 * time.Millisecond)
}
