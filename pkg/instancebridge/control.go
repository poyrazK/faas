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
//	bridge → client  "STATS <inflight> <sessions> <last-end-unix-nanos> <gate>\n"
//	client → bridge  "QUIESCE <min-idle-nanos>\n"
//	bridge → client  "IDLE\n" (the gate is now quiet) or "BUSY\n"
//	client → bridge  "OPEN\n"
//	bridge → client  "OPEN\n"
//	client → bridge  "WATCH\n"
//	bridge → client  "RESUME\n" once per burst held at a quiet gate (gate.go)
//
// <gate> is "open" or "quiet" (slice 2). A slice 1 bridge sends no <gate>
// and has none, so vmmd never quiesces it. After WATCH the connection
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
	quiet     bool
	held      int
	resumeSeq uint64
	opened    chan struct{} // closed when a quiet gate reopens
	changed   chan struct{} // closed when the gate or the held work changes
}

// Stats is a snapshot of Counters.
type Stats struct {
	Inflight int64
	Sessions int64
	// LastEnd is when the last request or session ended; zero if none has.
	LastEnd time.Time
	// Gate is GateOpen or GateQuiet, or empty for a bridge without a gate
	// (slice 1).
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
		case "STATS":
			s := c.Snapshot()
			var end int64
			if !s.LastEnd.IsZero() {
				end = s.LastEnd.UnixNano()
			}
			if _, err := fmt.Fprintf(conn, "STATS %d %d %d %s\n", s.Inflight, s.Sessions, end, s.Gate); err != nil {
				return
			}
		case "QUIESCE":
			minIdle, err := strconv.ParseInt(arg, 10, 64)
			if err != nil || minIdle < 0 {
				_, _ = fmt.Fprintf(conn, "ERR bad idle time\n")
				return
			}
			answer := "BUSY"
			if c.Quiesce(time.Duration(minIdle)) {
				answer = "IDLE"
			}
			if _, err := fmt.Fprintf(conn, "%s\n", answer); err != nil {
				return
			}
		case "OPEN":
			c.Open()
			if _, err := fmt.Fprintf(conn, "OPEN\n"); err != nil {
				return
			}
		case "WATCH":
			serveWatch(ctx, conn, r, c)
			return
		default:
			_, _ = fmt.Fprintf(conn, "ERR unknown request\n")
			return
		}
	}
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
	mu   sync.Mutex
	conn net.Conn
	r    *bufio.Reader
}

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
	if len(fields) < 4 || len(fields) > 5 || fields[0] != "STATS" {
		return Stats{}, fmt.Errorf("bridge control stats: unexpected answer %q", line)
	}
	var gate string
	if len(fields) == 5 {
		gate = fields[4]
		if gate != GateOpen && gate != GateQuiet {
			return Stats{}, fmt.Errorf("bridge control stats: bad gate %q", gate)
		}
	}
	var n [3]int64
	for i, f := range fields[1:4] {
		v, err := strconv.ParseInt(f, 10, 64)
		if err != nil || v < 0 {
			return Stats{}, fmt.Errorf("bridge control stats: bad counter %q", f)
		}
		n[i] = v
	}
	s := Stats{Inflight: n[0], Sessions: n[1], Gate: gate}
	if n[2] != 0 {
		s.LastEnd = time.Unix(0, n[2])
	}
	return s, nil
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
	c.mu.Lock()
	defer c.mu.Unlock()
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Second)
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
