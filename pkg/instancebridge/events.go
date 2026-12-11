package instancebridge

// Reported exchanges (connection-survival ADR P2, slice 5b). vmmd's own HTTP
// forwards do more than move bytes: they hold the instance's HTTP admission
// cap, run its invoke extension hook, keep its in-flight traceparent for
// service calls, count guest connection failures (fencing the bridge and
// reporting the instance unreachable) and fence a bridge whose exchange does
// not complete. forwardd cannot do any of that: it has no vmmd state and
// never talks to vmmd. So the bridge reports what it sees of the exchanges
// forwardd carries, and vmmd acts as it does for its own.
//
// An exchange is reported when its request carries ReportHeader (forwardd
// sets it; vmmd does not, so nothing is counted twice). For a reported
// exchange the bridge
//
//   - refuses it past the HTTP cap vmmd set ("HTTPCAP <n>"), counting every
//     HTTP request in flight, reported or not, with BusyHeader on a 429;
//   - keeps its traceparent and deadline while it is in flight, which
//     "INFLIGHT" returns when it is the instance's only work;
//   - queues events for vmmd: "INVOKE <json>" for an invocation, "GUESTERR
//     <streak>" for each guest connection failure and "GUESTOK" for the
//     first success after one, and "STUCK" for an exchange whose handler
//     did not return within StuckAfter of its client going away.
//
// A watcher that asks "EVENTS OPEN" also gets "OPEN <n>", the reported
// exchanges in flight, when it connects and whenever n changes (coalesced,
// never queued): vmmd counts them against the instance's HTTP admission cap
// beside its own forwards. A bridge from before OPEN ignores the argument.
//
// Events go to every "EVENTS" connection, after any resume event (the
// connection replaces "WATCH" for a vmmd that reads them). The queue keeps
// the last maxQueuedEvents; a watcher that falls further behind misses the
// oldest, as these are best-effort signals. A bridge from before this slice
// answers EVENTS, HTTPCAP and INFLIGHT with an error (ErrUnsupported).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// ReportHeader marks an exchange forwardd carries; the bridge strips it
	// with its other private headers.
	ReportHeader = "X-Faas-Bridge-Report"
	// BusyHeader is on the 429 for an exchange past the HTTP cap:
	// "<limit> <observed>".
	BusyHeader = "X-Faas-Bridge-Busy"
)

// Event kinds on an EVENTS connection.
const (
	EventResume     = "RESUME"
	EventGuestError = "GUESTERR"
	EventGuestOK    = "GUESTOK"
	EventInvoke     = "INVOKE"
	EventStuck      = "STUCK"
	EventOpen       = "OPEN"
)

const (
	maxQueuedEvents = 256
	// maxEventLine bounds one event line: an INVOKE carries five fields of
	// at most InvocationMetadataMaxBytes each, JSON-escaped.
	maxEventLine = 16 << 10
	// InvocationMetadataMaxBytes bounds each invoke metadata value.
	InvocationMetadataMaxBytes = 1024
)

// StuckAfter is how long a reported exchange's handler may run after its
// client went away before the bridge reports it stuck: the completion wait
// vmmd gives its own exchanges.
const StuckAfter = api.TrafficBridgeCompletionTimeout

// Event is one event on an EVENTS connection.
type Event struct {
	Kind string
	// Streak is a GUESTERR's count of consecutive guest failures.
	Streak int
	// Invoke is an INVOKE's metadata.
	Invoke map[string]string
	// Open is an OPEN's count of reported exchanges in flight.
	Open int
}

// reports is the reported-exchange state of Counters.
type reports struct {
	mu      sync.Mutex
	queue   []string // the last maxQueuedEvents event lines
	seq     uint64   // events ever queued; queue[len-1] is number seq
	changed chan struct{}
	streak  int
	httpCap int
	open    map[uint64]reportedExchange
	nextID  uint64
	// openSeq counts changes of len(open), for OPEN watchers.
	openSeq uint64
	// total counts reported exchanges admitted: vmmd adds them to its
	// request count, schedd's scale signal ("REPORTED").
	total uint64
}

type reportedExchange struct {
	traceparent string
	deadline    time.Time
}

