package sandboxproto

// Resumable calls (adr: 20270101161500 §5). A snapshot closes every vsock
// connection of its guest, and a moved session's VM is on another node, so a
// call that must outlive either is not one connection but a Link: both ends
// keep the frames the other has not acknowledged, and when the connection
// under it breaks, the caller opens another with call_resume, each side says
// how many frames it has, and the other sends the rest again. Frames count
// themselves: both directions are ordered, so no frame carries a number.
//
// The host asks for one with Request.CallID. A call without one is a single
// connection, as ever.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// OpCallResume continues the call CallID on a new connection; Received
	// counts the guest's frames its caller has.
	OpCallResume = "call_resume"

	// FrameResumed answers call_resume: ResumedFrame. Guest to host.
	FrameResumed uint32 = 13
	// FrameAck counts the frames its sender needs no more, 8 bytes big-endian.
	// Either way.
	FrameAck uint32 = 14
	// FrameAbandon ends a resumable call whose caller left for good; a
	// connection that only breaks does not. Host to guest, sent by vmmd.
	FrameAbandon uint32 = 15

	// CodeUnknownCall: the guest holds no such call, or gave it up.
	CodeUnknownCall = "unknown_call"

	// CallOverTrailer is the SandboxCall trailer of a call that cannot be
	// continued although its connection, not its work, ended.
	CallOverTrailer = "sandbox-call-over"

	// linkWindow bounds the unacknowledged bytes each side keeps.
	linkWindow = 1 << 20
	// linkAckEvery is how much a side takes before it acknowledges.
	linkAckEvery = linkWindow / 4
	// linkFrameCost is a frame's own cost to the window, so empty frames
	// count too.
	linkFrameCost = 64
)

// ResumedFrame says how many of the caller's frames the guest has.
type ResumedFrame struct {
	Received int64 `json:"received"`
}

// ErrCallLost ends a resumable call nothing continued in time.
var ErrCallLost = errors.New("sandbox protocol: the call's connection was lost")

// resumableOps are the operations that may wait or stream for as long as
// their caller likes. Every other one is short, and a pause waits for it.
var resumableOps = map[string]bool{
	OpExec: true, OpExecOutput: true, OpExecReady: true, OpCodeRun: true, OpCodeRunStream: true,
	OpPortConnect: true, OpEvents: true, OpStackWait: true, OpFileWatch: true,
}

// Resumable reports whether the request may carry a CallID. A passive watch
// holds nothing back, so a pause ends it.
func (r Request) Resumable() bool { return resumableOps[r.Op] && !r.Passive }

func (r Request) validateResumable() error {
	switch {
	case r.Op == OpCallResume:
		if uuid.Validate(r.CallID) != nil || r.Received < 0 {
			return errors.New("call_resume needs call_id, a UUID, and received")
		}
	case r.Received != 0:
		return errors.New("received goes with call_resume")
	case r.CallID != "" && (uuid.Validate(r.CallID) != nil || !r.Resumable()):
		return fmt.Errorf("call_id must be a UUID, and %s cannot be resumed", r.Op)
	}
	return nil
}

// FrameConn is one connection's frames; *Conn is one.
type FrameConn interface {
	Write(ctx context.Context, frameType uint32, body []byte) error
	Read(ctx context.Context) (uint32, []byte, error)
	Close() error
}

// Link is a call's frames over any number of connections, one at a time.
// Writes are safe from many goroutines; reads are not.
type Link struct {
	// lost is how long the link waits without a connection.
	lost time.Duration
	// onDetach, when set, is called in a goroutine of its own each time the
	// connection breaks: the host's side then opens another.
	onDetach func()

	// order is held by a writer from its place in line to its frame's.
	order sync.Mutex
	// wire is held while anything is written to cur or cur changes.
	wire sync.Mutex

	mu  sync.Mutex
	cur FrameConn
	// changed closes, and is replaced, whenever the state below changes.
	changed chan struct{}
	err     error
	timer   *time.Timer
	// sent are the frames from acked on that the other side has not
	// acknowledged, sentBytes their cost.
	sent      []Frame
	acked     int64
	sentBytes int
	// in are frames received and not read yet; received counts all.
	in       []Frame
	received int64
	inBytes  int
	// taken counts the frames read, unacked their cost since the last ack.
	taken   int64
	unacked int
}

// NewLink is a link without a connection yet; Attach gives it one.
func NewLink(lost time.Duration, onDetach func()) *Link {
	l := &Link{lost: lost, onDetach: onDetach, changed: make(chan struct{})}
	l.timer = time.AfterFunc(lost, func() { l.Fail(ErrCallLost) })
	return l
}

// AdoptLink is a link whose call conn already carries: sent are the frames
// written to it so far.
func AdoptLink(ctx context.Context, conn FrameConn, sent []Frame, lost time.Duration, onDetach func()) *Link {
	l := NewLink(lost, onDetach)
	l.mu.Lock()
	l.timer.Stop()
	l.sent, l.cur = sent, conn
	for _, f := range sent {
		l.sentBytes += len(f.Body) + linkFrameCost
	}
	l.mu.Unlock()
	go l.pump(ctx, conn)
	return l
}

