package instancebridge

// Control socket (connection-survival ADR §2 "Gate and counters", phase P1d).
// Every byte for an instance passes through its bridge, and the bridge
// outlives vmmd, so the bridge counts the instance's activity. vmmd keeps one
// long-lived connection to each bridge's control socket and reads the
// counters.
//
// A control connection is line based:
//
//	client → bridge  "FAAS-IBRIDGE-CTL/1\n"
//	bridge → client  "HELLO <instance>\n"
//	client → bridge  "STATS\n"
//	bridge → client  "STATS <inflight> <sessions> <last-end-unix-nanos>\n"
//	client → bridge  "GATE\n"
//	bridge → client  "GATE <open|quiet|frozen|closing>\n"
//	client → bridge  "QUIESCE <min-idle-nanos>\n"
//	bridge → client  "IDLE\n" (the gate is now quiet) or "BUSY\n"
//	client → bridge  "FREEZE <min-idle-nanos>\n"
//	bridge → client  "IDLE\n" (the gate is now frozen) or "BUSY\n"
//	client → bridge  "OPEN\n"
//	bridge → client  "OPEN\n"
//	client → bridge  "CLOSE <grace-nanos> <reason>\n"
//	bridge → client  "CLOSED <sessions-ended>\n"
//	client → bridge  "WATCH\n"
//	bridge → client  "RESUME\n" once per burst held at a quiet gate (gate.go)
//	client → bridge  "EVENTS\n" or "EVENTS OPEN\n"
//	bridge → client  resume and reported-exchange events (events.go);
//	                 with OPEN also "OPEN <reported-in-flight>\n"
//	client → bridge  "HTTPCAP <n>\n"
//	bridge → client  "HTTPCAP <n>\n"
//	client → bridge  "REPORTED\n"
//	bridge → client  "REPORTED <reported-exchanges-admitted>\n"
//	client → bridge  "INFLIGHT\n"
//	bridge → client  "ONE <traceparent|-> <deadline-unix-ms>\n" or "NONE\n"
//
// The gate requests are slice 2's; FREEZE, CLOSE and the frozen and closing
// states are slice 3's. A slice 2 bridge answers them with an error and
// closes the connection (ErrUnsupported); vmmd then treats it as it did
// before slice 3, closing the bridge at a freeze. A slice 1 bridge
// answers GATE with an error and closes the connection, so vmmd learns it
// has no gate, redials, and never quiesces it. STATS keeps its slice 1 form, so a slice 1 vmmd
// still reads a newer bridge. After WATCH the connection
// carries only resume events; vmmd keeps a second connection for them.
// The client checks that the hello names the instance it expects before it
// trusts any counter. Unknown requests are answered "ERR <message>" and the
// connection closes.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ControlHello is the protocol name and major version of a control
// connection.
const ControlHello = "FAAS-IBRIDGE-CTL/1"

const (
	maxControlLine      = 256
	controlIdleTimeout  = 2 * time.Minute
	controlWriteTimeout = 5 * time.Second
)

// Counters is an instance's activity as its bridge sees it: HTTP requests in
// flight, open raw, TCP and UDP sessions, and when the last of either ended.
// The zero value is ready to use.
type Counters struct {
	inflight atomic.Int64
	sessions atomic.Int64
	lastEnd  atomic.Int64 // unix nanos; 0 until something ends
	now      func() time.Time

	// ResumeWait is how long a quiet gate holds new work (gate.go); zero
	// means DefaultResumeWait. Set it before first use.
	ResumeWait time.Duration

	// The gate (gate.go). mu guards these, and every increment of inflight
	// and sessions.
	mu        sync.Mutex
	state     string // a Gate* state; "" is open
	held      int
	resumeSeq uint64
	opened    chan struct{} // closed when a quiet gate leaves quiet
	changed   chan struct{} // closed when the gate or the held work changes
	// live cancels each admitted session, for a retirement.
	live    map[uint64]context.CancelCauseFunc
	liveSeq uint64

	// reports is what the bridge tells vmmd of the exchanges forwardd
	// carries (events.go). It has its own lock.
	reports reports
}

// Stats is a snapshot of Counters.
type Stats struct {
	Inflight int64
	Sessions int64
	// LastEnd is when the last request or session ended; zero if none has.
	LastEnd time.Time
	// Gate is the gate state (GateOpen, ...). Snapshot fills it; STATS on the wire
	// does not carry it (ControlClient.Gate reads it).
	Gate string
}

