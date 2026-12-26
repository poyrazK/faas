package functions

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	mapBatchInputs    = 100
	mapBatchBytes     = 7 << 20
	mapWindow         = 1000
	mapWaitSeconds    = 20
	mapMaxUnavailable = 5 // failures in a row before a map gives up: about 20 s of them
)

// mapBackoff is the longest pause before trying again; tests shorten it.
var mapBackoff = 5 * time.Second

// mapShortPoll spaces the reads of a context's last second, which is too
// short for the server to hold.
const mapShortPoll = 100 * time.Millisecond

// MapResult is one input's outcome in a map: Value when it succeeded, Err (an
// *Error) when it finally failed. InvocationID is empty for an input that was
// refused.
type MapResult[Out any] struct {
	Index        int
	InvocationID string
	Value        Out
	Err          error
}

// MapError ends a map that could not go on after some of its inputs were
// queued. InvocationIDs are in input order, empty for an input that was
// refused; they keep running, and MapResults collects them. Inputs after them
// were not sent, except that the last batch may have been when its answers
// never arrived. Err is what went wrong.
type MapError struct {
	Function      string
	InvocationIDs []string
	Err           error
}

func (e *MapError) Error() string {
	return fmt.Sprintf("function %s: the map stopped after %d inputs: %v", e.Function, len(e.InvocationIDs), e.Err)
}

func (e *MapError) Unwrap() error { return e.Err }

// WithUnordered makes a map yield results as they finish instead of in input
// order.
func WithUnordered() Option { return func(o *options) { o.unordered = true } }

// Map runs the named function once per input, in parallel, and yields each
// result. Every input is a durable async invocation with the function's
// retries; one that finally fails has Err set and the rest carry on. A
// non-nil second value means the map itself could not go on, and ends it;
// inputs already sent keep running, and a *MapError names them.
//
//	for r, err := range functions.Map[Photo, Thumb](ctx, "resize", photos) {
//		if err != nil {
//			return err
//		}
//		if r.Err != nil {
//			log.Printf("photo %d: %v", r.Index, r.Err)
//			continue
//		}
//		use(r.Value)
//	}
func Map[In, Out any](ctx context.Context, name string, inputs []In, opts ...Option) iter.Seq2[MapResult[Out], error] {
	return func(yield func(MapResult[Out], error) bool) {
		o := resolve(opts)
		if _, err := o.target(name); err != nil {
			yield(MapResult[Out]{}, err)
			return
		}
		run := newMapRun(name, o, len(inputs), func(i int) ([]byte, error) { return json.Marshal(inputs[i]) }, nil)
		driveMap(ctx, run, yield)
	}
}

// SendMap starts a map and returns once every input is queued. The ids are in
// input order, empty for an input that was refused; save them to collect the
// results with MapResults, now or from a later request. On an error the ids
// queued so far are returned with it; inputs after them were not sent, except
// that the last batch may have been when its answers never arrived.
func SendMap[In any](ctx context.Context, name string, inputs []In, opts ...Option) ([]string, error) {
	o := resolve(opts)
	if _, err := o.target(name); err != nil {
		return nil, err
	}
	run := newMapRun(name, o, len(inputs), func(i int) ([]byte, error) { return json.Marshal(inputs[i]) }, nil)
	for run.sending() {
		err := run.send(ctx, len(inputs)+mapBatchInputs)
		if err == nil {
			err = run.pause(ctx)
		}
		if err != nil {
			return run.queued(), err
		}
	}
	return run.ids, nil
}

// MapResults yields the results of a map this function started with SendMap,
// waiting for the inputs still running. Only the function that started a map
// can read it.
func MapResults[Out any](ctx context.Context, name string, invocationIDs []string, opts ...Option) iter.Seq2[MapResult[Out], error] {
	return func(yield func(MapResult[Out], error) bool) {
		seen := make(map[string]bool, len(invocationIDs))
		for _, id := range invocationIDs {
			if id != "" && seen[id] {
				yield(MapResult[Out]{}, fmt.Errorf("function %s: a map's invocation ids cannot repeat: %s", name, id))
				return
			}
			seen[id] = true
		}
		driveMap(ctx, newMapRun(name, resolve(opts), 0, nil, invocationIDs), yield)
	}
}