func (r *reports) pushLocked(line string) {
	r.queue = append(r.queue, line)
	if len(r.queue) > maxQueuedEvents {
		r.queue = r.queue[len(r.queue)-maxQueuedEvents:]
	}
	r.seq++
	r.notifyLocked()
}

// notifyLocked wakes the event watchers.
func (r *reports) notifyLocked() {
	if r.changed != nil {
		close(r.changed)
	}
	r.changed = make(chan struct{})
}

// openChangedLocked records a change of the reported exchanges in flight.
func (r *reports) openChangedLocked() {
	r.openSeq++
	r.notifyLocked()
}

// openCount returns the reported exchanges in flight and their change number.
func (r *reports) openCount() (n int, seq uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.open), r.openSeq
}

// since returns the events after number from, the new last number, and a
// channel closed at the next event.
func (r *reports) since(from uint64) ([]string, uint64, <-chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changed == nil {
		r.changed = make(chan struct{})
	}
	if from >= r.seq {
		return nil, r.seq, r.changed
	}
	n := min(r.seq-from, uint64(len(r.queue)))
	out := append([]string(nil), r.queue[uint64(len(r.queue))-n:]...)
	return out, r.seq, r.changed
}

// SetHTTPCap sets the HTTP cap reported exchanges are admitted against; zero
// or less removes it.
func (c *Counters) SetHTTPCap(n int) {
	c.reports.mu.Lock()
	defer c.reports.mu.Unlock()
	c.reports.httpCap = max(n, 0)
}

// BusyError refuses a reported exchange past the HTTP cap.
type BusyError struct{ Limit, Observed int }

func (e *BusyError) Error() string {
	return fmt.Sprintf("instance HTTP cap %d reached (%d in flight)", e.Limit, e.Observed)
}

// BeginReported admits a reported exchange, already counted in flight by
// AdmitRequest, against the HTTP cap and keeps its traceparent and deadline
// until the returned func runs. Past the cap it returns a *BusyError.
func (c *Counters) BeginReported(traceparent string, deadline time.Time) (func(), error) {
	if c == nil {
		return func() {}, nil
	}
	r := &c.reports
	r.mu.Lock()
	defer r.mu.Unlock()
	if inflight := int(c.inflight.Load()); r.httpCap > 0 && inflight > r.httpCap {
		return nil, &BusyError{Limit: r.httpCap, Observed: inflight}
	}
	if r.open == nil {
		r.open = map[uint64]reportedExchange{}
	}
	r.nextID++
	r.total++
	id := r.nextID
	r.open[id] = reportedExchange{traceparent: traceparent, deadline: deadline}
	r.openChangedLocked()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			delete(r.open, id)
			r.openChangedLocked()
		})
	}, nil
}

// OnlyInflight returns the traceparent and deadline of the instance's one
// piece of work when it is a reported HTTP exchange: one request in flight,
// no session, and that request reported.
func (c *Counters) OnlyInflight() (traceparent string, deadline time.Time, ok bool) {
	if c == nil || c.inflight.Load() != 1 || c.sessions.Load() != 0 {
		return "", time.Time{}, false
	}
	c.reports.mu.Lock()
	defer c.reports.mu.Unlock()
	if len(c.reports.open) != 1 {
		return "", time.Time{}, false
	}
	for _, ex := range c.reports.open {
		return ex.traceparent, ex.deadline, true
	}
	return "", time.Time{}, false
}

// ReportGuest records a reported exchange's guest transport outcome: failed
// when the bridge answered it because its guest connection failed.
func (c *Counters) ReportGuest(failed bool) {
	if c == nil {
		return
	}
	r := &c.reports
	r.mu.Lock()
	defer r.mu.Unlock()
	if !failed {
		if r.streak > 0 {
			r.streak = 0
			r.pushLocked(EventGuestOK)
		}
		return
	}
	r.streak++
	r.pushLocked(EventGuestError + " " + strconv.Itoa(r.streak))
}

// ReportInvoke queues an invoke event; empty metadata queues nothing.
func (c *Counters) ReportInvoke(meta map[string]string) {
	if c == nil || len(meta) == 0 {
		return
	}
	data, err := json.Marshal(meta)
	if err != nil || len(data) > maxEventLine-len(EventInvoke)-2 {
		return
	}
	c.reports.mu.Lock()
	defer c.reports.mu.Unlock()
	c.reports.pushLocked(EventInvoke + " " + string(data))
}