// Busy reports whether anything is in flight.
func (s Stats) Busy() bool { return s.Inflight > 0 || s.Sessions > 0 }

// ender returns the func that ends one admitted request or session. It is
// safe to call more than once; only the first call counts.
func (c *Counters) ender(n *atomic.Int64) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			c.lastEnd.Store(c.clock().UnixNano())
			n.Add(-1)
		})
	}
}

func (c *Counters) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// Snapshot reads the counters and the gate state.
func (c *Counters) Snapshot() Stats {
	s := Stats{Inflight: c.inflight.Load(), Sessions: c.sessions.Load(), Gate: c.GateState()}
	if end := c.lastEnd.Load(); end != 0 {
		s.LastEnd = time.Unix(0, end)
	}
	return s
}

// ServeControl answers control connections on ln until ctx ends, then
// returns ctx's error, or until accepting fails. instance is the name the
// hello reports.
func ServeControl(ctx context.Context, ln net.Listener, instance string, c *Counters) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("accept control connection: %w", err)
		}
		go serveControlConn(ctx, conn, instance, c)
	}
}

func serveControlConn(ctx context.Context, conn net.Conn, instance string, c *Counters) {
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	r := bufio.NewReaderSize(conn, maxControlLine)
	_ = conn.SetReadDeadline(time.Now().Add(controlIdleTimeout))
	hello, err := readControlLine(r)
	if err != nil {
		return
	}
	if hello != ControlHello {
		_, _ = fmt.Fprintf(conn, "ERR unsupported control protocol\n")
		return
	}
	if _, err := fmt.Fprintf(conn, "HELLO %s\n", instance); err != nil {
		return
	}
	for {
		// vmmd polls; a silent connection is a dead client.
		_ = conn.SetReadDeadline(time.Now().Add(controlIdleTimeout))
		req, err := readControlLine(r)
		if err != nil {
			return
		}
		cmd, arg, _ := strings.Cut(req, " ")
		switch cmd {
		case "WATCH":
			serveWatch(ctx, conn, r, c)
			return
		case "EVENTS":
			serveEvents(ctx, conn, r, c, arg == "OPEN")
			return
		}
		answer, keep := answerControl(ctx, conn, c, cmd, arg)
		if answer != "" {
			if _, err := fmt.Fprintf(conn, "%s\n", answer); err != nil {
				return
			}
		}
		if !keep {
			return
		}
	}
}

// answerControl answers one request. keep false ends the connection, after
// the answer if there is one.
func answerControl(ctx context.Context, conn net.Conn, c *Counters, cmd, arg string) (answer string, keep bool) {
	switch cmd {
	case "STATS":
		s := c.Snapshot()
		var end int64
		if !s.LastEnd.IsZero() {
			end = s.LastEnd.UnixNano()
		}
		return fmt.Sprintf("STATS %d %d %d", s.Inflight, s.Sessions, end), true
	case "GATE":
		return "GATE " + c.GateState(), true
	case "QUIESCE", "FREEZE":
		return answerCloseGate(c, cmd, arg)
	case "CLOSE":
		// The grace period may outlast the idle deadline; the client waits
		// for it.
		_ = conn.SetReadDeadline(time.Time{})
		return answerRetire(ctx, c, arg)
	case "OPEN":
		c.Open()
		return "OPEN", true
	}
	if answer, keep, ok := answerReports(c, cmd, arg); ok {
		return answer, keep
	}
	return "ERR unknown request", false
}

// answerCloseGate answers QUIESCE or FREEZE.
func answerCloseGate(c *Counters, cmd, arg string) (string, bool) {
	minIdle, err := strconv.ParseInt(arg, 10, 64)
	if err != nil || minIdle < 0 {
		return "ERR bad idle time", false
	}
	closeGate := c.Quiesce
	if cmd == "FREEZE" {
		closeGate = c.Freeze
	}
	if closeGate(time.Duration(minIdle)) {
		return "IDLE", true
	}
	return "BUSY", true
}