func (l *Link) changeLocked() {
	close(l.changed)
	l.changed = make(chan struct{})
}

// Fail ends the link; the first reason stays.
func (l *Link) Fail(err error) {
	l.mu.Lock()
	if l.err == nil {
		l.err = err
		l.timer.Stop()
		l.changeLocked()
	}
	cur := l.cur
	l.cur = nil
	l.mu.Unlock()
	if cur != nil {
		_ = cur.Close()
	}
}

// Close ends the link and its connection.
func (l *Link) Close() error {
	l.Fail(ErrCallLost)
	return nil
}

// Received counts the frames this side has, for the other to send the rest.
func (l *Link) Received() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.received
}

// Detach closes the current connection, if any, and keeps the call.
func (l *Link) Detach() {
	l.mu.Lock()
	cur := l.cur
	l.mu.Unlock()
	if cur != nil {
		l.detach(cur)
	}
}

func (l *Link) detach(from FrameConn) {
	_ = from.Close()
	l.mu.Lock()
	gone := l.cur == from && l.err == nil
	if gone {
		l.cur = nil
		l.timer.Reset(l.lost)
		l.changeLocked()
	}
	l.mu.Unlock()
	if gone && l.onDetach != nil {
		go l.onDetach()
	}
}

// Attach makes conn the link's connection. have is how many of this side's
// frames the other has; hello, when set, is written to conn first and is
// given this side's own count, which no frame can change meanwhile.
func (l *Link) Attach(ctx context.Context, conn FrameConn, have int64, hello func(received int64) error) error {
	l.Detach() // A writer stuck on the old connection holds wire.
	l.wire.Lock()
	defer l.wire.Unlock()
	l.Detach()
	l.mu.Lock()
	if l.err != nil {
		defer l.mu.Unlock()
		return l.err
	}
	if have < l.acked || have > l.acked+int64(len(l.sent)) {
		defer l.mu.Unlock()
		return fmt.Errorf("sandbox protocol: the other side has %d frames; %d to %d can be sent again", have, l.acked, l.acked+int64(len(l.sent)))
	}
	l.trimLocked(have)
	again := append([]Frame(nil), l.sent...)
	// From here no frame of an older connection counts, and no other writer
	// gets to conn before wire is released.
	received := l.received
	l.cur = conn
	l.timer.Stop()
	l.changeLocked()
	l.mu.Unlock()
	if hello != nil {
		if err := hello(received); err != nil {
			l.detach(conn)
			return err
		}
	}
	// The other side reads at once, whatever its caller does, so sending
	// again does not wait for that caller.
	go l.pump(ctx, conn)
	for _, f := range again {
		if err := conn.Write(ctx, f.Type, f.Body); err != nil {
			go l.detach(conn)
			return nil // The next connection sends them.
		}
	}
	return nil
}

// trimLocked forgets the frames the other side has.
func (l *Link) trimLocked(have int64) {
	n := have - l.acked
	if n <= 0 || n > int64(len(l.sent)) {
		return
	}
	for _, f := range l.sent[:n] {
		l.sentBytes -= len(f.Body) + linkFrameCost
	}
	l.sent = append([]Frame(nil), l.sent[n:]...)
	l.acked = have
	l.changeLocked()
}

// pump takes conn's frames until it breaks. It never waits for a reader: the
// other side's window bounds what is queued.
func (l *Link) pump(ctx context.Context, conn FrameConn) {
	for {
		t, body, err := conn.Read(ctx)
		if err != nil {
			l.detach(conn)
			return
		}
		if t == FrameAbandon {
			l.Fail(ErrCallLost)
			return
		}
		l.mu.Lock()
		switch {
		case l.cur != conn:
			l.mu.Unlock()
			return // The next connection brings these again.
		case t == FrameAck:
			if len(body) == 8 {
				l.trimLocked(int64(binary.BigEndian.Uint64(body))) //nolint:gosec // G115: trimLocked refuses what was never sent.
			}
			l.mu.Unlock()
		case l.inBytes > 2*linkWindow+maxFrameBytes:
			l.mu.Unlock()
			l.Fail(fmt.Errorf("%w: the other side ignores the window", ErrUnexpectedFrame))
			return
		default:
			l.in = append(l.in, Frame{Type: t, Body: body})
			l.inBytes += len(body) + linkFrameCost
			l.received++
			received := l.received
			l.changeLocked()
			l.mu.Unlock()
			if t == FrameResult || t == FrameError {
				// Nothing follows, and the guest keeps the call until this
				// arrives, so it does not wait for the reader.
				go l.ack(ctx, received)
			}
		}
	}
}