// ReportStuck queues a stuck event.
func (c *Counters) ReportStuck() {
	if c == nil {
		return
	}
	c.reports.mu.Lock()
	defer c.reports.mu.Unlock()
	c.reports.pushLocked(EventStuck)
}

// serveEvents sends resume events and queued events until the client closes
// the connection or ctx ends. Events queued before it connected are not
// sent; a pending resume is. With withOpen it also sends OPEN at the start
// and at each change of the reported exchanges in flight.
func serveEvents(ctx context.Context, conn net.Conn, r *bufio.Reader, c *Counters, withOpen bool) {
	_ = conn.SetReadDeadline(time.Time{})
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, r)
		close(gone)
	}()
	_, sent, _ := c.reports.since(^uint64(0))
	var resumeSent uint64
	openSent, openFirst := uint64(0), true
	for {
		seq, pending, gateChanged := c.pendingResume()
		var lines []string
		if pending && seq != resumeSent {
			lines = append(lines, EventResume)
			resumeSent = seq
		}
		queued, last, reportsChanged := c.reports.since(sent)
		lines = append(lines, queued...)
		sent = last
		// Read after since: a change from here on closes reportsChanged.
		if n, seq := c.reports.openCount(); withOpen && (openFirst || seq != openSent) {
			lines = append(lines, EventOpen+" "+strconv.Itoa(n))
			openSent, openFirst = seq, false
		}
		for _, line := range lines {
			_ = conn.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
			if _, err := io.WriteString(conn, line+"\n"); err != nil {
				return
			}
		}
		select {
		case <-gateChanged:
		case <-reportsChanged:
		case <-gone:
			return
		case <-ctx.Done():
			return
		}
	}
}

// answerReports answers HTTPCAP and INFLIGHT; ok false for other requests.
func answerReports(c *Counters, cmd, arg string) (answer string, keep, ok bool) {
	switch cmd {
	case "HTTPCAP":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 0 {
			return "ERR bad cap", false, true
		}
		c.SetHTTPCap(n)
		return "HTTPCAP " + strconv.Itoa(n), true, true
	case "REPORTED":
		c.reports.mu.Lock()
		total := c.reports.total
		c.reports.mu.Unlock()
		return "REPORTED " + strconv.FormatUint(total, 10), true, true
	case "INFLIGHT":
		tp, deadline, only := c.OnlyInflight()
		if !only {
			return "NONE", true, true
		}
		if tp == "" {
			tp = "-"
		}
		var ms int64
		if !deadline.IsZero() {
			ms = deadline.UnixMilli()
		}
		return "ONE " + tp + " " + strconv.FormatInt(ms, 10), true, true
	}
	return "", false, false
}

// SetHTTPCap sets the bridge's HTTP cap for reported exchanges (0: none). A
// bridge from before reported exchanges answers ErrUnsupported and closes
// the connection.
func (c *ControlClient) SetHTTPCap(ctx context.Context, n int) error {
	line, err := c.roundTrip(ctx, "HTTPCAP "+strconv.Itoa(max(n, 0)))
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return ErrUnsupported
		}
		return fmt.Errorf("bridge control httpcap: %w", err)
	}
	if line != "HTTPCAP "+strconv.Itoa(max(n, 0)) {
		return fmt.Errorf("bridge control httpcap: unexpected answer %q", line)
	}
	return nil
}

// Reported reads how many reported exchanges the bridge has admitted since
// it started.
func (c *ControlClient) Reported(ctx context.Context) (uint64, error) {
	line, err := c.roundTrip(ctx, "REPORTED")
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return 0, ErrUnsupported
		}
		return 0, fmt.Errorf("bridge control reported: %w", err)
	}
	n, ok := strings.CutPrefix(line, "REPORTED ")
	total, err := strconv.ParseUint(n, 10, 64)
	if !ok || err != nil {
		return 0, fmt.Errorf("bridge control reported: unexpected answer %q", line)
	}
	return total, nil
}