// answerRetire answers CLOSE <grace-nanos> <reason>.
func answerRetire(ctx context.Context, c *Counters, arg string) (string, bool) {
	graceArg, reason, _ := strings.Cut(arg, " ")
	grace, err := strconv.ParseInt(graceArg, 10, 64)
	if err != nil || grace < 0 || !validCloseReason(reason) {
		return "ERR bad close request", false
	}
	n, err := c.Retire(ctx, time.Duration(grace), reason)
	if err != nil {
		return "", false
	}
	return "CLOSED " + strconv.Itoa(n), true
}

// readControlLine reads one line of at most maxControlLine bytes, without
// its newline.
func readControlLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadSlice('\n')
	if err != nil {
		if errors.Is(err, bufio.ErrBufferFull) {
			return "", errors.New("control line too long")
		}
		return "", err
	}
	return strings.TrimSuffix(string(line), "\n"), nil
}

// ControlClient is vmmd's connection to one bridge's control socket. It is
// safe for concurrent use; requests are serialized.
type ControlClient struct {
	// Timeout bounds each request from the moment it holds the connection;
	// zero means 5 s. A context deadline that comes sooner still applies.
	// Set it before first use.
	Timeout time.Duration

	mu   sync.Mutex
	conn net.Conn
	r    *bufio.Reader
}

const defaultControlTimeout = 5 * time.Second

// DialControl connects to a bridge's control socket at path and checks that
// it serves instance.
func DialControl(ctx context.Context, path, instance string) (*ControlClient, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("dial bridge control socket: %w", err)
	}
	c, err := NewControlClient(ctx, conn, instance)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return c, nil
}

// NewControlClient runs the hello on conn, a connection the caller dialed
// and whose peer it checked, and returns the client. It does not close conn
// on failure.
func NewControlClient(ctx context.Context, conn net.Conn, instance string) (*ControlClient, error) {
	c := &ControlClient{conn: conn, r: bufio.NewReaderSize(conn, maxControlLine)}
	if err := c.hello(ctx, instance); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *ControlClient) hello(ctx context.Context, instance string) error {
	line, err := c.roundTrip(ctx, ControlHello)
	if err != nil {
		return fmt.Errorf("bridge control hello: %w", err)
	}
	got, ok := strings.CutPrefix(line, "HELLO ")
	if !ok {
		return fmt.Errorf("bridge control hello: unexpected answer %q", line)
	}
	if got != instance {
		return fmt.Errorf("bridge control hello: bridge serves %q, want %q", got, instance)
	}
	return nil
}

// Stats reads the bridge's counters.
func (c *ControlClient) Stats(ctx context.Context) (Stats, error) {
	line, err := c.roundTrip(ctx, "STATS")
	if err != nil {
		return Stats{}, fmt.Errorf("bridge control stats: %w", err)
	}
	return parseStats(line)
}

func parseStats(line string) (Stats, error) {
	fields := strings.Fields(line)
	if len(fields) != 4 || fields[0] != "STATS" {
		return Stats{}, fmt.Errorf("bridge control stats: unexpected answer %q", line)
	}
	var n [3]int64
	for i, f := range fields[1:] {
		v, err := strconv.ParseInt(f, 10, 64)
		if err != nil || v < 0 {
			return Stats{}, fmt.Errorf("bridge control stats: bad counter %q", f)
		}
		n[i] = v
	}
	s := Stats{Inflight: n[0], Sessions: n[1]}
	if n[2] != 0 {
		s.LastEnd = time.Unix(0, n[2])
	}
	return s, nil
}

// ErrNoGate is ControlClient.Gate's answer from a bridge without a gate
// (slice 1). That bridge has closed the connection.
var ErrNoGate = errors.New("bridge has no gate")

// Gate reads the bridge's gate state. A slice 1 bridge answers ErrNoGate and
// closes the connection: the caller must dial again for any further request.
func (c *ControlClient) Gate(ctx context.Context) (string, error) {
	line, err := c.roundTrip(ctx, "GATE")
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return "", ErrNoGate
		}
		return "", fmt.Errorf("bridge control gate: %w", err)
	}
	state, ok := strings.CutPrefix(line, "GATE ")
	if !ok || !knownGateState(state) {
		return "", fmt.Errorf("bridge control gate: unexpected answer %q", line)
	}
	return state, nil
}

