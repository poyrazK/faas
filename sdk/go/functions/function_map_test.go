package functions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// mapPlatform serves the map routes of api.svc.gregale with a small callee
// behind them.
type mapPlatform struct {
	t           *testing.T
	backlog     int
	tooBig      int
	fail        int
	refuseSends []int // 0 accepts that send
	stuck       bool  // no invocation finishes
	dropReads   int
	dropSends   int // sends that queue their batch and then lose the answer
	cannotStore int
	answered    map[string][]byte
	values      map[string]int
	running     map[string]bool
	requests    int
}

func (p *mapPlatform) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.requests++
	var body struct {
		Key    string   `json:"key"`
		Inputs []int    `json:"inputs"`
		IDs    []string `json:"invocation_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Header.Get(functionCallHeader) != "1" {
		p.t.Errorf("request %s: %v, headers %v", r.URL, err, r.Header)
	}
	if r.URL.Path == "/v1/invocations/results" {
		if p.dropReads > 0 {
			p.dropReads--
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		p.results(w, body.IDs)
		return
	}
	if r.URL.Path != "/v1/function-maps/resize" || len(body.Inputs) > mapBatchInputs {
		p.t.Errorf("map request %s with %d inputs", r.URL, len(body.Inputs))
	}
	if len(p.refuseSends) > 0 {
		status := p.refuseSends[0]
		p.refuseSends = p.refuseSends[1:]
		if status != 0 {
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, `{"code":"refused_send"}`)
			return
		}
	}
	raw, repeated := p.answered[body.Key]
	if !repeated {
		raw = p.admit(body.Inputs)
		p.answered[body.Key] = raw
	}
	if p.dropSends > 0 {
		p.dropSends--
		panic(http.ErrAbortHandler)
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write(raw)
}

func (p *mapPlatform) admit(inputs []int) []byte {
	answer := map[string]any{}
	ids := []string{}
	for _, v := range inputs {
		if p.backlog > 0 && len(p.running) >= p.backlog {
			answer["refused"] = map[string]any{"status": 429, "code": "plan_async_backlog"}
			break
		}
		if v == p.tooBig {
			answer["refused"] = map[string]any{"status": 413, "code": "plan_source_bytes"}
			break
		}
		if p.cannotStore > 0 && v == p.cannotStore {
			answer["refused"] = map[string]any{"status": 422, "code": "validation"}
			break
		}
		id := fmt.Sprintf("inv-%d", len(p.values)+1)
		p.values[id], p.running[id] = v, true
		ids = append(ids, id)
	}
	answer["invocation_ids"] = ids
	raw, err := json.Marshal(answer)
	if err != nil {
		p.t.Error(err)
	}
	return raw
}

func (p *mapPlatform) results(w http.ResponseWriter, ids []string) {
	if len(ids) > mapWindow {
		p.t.Errorf("results asked for %d ids", len(ids))
	}
	results, missing := []map[string]any{}, []string{}
	for _, id := range ids {
		v, ok := p.values[id]
		switch {
		case !ok:
			missing = append(missing, id)
		case len(results) == 7 || p.stuck:
		case v == p.fail:
			results = append(results, map[string]any{"id": id, "state": "failed", "done": true, "error": "boom"})
			delete(p.running, id)
		default:
			results = append(results, map[string]any{"id": id, "state": "completed", "done": true, "result": v * 2})
			delete(p.running, id)
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"results": results, "missing": missing})
}

func newMapPlatform(t *testing.T, p mapPlatform) (*mapPlatform, Option) {
	t.Helper()
	p.t, p.values, p.running, p.answered = t, map[string]int{}, map[string]bool{}, map[string][]byte{}
	if p.tooBig == 0 {
		p.tooBig = -1
	}
	if p.fail == 0 {
		p.fail = -1
	}
	server := httptest.NewServer(&p)
	t.Cleanup(server.Close)
	return &p, WithEnv(func(key string) string {
		return map[string]string{FunctionsEnv: `{"resize":"shop-resize"}`, "GREGALE_PLATFORM_API_URL": server.URL}[key]
	})
}

func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

func fastMapBackoff(t *testing.T) {
	old := mapBackoff
	mapBackoff = 5 * time.Millisecond
	t.Cleanup(func() { mapBackoff = old })
}

func TestMapYieldsEveryResultInOrder(t *testing.T) {
	fastMapBackoff(t)
	for name, p := range map[string]mapPlatform{"plain": {}, "small backlog": {backlog: 30}, "limited, then dropped reads": {refuseSends: []int{429, 503}, dropReads: 2},
		"lost send answers": {refuseSends: []int{0, 0, 502}, dropSends: 2}} {
		t.Run(name, func(t *testing.T) {
			platform, env := newMapPlatform(t, p)
			next := 0
			for r, err := range Map[int, int](context.Background(), "resize", seq(250), env) {
				if err != nil || r.Err != nil || r.Index != next || r.Value != next*2 || r.InvocationID == "" {
					t.Fatalf("result %d = %+v, %v", next, r, err)
				}
				next++
			}
			if next != 250 || len(platform.values) != 250 {
				t.Fatalf("yielded %d results for %d invocations, want 250 of each", next, len(platform.values))
			}
		})
	}
}

func TestMapFailedInputsAreErrorsBesideResults(t *testing.T) {
	fastMapBackoff(t)
	_, env := newMapPlatform(t, mapPlatform{tooBig: 1, fail: 3})
	codes := map[int]string{}
	count := 0
	for r, err := range Map[int, int](context.Background(), "resize", seq(6), env, WithUnordered()) {
		if err != nil {
			t.Fatal(err)
		}
		count++
		var failed *Error
		if errors.As(r.Err, &failed) {
			codes[r.Index] = failed.Code
		}
	}
	if count != 6 || len(codes) != 2 || codes[1] != "plan_source_bytes" || codes[3] != "function_invocation_failed" {
		t.Fatalf("%d results, failures %v", count, codes)
	}
}

func TestMapStopsOnARefusalOrTheContext(t *testing.T) {
	fastMapBackoff(t)
	last := func(ctx context.Context, p mapPlatform, name string) error {
		_, env := newMapPlatform(t, p)
		var last error
		for _, err := range Map[int, int](ctx, name, seq(3), env) {
			last = err
		}
		return last
	}
	if err := last(context.Background(), mapPlatform{refuseSends: []int{402}}, "resize"); err == nil || !strings.Contains(err.Error(), "refused_send") {
		t.Errorf("plan refusal = %v", err)
	}
	if err := last(context.Background(), mapPlatform{refuseSends: []int{503, 503, 503, 503, 503, 503}}, "resize"); err == nil {
		t.Error("a platform that stays unavailable did not end the map")
	}
	if err := last(context.Background(), mapPlatform{}, "nobody"); err == nil || !strings.Contains(err.Error(), "not callable") {
		t.Errorf("uncallable name = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	refused := make([]int, 1000)
	for i := range refused {
		refused[i] = 429
	}
	if err := last(ctx, mapPlatform{refuseSends: refused}, "resize"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("context end = %v", err)
	}
}

func TestSendMapIsCollectedFromItsIDs(t *testing.T) {
	fastMapBackoff(t)
	platform, env := newMapPlatform(t, mapPlatform{tooBig: 1, fail: 2})
	ids, err := SendMap(context.Background(), "resize", seq(1500), env)
	if err != nil || len(ids) != 1500 || ids[1] != "" || ids[0] == "" {
		t.Fatalf("SendMap = %d ids, %v", len(ids), err)
	}
	next := 0
	for r, err := range MapResults[int](context.Background(), "resize", ids, env) {
		if err != nil || r.Index != next || (r.Err != nil) != (next == 1 || next == 2) {
			t.Fatalf("result %d = %+v, %v", next, r, err)
		}
		next++
	}
	if next != 1500 {
		t.Fatalf("collected %d results", next)
	}
	for r, err := range MapResults[int](context.Background(), "resize", []string{"gone"}, env) {
		var missing *Error
		if err != nil || !errors.As(r.Err, &missing) || missing.Code != "function_invocation_missing" {
			t.Fatalf("expired result = %+v, %v", r, err)
		}
	}
	before := platform.requests
	for range Map[int, int](context.Background(), "resize", nil, env) {
		t.Fatal("an empty map yielded a result")
	}
	if platform.requests != before {
		t.Fatal("an empty map sent a request")
	}
}

func TestSendMapThatStopsReturnsOnlyQueuedIDs(t *testing.T) {
	fastMapBackoff(t)
	_, env := newMapPlatform(t, mapPlatform{refuseSends: []int{0, 402}})
	ids, err := SendMap(context.Background(), "resize", seq(150), env)
	if err == nil || len(ids) != mapBatchInputs {
		t.Fatalf("SendMap = %d ids, %v, want the first %d and an error", len(ids), err, mapBatchInputs)
	}
	for i, id := range ids {
		if id == "" {
			t.Fatalf("input %d reads as refused", i)
		}
	}
	_, env = newMapPlatform(t, mapPlatform{})
	ids, err = SendMap(context.Background(), "resize", []any{1, make(chan int)}, env)
	if err == nil || len(ids) != 0 {
		t.Fatalf("SendMap of a value JSON cannot hold = %v, %v, want no ids", ids, err)
	}
}

func TestMapDoesNotSpinInTheLastSecond(t *testing.T) {
	platform, env := newMapPlatform(t, mapPlatform{stuck: true})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	for _, err := range Map[int, int](ctx, "resize", seq(3), env) {
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("map ended with %v", err)
		}
	}
	if platform.requests > 10 {
		t.Fatalf("%d requests in half a second", platform.requests)
	}
}

func TestMapThatStopsNamesTheQueuedInputs(t *testing.T) {
	fastMapBackoff(t)
	_, env := newMapPlatform(t, mapPlatform{refuseSends: []int{0, 503, 503, 503, 503, 503, 503, 503, 503, 503}})
	var last error
	for _, err := range Map[int, int](context.Background(), "resize", seq(1500), env) {
		last = err
	}
	var stopped *MapError
	var cause *Error
	if !errors.As(last, &stopped) || len(stopped.InvocationIDs) != mapBatchInputs || !errors.As(last, &cause) || cause.Status != http.StatusServiceUnavailable {
		t.Fatalf("map ended with %v, want a MapError with %d ids", last, mapBatchInputs)
	}
}

func TestMapInputThatCannotBeStoredFailsAlone(t *testing.T) {
	_, env := newMapPlatform(t, mapPlatform{cannotStore: 1})
	failed, count := -1, 0
	for r, err := range Map[int, int](context.Background(), "resize", seq(3), env) {
		if err != nil {
			t.Fatal(err)
		}
		if count++; r.Err != nil {
			failed = r.Index
		}
	}
	if count != 3 || failed != 1 {
		t.Fatalf("%d results, input %d failed; want 3 and input 1", count, failed)
	}
}

func TestMapResultsDoNotCutARateLimitShort(t *testing.T) {
	run := newMapRun("resize", resolve(nil), 0, nil, nil)
	limited := func(status int, backlog bool) time.Duration {
		run.retryAt = time.Time{}
		if err := run.backOff(&Error{Status: status}, "2", false); err != nil {
			t.Fatal(err)
		}
		run.backlogged = backlog
		run.settle([]Status{{ID: "a", State: "completed"}}, nil)
		return time.Until(run.retryAt)
	}
	if wait := limited(http.StatusTooManyRequests, false); wait < time.Second {
		t.Errorf("a rate limit's pause ended after a result: %s left", wait)
	}
	if wait := limited(http.StatusTooManyRequests, true); wait > 0 {
		t.Errorf("a full backlog still pauses %s after a result", wait)
	}
}