// Write sends one frame, now or on the next connection. It waits while the
// other side has a window's worth it has not taken.
func (l *Link) Write(ctx context.Context, frameType uint32, body []byte) error {
	if len(body) > maxFrameBytes {
		return ErrFrameTooLarge
	}
	l.order.Lock()
	defer l.order.Unlock()
	for {
		l.mu.Lock()
		if l.err != nil {
			defer l.mu.Unlock()
			return l.err
		}
		if l.sentBytes < linkWindow {
			l.mu.Unlock()
			break
		}
		changed := l.changed
		l.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	l.wire.Lock()
	defer l.wire.Unlock()
	l.mu.Lock()
	l.sent = append(l.sent, Frame{Type: frameType, Body: append([]byte(nil), body...)})
	l.sentBytes += len(body) + linkFrameCost
	cur := l.cur
	l.mu.Unlock()
	if cur != nil {
		if err := cur.Write(ctx, frameType, body); err != nil {
			go l.detach(cur)
		}
	}
	return nil
}

// WriteJSON sends v as one frame.
func (l *Link) WriteJSON(ctx context.Context, frameType uint32, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(body) > maxControlFrameBytes {
		return ErrFrameTooLarge
	}
	return l.Write(ctx, frameType, body)
}

// Read takes the next frame, over as many connections as it needs.
func (l *Link) Read(ctx context.Context) (uint32, []byte, error) {
	for {
		l.mu.Lock()
		if len(l.in) > 0 {
			f := l.in[0]
			l.in = l.in[1:]
			cost := len(f.Body) + linkFrameCost
			l.inBytes -= cost
			l.unacked += cost
			l.taken++
			ack := l.unacked >= linkAckEvery
			if ack {
				l.unacked = 0
			}
			taken := l.taken
			l.mu.Unlock()
			if ack {
				l.ack(ctx, taken)
			}
			return f.Type, f.Body, nil
		}
		err, changed := l.err, l.changed
		l.mu.Unlock()
		if err != nil {
			return 0, nil, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return 0, nil, ctx.Err()
		}
	}
}

// ack tells the other side how many frames this one has. One that is
// lost is made good by the next, or by the next connection's count.
func (l *Link) ack(ctx context.Context, has int64) {
	l.wire.Lock()
	defer l.wire.Unlock()
	l.mu.Lock()
	cur := l.cur
	l.mu.Unlock()
	if cur != nil {
		_ = cur.Write(ctx, FrameAck, binary.BigEndian.AppendUint64(nil, uint64(has))) //nolint:gosec // G115: a count.
	}
}

// Drain waits until the other side has every frame, or the link ends.
func (l *Link) Drain(ctx context.Context) {
	for {
		l.mu.Lock()
		done, changed := len(l.sent) == 0 || l.err != nil, l.changed
		l.mu.Unlock()
		if done {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return
		}
	}
}

// Calls are a guest's resumable calls.
type Calls struct {
	// Lost is how long a call waits for its caller's next connection;
	// SandboxCallLostSec unless set.
	Lost time.Duration
	// Admit, when set, admits every operation but call_resume, which only
	// continues one that was admitted. release is called once it ends.
	Admit func() (release func(), err error)

	mu    sync.Mutex
	links map[string]*Link
}

func (c *Calls) lost() time.Duration {
	if c.Lost > 0 {
		return c.Lost
	}
	return api.SandboxCallLostSec * time.Second
}

// open starts the call id on conn.
func (c *Calls) open(ctx context.Context, id string, conn FrameConn) (*Link, error) {
	link := NewLink(c.lost(), nil)
	c.mu.Lock()
	if c.links == nil {
		c.links = map[string]*Link{}
	}
	if c.links[id] != nil {
		c.mu.Unlock()
		_ = link.Close()
		return nil, &GuestError{Code: CodeInvalidRequest, Message: "call_id names a call that runs already"}
	}
	c.links[id] = link
	c.mu.Unlock()
	return link, link.Attach(ctx, conn, 0, nil)
}

func (c *Calls) forget(id string) {
	c.mu.Lock()
	delete(c.links, id)
	c.mu.Unlock()
}

// AbandonAll ends every call: a fork's callers are its source's.
func (c *Calls) AbandonAll() {
	c.mu.Lock()
	links := make([]*Link, 0, len(c.links))
	for _, l := range c.links {
		links = append(links, l)
	}
	c.mu.Unlock()
	for _, l := range links {
		_ = l.Close()
	}
}

// resume continues the call req names on conn, which the call then owns.
func (c *Calls) resume(ctx context.Context, req Request, conn FrameConn) error {
	c.mu.Lock()
	link := c.links[req.CallID]
	c.mu.Unlock()
	if link == nil {
		return &GuestError{Code: CodeUnknownCall, Message: "no such call"}
	}
	err := link.Attach(ctx, conn, req.Received, func(received int64) error {
		body, err := json.Marshal(ResumedFrame{Received: received})
		if err != nil {
			return err
		}
		return conn.Write(ctx, FrameResumed, body)
	})
	if errors.Is(err, ErrCallLost) {
		return &GuestError{Code: CodeUnknownCall, Message: "the call ended"}
	}
	return err
}
