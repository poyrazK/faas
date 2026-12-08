package instancebridge

// Resume events (gate.go): after "WATCH" a control connection carries one
// "RESUME" line per burst held at a quiet gate, and nothing else.

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"time"
)

// serveWatch sends a resume event for each burst held at the gate until the
// client closes the connection or ctx ends. A watcher that connects during a
// burst (vmmd restarted) gets its event at once.
func serveWatch(ctx context.Context, conn net.Conn, r *bufio.Reader, c *Counters) {
	_ = conn.SetReadDeadline(time.Time{})
	gone := make(chan struct{})
	go func() {
		// The client sends nothing more; a read ending is the client gone.
		_, _ = io.Copy(io.Discard, r)
		close(gone)
	}()
	var sent uint64
	for {
		seq, pending, changed := c.pendingResume()
		if pending && seq != sent {
			_ = conn.SetWriteDeadline(time.Now().Add(controlWriteTimeout))
			if _, err := io.WriteString(conn, "RESUME\n"); err != nil {
				return
			}
			sent = seq
		}
		select {
		case <-changed:
		case <-gone:
			return
		case <-ctx.Done():
			return
		}
	}
}

// ResumeWatcher is vmmd's resume event connection to one bridge.
type ResumeWatcher struct {
	conn net.Conn
	r    *bufio.Reader
}

// NewResumeWatcher runs the hello on conn, a connection the caller dialed
// and whose peer it checked, and switches it to resume events. It does not
// close conn on failure.
func NewResumeWatcher(ctx context.Context, conn net.Conn, instance string) (*ResumeWatcher, error) {
	c, err := NewControlClient(ctx, conn, instance)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(controlWriteTimeout))
	if _, err := io.WriteString(conn, "WATCH\n"); err != nil {
		return nil, fmt.Errorf("bridge control watch: %w", err)
	}
	_ = conn.SetDeadline(time.Time{})
	return &ResumeWatcher{conn: conn, r: c.r}, nil
}

// Next blocks until the bridge raises a resume, or the connection ends.
func (w *ResumeWatcher) Next() error {
	line, err := readControlLine(w.r)
	if err != nil {
		return err
	}
	if line != "RESUME" {
		return fmt.Errorf("bridge control watch: unexpected event %q", line)
	}
	return nil
}

// Close closes the connection; a blocked Next returns.
func (w *ResumeWatcher) Close() error { return w.conn.Close() }
