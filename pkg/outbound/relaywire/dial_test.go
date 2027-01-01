package relaywire

// adr: 989 — amendment 1: relay connections wait out a gateway restart and
// move to another gateway.

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"reflect"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

var errRefused = errors.New("connection refused")

// fakeGateway answers, refuses, or never answers.
type fakeGateway struct {
	err   atomic.Pointer[error]
	hangs atomic.Bool
	dials atomic.Int64
}

func (g *fakeGateway) fail(err error) { g.err.Store(&err) }

func (g *fakeGateway) dial(ctx context.Context) (net.Conn, error) {
	g.dials.Add(1)
	if g.hangs.Load() {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := g.err.Load(); err != nil && *err != nil {
		return nil, *err
	}
	client, server := net.Pipe()
	_ = server.Close()
	return client, nil
}

func newTestDialer(t *testing.T, gateways ...*fakeGateway) (*Dialer, *[]string) {
	t.Helper()
	var changes []string
	list := make([]Gateway, len(gateways))
	for i, g := range gateways {
		list[i] = Gateway{Name: string(rune('a' + i)), Dial: g.dial}
	}
	d, err := NewDialer(list, func(name string, err error) {
		if err != nil {
			name += " down"
		}
		changes = append(changes, name)
	})
	if err != nil {
		t.Fatal(err)
	}
	return d, &changes
}

// dial returns how long Dial took.
func dial(t *testing.T, d *Dialer, wantErr error) time.Duration {
	t.Helper()
	begin := time.Now()
	conn, err := d.Dial(t.Context())
	if !errors.Is(err, wantErr) || (conn == nil) != (wantErr != nil) {
		t.Fatalf("Dial = %v, %v; want error %v", conn, err, wantErr)
	}
	if conn != nil {
		_ = conn.Close()
	}
	return time.Since(begin)
}

func TestDialerNeedsAGateway(t *testing.T) {
	if _, err := NewDialer(nil, nil); err == nil {
		t.Fatal("a dialer without gateways was accepted")
	}
}

func TestDialerWaitsOutARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGateway{}
		g.fail(errRefused)
		d, changes := newTestDialer(t, g)
		time.AfterFunc(4*time.Second, func() { g.fail(nil) })
		if took := dial(t, d, nil); took < 4*time.Second || took > 4*time.Second+dialRetryEvery {
			t.Errorf("connected after %s, want about 4s", took)
		}
		if want := []string{"a down", "a"}; !reflect.DeepEqual(*changes, want) {
			t.Errorf("changes %v, want %v", *changes, want)
		}
	})
}

func TestDialerGivesUp(t *testing.T) {
	untrusted := &tls.CertificateVerificationError{Err: errors.New("wrong name")}
	for _, tc := range []struct {
		name string
		err  error
		took time.Duration
	}{
		{"a gateway that stays away", errRefused, DialWindow},
		{"a gateway it cannot trust", untrusted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := &fakeGateway{}
				g.fail(tc.err)
				d, _ := newTestDialer(t, g)
				if took := dial(t, d, tc.err); took != tc.took {
					t.Errorf("gave up after %s, want %s", took, tc.took)
				}
			})
		})
	}
}

func TestDialerStopsWithItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := &fakeGateway{}
		g.hangs.Store(true)
		d, changes := newTestDialer(t, g)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := d.Dial(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
		if len(*changes) != 0 {
			t.Errorf("the caller's own deadline marked the gateway: %v", *changes)
		}
	})
}

func TestDialerFailsOverAndReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &fakeGateway{}, &fakeGateway{}
		d, changes := newTestDialer(t, a, b)
		dial(t, d, nil)
		if b.dials.Load() != 0 {
			t.Fatal("the second gateway was used while the first answers")
		}
		a.hangs.Store(true)
		if took := dial(t, d, nil); took != dialAttempt {
			t.Errorf("failover took %s, want %s", took, dialAttempt)
		}
		if took := dial(t, d, nil); took != 0 || a.dials.Load() != 2 {
			t.Errorf("the next call took %s and dialed the lost gateway again", took)
		}
		// After the cooldown one call tests it; one made meanwhile does not.
		time.Sleep(dialCooldown)
		tested := make(chan time.Duration)
		go func() { tested <- dial(t, d, nil) }()
		synctest.Wait()
		if took := dial(t, d, nil); took != 0 {
			t.Errorf("a call beside the test took %s", took)
		}
		if took := <-tested; took != dialAttempt {
			t.Errorf("the test took %s", took)
		}
		a.hangs.Store(false)
		time.Sleep(dialCooldown)
		before := b.dials.Load()
		dial(t, d, nil)
		dial(t, d, nil)
		if b.dials.Load() != before {
			t.Error("calls did not return to the first gateway")
		}
		if want := []string{"a down", "a"}; !reflect.DeepEqual(*changes, want) {
			t.Errorf("changes %v, want %v", *changes, want)
		}
	})
}

func TestDialNowTriesEachGatewayOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &fakeGateway{}, &fakeGateway{}
		a.fail(errRefused)
		b.fail(errRefused)
		d, _ := newTestDialer(t, a, b)
		begin := time.Now()
		if _, err := d.DialNow(t.Context()); !errors.Is(err, errRefused) || time.Since(begin) != 0 {
			t.Fatalf("err = %v after %s", err, time.Since(begin))
		}
		if a.dials.Load() != 1 || b.dials.Load() != 1 {
			t.Fatalf("dialed %d and %d times", a.dials.Load(), b.dials.Load())
		}
	})
}