type mapInput struct {
	index int
	raw   []byte
}

type mapOutcome struct {
	index int
	id    string
	raw   json.RawMessage
	err   error
}

// mapRun sends a map's inputs in batches, keeps at most mapWindow of them
// unfinished so one read covers them all, and waits when the callee's plan
// says it is full.
type mapRun struct {
	name     string
	o        options
	platform string
	encode   func(int) ([]byte, error)
	total    int // inputs to send
	next     int // the next input to encode
	unsent   []mapInput
	saved    []string // ids to collect
	attached int
	ids      []string
	running  map[string]int
	ready    []mapOutcome
	// pending is the batch being sent, under pendingKey. It stays until it is
	// answered, so it is repeated under one key.
	pending    []mapInput
	pendingKey string

	retryAt     time.Time
	backlogged  bool // the pause is for a full backlog, which a finished input makes room in
	unavailable int
}

func newMapRun(name string, o options, total int, encode func(int) ([]byte, error), saved []string) *mapRun {
	platform := o.env("GREGALE_PLATFORM_API_URL")
	if platform == "" {
		platform = PlatformAPIURL
	}
	return &mapRun{name: name, o: o, platform: strings.TrimRight(platform, "/"), total: total, encode: encode,
		saved: saved, ids: make([]string, total), running: map[string]int{}}
}

func (m *mapRun) sending() bool {
	return m.next < m.total || len(m.unsent) > 0 || len(m.pending) > 0
}

// queued is the id of every input the platform has answered for.
func (m *mapRun) queued() []string { return m.ids[:m.next-len(m.unsent)-len(m.pending)] }

func (m *mapRun) pause(ctx context.Context) error {
	wait := time.Until(m.retryAt)
	if wait <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrPending, ctx.Err())
	case <-timer.C:
		return nil
	}
}

func (m *mapRun) nextBatch(room int) ([]mapInput, error) {
	var batch []mapInput
	size := 0
	for len(batch) < room {
		if len(m.unsent) == 0 {
			if m.next >= m.total {
				break
			}
			raw, err := m.encode(m.next)
			if err != nil {
				m.unsent = batch // not sent, so not refused either
				return nil, fmt.Errorf("function %s: encode input %d: %w", m.name, m.next, err)
			}
			m.unsent = append(m.unsent, mapInput{m.next, raw})
			m.next++
		}
		if size += len(m.unsent[0].raw) + 1; len(batch) > 0 && size > mapBatchBytes {
			break
		}
		batch = append(batch, m.unsent[0])
		m.unsent = m.unsent[1:]
	}
	return batch, nil
}

// send sends one batch, unless the map is sent, full or backing off.
func (m *mapRun) send(ctx context.Context, window int) error {
	if time.Now().Before(m.retryAt) {
		return nil
	}
	if len(m.pending) == 0 {
		batch, err := m.nextBatch(min(mapBatchInputs, window-len(m.running)))
		if err != nil || len(batch) == 0 {
			return err
		}
		var key [16]byte
		if _, err := rand.Read(key[:]); err != nil {
			return fmt.Errorf("function %s: name map batch: %w", m.name, err)
		}
		m.pending, m.pendingKey = batch, hex.EncodeToString(key[:])
	}
	batch := m.pending
	raws := make([][]byte, len(batch))
	for i, in := range batch {
		raws[i] = in.raw
	}
	body := append(append([]byte(`{"key":"`+m.pendingKey+`","inputs":[`), bytes.Join(raws, []byte(","))...), "]}"...)
	path := m.o.path
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	res, raw, err := m.post(ctx, m.platform+"/v1/function-maps/"+url.PathEscape(m.name)+"?path="+url.QueryEscape(path), body)
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrPending, ctx.Err())
	}
	if err != nil {
		// The batch may be queued already; its key makes repeating it safe.
		if m.unavailable++; m.unavailable >= mapMaxUnavailable {
			return fmt.Errorf("function %s: send map: %w", m.name, err)
		}
		m.backlogged, m.retryAt = false, time.Now().Add(mapBackoff)
		return nil
	}
	return m.sent(batch, res, raw)
}

