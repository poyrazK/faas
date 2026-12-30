package relaywire

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

const (
	// DialWindow is how long Dial looks for a gateway. systemd starts a
	// crashed outboundd again after 2 s, and it then needs a few seconds.
	DialWindow = 10 * time.Second
	// dialAttempt bounds one attempt when another gateway can take over,
	// and dialAttemptAlone when none can.
	dialAttempt      = 2 * time.Second
	dialAttemptAlone = 5 * time.Second
	dialRetryEvery   = 250 * time.Millisecond
	// dialCooldown is how long a gateway that failed is tried last. After
	// it, one connection tests the gateway while the others avoid it.
	dialCooldown = 10 * time.Second
)

// Gateway is one outboundd relay listener.
type Gateway struct {
	Name string // for logs
	Dial func(context.Context) (net.Conn, error)
}

// Dialer opens relay connections to the first gateway that answers, in the
// configured order. The preamble is written after Dial returns, so no gateway
// has seen a request yet and trying again can never repeat one (ADR-989
// amendment 1).
type Dialer struct {
	gateways []Gateway
	onChange func(gateway string, err error)

	mu    sync.Mutex
	state []gatewayState
}

type gatewayState struct {
	down  bool
	retry time.Time // when a down gateway may be tried in its place again
}

// NewDialer returns a dialer over gateways. onChange, when set, is called once
// when a gateway stops answering and once, with a nil error, when it is back.
func NewDialer(gateways []Gateway, onChange func(gateway string, err error)) (*Dialer, error) {
	if len(gateways) == 0 {
		return nil, errors.New("relay dialer: at least one gateway is required")
	}
	if onChange == nil {
		onChange = func(string, error) {}
	}
	return &Dialer{gateways: gateways, onChange: onChange, state: make([]gatewayState, len(gateways))}, nil
}

// Dial returns a connection to a gateway, waiting out a restart for up to
// DialWindow. A gateway that fails TLS verification is misconfigured, not
// restarting, so Dial does not wait for one.
func (d *Dialer) Dial(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, DialWindow)
	defer cancel()
	var last error
	for {
		conn, retry, err := d.pass(ctx)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() == nil || last == nil {
			last = err // an earlier failure says more than the deadline
		}
		if !retry {
			return nil, last
		}
		select {
		case <-ctx.Done():
			return nil, last
		case <-time.After(dialRetryEvery):
		}
	}
}

// DialNow tries every gateway once.
func (d *Dialer) DialNow(ctx context.Context) (net.Conn, error) {
	conn, _, err := d.pass(ctx)
	return conn, err
}

// pass tries every gateway once; retry is whether another pass can help.
func (d *Dialer) pass(ctx context.Context) (conn net.Conn, retry bool, last error) {
	for _, i := range d.order(time.Now()) {
		conn, err := d.attempt(ctx, i)
		if err == nil {
			return conn, false, nil
		}
		if last == nil || ctx.Err() == nil {
			last = fmt.Errorf("relay gateway %s: %w", d.gateways[i].Name, err)
		}
		var untrusted *tls.CertificateVerificationError
		retry = retry || !errors.As(err, &untrusted)
	}
	return nil, retry, last
}

func (d *Dialer) attempt(ctx context.Context, i int) (net.Conn, error) {
	limit := dialAttempt
	if len(d.gateways) == 1 {
		limit = dialAttemptAlone
	}
	attempt, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	conn, err := d.gateways[i].Dial(attempt)
	if err != nil && ctx.Err() != nil {
		return nil, err // the caller's time ended; that says nothing about the gateway
	}
	d.mu.Lock()
	changed := d.state[i].down != (err != nil)
	d.state[i] = gatewayState{down: err != nil, retry: time.Now().Add(dialCooldown)}
	d.mu.Unlock()
	if changed {
		d.onChange(d.gateways[i].Name, err)
	}
	return conn, err
}

// order lists the gateways to try: the configured order, with those that
// failed recently last. The first caller after a cooldown tries the gateway
// in its place; its new cooldown keeps the callers after it away.
func (d *Dialer) order(now time.Time) []int {
	d.mu.Lock()
	defer d.mu.Unlock()
	var first, later []int
	probing := false
	for i := range d.state {
		switch s := &d.state[i]; {
		case !s.down:
			first = append(first, i)
		case !probing && !now.Before(s.retry):
			probing, s.retry = true, now.Add(dialCooldown)
			first = append(first, i)
		default:
			later = append(later, i)
		}
	}
	return append(first, later...)
}
