package storage

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"sync/atomic"
	"time"
)

// s3UploadLimits bounds how long an upload waits on a connection that has
// gone silent, and how often it starts over.
//
// production-us, December 2026: connections to OVH's store stopped being
// acknowledged in the middle of a part while others kept working. Only the
// kernel noticed, after about 15 minutes of retransmits, and three such
// stalls in a row failed the upload. Deployments and node rollouts waited.
type s3UploadLimits struct {
	// writeStall is how long one write to the connection may make no
	// progress. It is not a limit on a part: a slow upload that keeps
	// moving is never cut.
	writeStall time.Duration
	// attempts and maxBackoff apply to each part and each single PUT. Other
	// requests keep the client's own, smaller number of attempts, so a wake
	// that cannot read a snapshot still fails over quickly.
	attempts   int
	maxBackoff time.Duration
}

var defaultS3UploadLimits = s3UploadLimits{writeStall: 20 * time.Second, attempts: 8, maxBackoff: 5 * time.Second}

type dialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// withWriteStall returns dial with every connection's writes limited to
// stall without progress. What the kernel has already buffered is not
// covered; the transport's ResponseHeaderTimeout covers the wait after the
// last write.
func withWriteStall(dial dialContextFunc, stall time.Duration) dialContextFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &writeStallConn{Conn: conn, stall: stall}, nil
	}
}

// writeStallConn fails a Write that makes no progress for stall. The HTTP
// transport writes at most 32 KiB at a time, so each Write is progress.
type writeStallConn struct {
	net.Conn
	stall time.Duration
	// own is the write deadline the connection's user set, which still holds:
	// crypto/tls allows itself 5 s to say goodbye on a dead connection.
	own atomic.Pointer[time.Time]
}

func (c *writeStallConn) SetDeadline(t time.Time) error {
	c.own.Store(&t)
	return c.Conn.SetDeadline(t)
}

func (c *writeStallConn) SetWriteDeadline(t time.Time) error {
	c.own.Store(&t)
	return c.Conn.SetWriteDeadline(t)
}

func (c *writeStallConn) Write(p []byte) (int, error) {
	deadline, stalled := time.Now().Add(c.stall), true
	if own := c.own.Load(); own != nil && !own.IsZero() && own.Before(deadline) {
		deadline, stalled = *own, false
	}
	if err := c.Conn.SetWriteDeadline(deadline); err != nil {
		return 0, err
	}
	n, err := c.Conn.Write(p)
	if stalled && errors.Is(err, os.ErrDeadlineExceeded) {
		slog.Default().Warn("storage: s3 connection stalled; closing it", "remote", c.RemoteAddr().String(), "stall", c.stall.String())
	}
	return n, err
}