func (m *mapRun) sent(batch []mapInput, res *http.Response, raw []byte) error {
	var answer struct {
		InvocationIDs []string        `json:"invocation_ids"`
		Refused       json.RawMessage `json:"refused"`
	}
	refusal := problemError(m.name, res.StatusCode, raw)
	ok := res.StatusCode >= 200 && res.StatusCode <= 299
	if ok {
		if err := json.Unmarshal(raw, &answer); err != nil || len(answer.InvocationIDs) > len(batch) {
			return refusal
		}
		var problem struct {
			Status int `json:"status"`
		}
		if json.Unmarshal(answer.Refused, &problem) == nil {
			refusal = problemError(m.name, problem.Status, answer.Refused)
		}
	}
	for i, id := range answer.InvocationIDs {
		m.ids[batch[i].index] = id
		m.running[id] = batch[i].index
	}
	rest := batch[len(answer.InvocationIDs):]
	if len(rest) == 0 {
		m.unavailable, m.pending = 0, nil
		return nil
	}
	var fatal error
	switch {
	case mapBusy(refusal.Status):
		fatal = m.backOff(refusal, res.Header.Get("Retry-After"), len(answer.InvocationIDs) > 0)
		m.backlogged = ok && refusal.Status == http.StatusTooManyRequests
		if len(answer.InvocationIDs) == 0 {
			return fatal
		}
	case ok && (refusal.Status == http.StatusRequestEntityTooLarge || refusal.Status == http.StatusUnprocessableEntity),
		refusal.Status == http.StatusRequestEntityTooLarge && len(rest) == 1:
		// Only this input is refused; the ones after it were not tried.
		m.ready = append(m.ready, mapOutcome{index: rest[0].index, err: refusal})
		rest = rest[1:]
	default:
		fatal = refusal
	}
	m.pending = nil
	m.unsent = append(append([]mapInput{}, rest...), m.unsent...)
	return fatal
}

// mapBusy reports a platform that is full or did not answer for itself; ask
// again later.
func mapBusy(status int) bool {
	return status == http.StatusTooManyRequests || status >= http.StatusBadGateway && status <= http.StatusGatewayTimeout
}

// backOff schedules the next try. 429 is the plan's rate or backlog, which
// drains; 503 may not.
func (m *mapRun) backOff(refusal *Error, retryAfter string, progress bool) error {
	m.backlogged = false
	if refusal.Status != http.StatusTooManyRequests {
		if m.unavailable++; progress {
			m.unavailable = 1
		}
		if m.unavailable >= mapMaxUnavailable {
			return refusal
		}
	}
	wait := mapBackoff
	if seconds, err := strconv.Atoi(retryAfter); err == nil && seconds > 0 {
		wait = min(wait, time.Duration(seconds)*time.Second)
	}
	m.retryAt = time.Now().Add(wait)
	return nil
}

// attach starts watching saved ids, up to the window.
func (m *mapRun) attach() {
	for ; m.attached < len(m.saved) && len(m.running) < mapWindow; m.attached++ {
		if id := m.saved[m.attached]; id != "" {
			m.running[id] = m.attached
			continue
		}
		m.ready = append(m.ready, mapOutcome{index: m.attached, err: &Error{Function: m.name, Status: http.StatusRequestEntityTooLarge,
			Code: "function_map_input_refused", Detail: "this input was refused when the map was sent"}})
	}
}