// Inflight reads the traceparent and deadline of the instance's only work
// when it is a reported HTTP exchange (Counters.OnlyInflight).
func (c *ControlClient) Inflight(ctx context.Context) (traceparent string, deadline time.Time, ok bool, err error) {
	line, err := c.roundTrip(ctx, "INFLIGHT")
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return "", time.Time{}, false, ErrUnsupported
		}
		return "", time.Time{}, false, fmt.Errorf("bridge control inflight: %w", err)
	}
	if line == "NONE" {
		return "", time.Time{}, false, nil
	}
	fields := strings.Fields(line)
	if len(fields) != 3 || fields[0] != "ONE" {
		return "", time.Time{}, false, fmt.Errorf("bridge control inflight: unexpected answer %q", line)
	}
	ms, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || ms < 0 {
		return "", time.Time{}, false, fmt.Errorf("bridge control inflight: bad deadline %q", fields[2])
	}
	if fields[1] != "-" {
		traceparent = fields[1]
	}
	if ms > 0 {
		deadline = time.UnixMilli(ms)
	}
	return traceparent, deadline, true, nil
}

// EventWatcher is vmmd's event connection to one bridge.
type EventWatcher struct {
	conn net.Conn
	r    *bufio.Reader
}

// NewEventWatcher runs the hello on conn, a connection the caller dialed and
// whose peer it checked, and switches it to events. A bridge from before
// events answers ErrUnsupported; it has closed the connection. It does not
// close conn on failure.
func NewEventWatcher(ctx context.Context, conn net.Conn, instance string) (*EventWatcher, error) {
	return newEventWatcher(ctx, conn, instance, "EVENTS\n")
}

// NewOpenEventWatcher is NewEventWatcher that also asks for OPEN events. A
// bridge from before OPEN sends none.
func NewOpenEventWatcher(ctx context.Context, conn net.Conn, instance string) (*EventWatcher, error) {
	return newEventWatcher(ctx, conn, instance, "EVENTS OPEN\n")
}

func newEventWatcher(ctx context.Context, conn net.Conn, instance, request string) (*EventWatcher, error) {
	c, err := NewControlClient(ctx, conn, instance)
	if err != nil {
		return nil, err
	}
	if c.r.Buffered() != 0 {
		return nil, errors.New("bridge control events: unexpected bytes after hello")
	}
	_ = conn.SetDeadline(time.Now().Add(controlWriteTimeout))
	if _, err := io.WriteString(conn, request); err != nil {
		return nil, fmt.Errorf("bridge control events: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &EventWatcher{conn: conn, r: bufio.NewReaderSize(conn, maxEventLine)}, nil
}

// Next blocks until the bridge sends an event, or the connection ends. An
// older bridge's refusal of EVENTS is ErrUnsupported.
func (w *EventWatcher) Next() (Event, error) {
	line, err := w.r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return Event{}, errors.New("bridge event line too long")
		}
		return Event{}, err
	}
	return parseEvent(strings.TrimSuffix(string(line), "\n"))
}

func parseEvent(line string) (Event, error) {
	kind, arg, _ := strings.Cut(line, " ")
	switch kind {
	case EventResume, EventGuestOK, EventStuck:
		return Event{Kind: kind}, nil
	case EventGuestError:
		n, err := strconv.Atoi(arg)
		if err != nil || n <= 0 {
			return Event{}, fmt.Errorf("bridge event: bad streak %q", arg)
		}
		return Event{Kind: kind, Streak: n}, nil
	case EventOpen:
		n, err := strconv.Atoi(arg)
		if err != nil || n < 0 {
			return Event{}, fmt.Errorf("bridge event: bad open count %q", arg)
		}
		return Event{Kind: kind, Open: n}, nil
	case EventInvoke:
		var meta map[string]string
		if err := json.Unmarshal([]byte(arg), &meta); err != nil {
			return Event{}, fmt.Errorf("bridge event: bad invoke: %w", err)
		}
		return Event{Kind: kind, Invoke: meta}, nil
	case "ERR":
		if strings.Contains(arg, "unknown request") {
			return Event{}, ErrUnsupported
		}
		return Event{}, fmt.Errorf("bridge refused events: %s", arg)
	}
	return Event{}, fmt.Errorf("bridge event: unknown %q", line)
}

// Close closes the connection; a blocked Next returns.
func (w *EventWatcher) Close() error { return w.conn.Close() }