// Quiesce asks the bridge to close its gate if the instance has been idle
// for minIdle (gate.go). It reports whether the gate is quiet.
func (c *ControlClient) Quiesce(ctx context.Context, minIdle time.Duration) (bool, error) {
	line, err := c.roundTrip(ctx, "QUIESCE "+strconv.FormatInt(int64(max(minIdle, 0)), 10))
	if err != nil {
		return false, fmt.Errorf("bridge control quiesce: %w", err)
	}
	switch line {
	case "IDLE":
		return true, nil
	case "BUSY":
		return false, nil
	}
	return false, fmt.Errorf("bridge control quiesce: unexpected answer %q", line)
}

// ErrUnsupported is the answer to FREEZE or CLOSE from a bridge that
// predates them (slice 2). That bridge has closed the connection.
var ErrUnsupported = errors.New("bridge does not support this gate request")

// Freeze asks the bridge to freeze its gate if the instance has been idle
// for minIdle (gate.go). It reports whether the gate is frozen.
func (c *ControlClient) Freeze(ctx context.Context, minIdle time.Duration) (bool, error) {
	line, err := c.roundTrip(ctx, "FREEZE "+strconv.FormatInt(int64(max(minIdle, 0)), 10))
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return false, ErrUnsupported
		}
		return false, fmt.Errorf("bridge control freeze: %w", err)
	}
	switch line {
	case "IDLE":
		return true, nil
	case "BUSY":
		return false, nil
	}
	return false, fmt.Errorf("bridge control freeze: unexpected answer %q", line)
}

// Retire closes the bridge's gate for good (gate.go): open work gets up to
// grace to end, then the bridge ends the remaining sessions with reason. It
// returns how many sessions the bridge ended. reason is one of the ADR §4
// close reasons.
func (c *ControlClient) Retire(ctx context.Context, grace time.Duration, reason string) (int, error) {
	if !validCloseReason(reason) {
		return 0, fmt.Errorf("bridge control close: bad reason %q", reason)
	}
	grace = min(max(grace, 0), MaxCloseGrace)
	line, err := c.roundTripFor(ctx, "CLOSE "+strconv.FormatInt(int64(grace), 10)+" "+reason, grace)
	if err != nil {
		if strings.Contains(err.Error(), "unknown request") {
			return 0, ErrUnsupported
		}
		return 0, fmt.Errorf("bridge control close: %w", err)
	}
	n, ok := strings.CutPrefix(line, "CLOSED ")
	ended, err := strconv.Atoi(n)
	if !ok || err != nil || ended < 0 {
		return 0, fmt.Errorf("bridge control close: unexpected answer %q", line)
	}
	return ended, nil
}

// Close reasons (connection-survival ADR §4).
const (
	CloseRestart  = "restart"
	CloseCap      = "cap"
	CloseIdle     = "idle"
	CloseTeardown = "teardown"
	CloseDrain    = "drain"
	CloseReboot   = "reboot"
)

func validCloseReason(reason string) bool {
	switch reason {
	case CloseRestart, CloseCap, CloseIdle, CloseTeardown, CloseDrain, CloseReboot:
		return true
	}
	return false
}

func knownGateState(state string) bool {
	switch state {
	case GateOpen, GateQuiet, GateFrozen, GateClosing:
		return true
	}
	return false
}

// Open reopens the bridge's gate.
func (c *ControlClient) Open(ctx context.Context) error {
	line, err := c.roundTrip(ctx, "OPEN")
	if err != nil {
		return fmt.Errorf("bridge control open: %w", err)
	}
	if line != "OPEN" {
		return fmt.Errorf("bridge control open: unexpected answer %q", line)
	}
	return nil
}

func (c *ControlClient) roundTrip(ctx context.Context, req string) (string, error) {
	return c.roundTripFor(ctx, req, 0)
}

// roundTripFor is roundTrip for a request the bridge may take extra time
// beyond the timeout to answer.
func (c *ControlClient) roundTripFor(ctx context.Context, req string, extra time.Duration) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The request's time starts once it holds the connection: a request
	// queued behind a slow one must not spend its budget waiting.
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = defaultControlTimeout
	}
	timeout += extra
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = c.conn.SetDeadline(deadline)
	if _, err := io.WriteString(c.conn, req+"\n"); err != nil {
		return "", err
	}
	line, err := readControlLine(c.r)
	if err != nil {
		return "", err
	}
	if msg, ok := strings.CutPrefix(line, "ERR "); ok {
		return "", fmt.Errorf("bridge refused %s: %s", req, msg)
	}
	return line, nil
}

// Close closes the connection.
func (c *ControlClient) Close() error { return c.conn.Close() }