// collect reads what has finished, holding the request while nothing has.
func (m *mapRun) collect(ctx context.Context) error {
	wait := mapWaitSeconds
	if m.sending() && len(m.running) < mapWindow {
		wait = int((max(0, time.Until(m.retryAt)) + time.Second - 1) / time.Second)
	}
	if deadline, ok := ctx.Deadline(); ok {
		wait = min(wait, max(0, int(time.Until(deadline).Seconds())))
	}
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	body, err := json.Marshal(map[string]any{"invocation_ids": ids})
	if err != nil {
		return err
	}
	res, raw, err := m.post(ctx, m.platform+"/v1/invocations/results?wait="+strconv.Itoa(wait), body)
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrPending, ctx.Err())
	}
	// A read is safe to repeat.
	if err != nil || mapBusy(res.StatusCode) {
		refusal := &Error{Function: m.name, Status: http.StatusServiceUnavailable, Detail: "map results are unavailable"}
		if err := m.backOff(refusal, "", false); err != nil {
			return err
		}
		return m.pause(ctx)
	}
	if res.StatusCode != http.StatusOK {
		return problemError(m.name, res.StatusCode, raw)
	}
	var answer struct {
		Results []Status `json:"results"`
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return fmt.Errorf("function %s: decode map results: %w", m.name, err)
	}
	m.unavailable = 0
	m.settle(answer.Results, answer.Missing)
	if wait == 0 && len(answer.Results)+len(answer.Missing) == 0 && (!m.sending() || len(m.running) >= mapWindow) {
		// Under a second is left and the server was not asked to wait.
		m.retryAt = time.Now().Add(mapShortPoll)
		return m.pause(ctx)
	}
	return nil
}

func (m *mapRun) settle(results []Status, missing []string) {
	if len(results) > 0 && m.backlogged {
		m.retryAt = time.Time{}
	}
	finish := func(id string, raw json.RawMessage, err error) {
		if index, ok := m.running[id]; ok {
			delete(m.running, id)
			m.ready = append(m.ready, mapOutcome{index: index, id: id, raw: raw, err: err})
		}
	}
	for _, st := range results {
		if st.State == "completed" {
			finish(st.ID, st.Result, nil)
			continue
		}
		detail := st.Error
		if detail == "" {
			detail = st.State
		}
		finish(st.ID, nil, &Error{Function: m.name, Status: http.StatusInternalServerError, Code: "function_invocation_failed", Detail: detail})
	}
	for _, id := range missing {
		finish(id, nil, &Error{Function: m.name, Status: http.StatusNotFound, Code: "function_invocation_missing",
			Detail: "this function did not send the invocation, or its result has expired"})
	}
}

func (m *mapRun) post(ctx context.Context, target string, body []byte) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	for k, vs := range m.o.headers {
		req.Header[k] = append([]string(nil), vs...)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set(functionCallHeader, "1")
	res, err := m.o.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	raw, err := io.ReadAll(res.Body)
	return res, raw, errors.Join(err, res.Body.Close())
}

func (m *mapRun) step(ctx context.Context) error {
	m.attach()
	if m.sending() {
		if err := m.send(ctx, mapWindow); err != nil {
			return err
		}
	}
	if len(m.running) > 0 {
		return m.collect(ctx)
	}
	if m.sending() {
		return m.pause(ctx)
	}
	return nil
}

func driveMap[Out any](ctx context.Context, m *mapRun, yield func(MapResult[Out], error) bool) {
	held, next := map[int]mapOutcome{}, 0
	for {
		err := m.step(ctx)
		ready := m.ready
		m.ready = nil
		for _, out := range ready {
			if !m.o.unordered {
				held[out.index] = out
			} else if !yield(mapResult[Out](m.name, out), nil) {
				return
			}
		}
		for out, ok := held[next]; ok; out, ok = held[next] {
			delete(held, next)
			next++
			if !yield(mapResult[Out](m.name, out), nil) {
				return
			}
		}
		if err != nil {
			if queued := m.queued(); slices.ContainsFunc(queued, func(id string) bool { return id != "" }) {
				err = &MapError{Function: m.name, InvocationIDs: queued, Err: err}
			}
			yield(MapResult[Out]{}, err)
			return
		}
		if len(m.running) == 0 && !m.sending() && m.attached >= len(m.saved) {
			return
		}
	}
}

func mapResult[Out any](name string, out mapOutcome) MapResult[Out] {
	r := MapResult[Out]{Index: out.index, InvocationID: out.id, Err: out.err}
	if r.Err == nil && len(out.raw) > 0 {
		if err := json.Unmarshal(out.raw, &r.Value); err != nil {
			r.Err = fmt.Errorf("function %s: decode output: %w", name, err)
		}
	}
	return r
}
