// adr: 20261116192126 — read-only redis connect sessions refuse writes (amendment 6).
package gateway

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

// startReadOnlyRedisSession is startRedisSession for a read-only
// `gregale redis connect` session (ADR-20261116192126 amendment 6).
func startReadOnlyRedisSession(t *testing.T, f *fakeRedis) *redisTestClient {
	t.Helper()
	client, server := net.Pipe()
	s := newRedisSession(server, f.attach)
	s.detachAfter = time.Hour
	s.readOnly = true
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		_, err := s.run(ctx)
		done <- err
	}()
	t.Cleanup(func() {
		_ = client.Close()
		cancel()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("session did not end")
		}
	})
	return &redisTestClient{t: t, conn: client, r: bufio.NewReader(client)}
}

func TestRedisSessionReadOnlyRefusesWrites(t *testing.T) {
	f := newFakeRedis()
	f.data["k"] = "v"
	c := startReadOnlyRedisSession(t, f)
	for _, args := range [][]string{
		{"SET", "k", "x"},
		{"del", "k"},
		{"FLUSHALL"},
		{"EVAL", "return redis.call('set','k','x')", "0"},
		{"CLIENT", "KILL", "TYPE", "normal"},
		{"CLIENT"},
		{"SCRIPT", "LOAD", "return 1"},
		{"XREADGROUP", "GROUP", "g", "c", "STREAMS", "s", ">"},
		{"PUBLISH", "ch", "hi"},
	} {
		if got := c.do(args...); !strings.HasPrefix(got, "-NOPERM this session is read-only; "+strings.ToUpper(args[0])) {
			t.Fatalf("%v = %q", args, got)
		}
	}
	if legs, _ := f.snapshot(); len(legs) != 0 {
		t.Fatalf("a refused write reached the cache: %v", legs)
	}
	if got := c.do("GET", "k"); got != "$1\r\nv\r\n" {
		t.Fatalf("GET after refusals = %q", got)
	}
	if got := c.do("PING"); got != "+PONG\r\n" {
		t.Fatalf("PING = %q", got)
	}
}

// A read command whose verdict needs a subcommand reaches the cache whole.
func TestRedisSessionReadOnlyForwardsReadSubcommands(t *testing.T) {
	f := newFakeRedis()
	c := startReadOnlyRedisSession(t, f)
	if got := c.do("CLIENT", "SETNAME", "inspector"); !strings.HasPrefix(got, "-ERR unknown") {
		t.Fatalf("CLIENT SETNAME = %q, want the cache's reply", got)
	}
	if got := c.do("OBJECT", "ENCODING", "k"); !strings.HasPrefix(got, "-ERR unknown") {
		t.Fatalf("OBJECT ENCODING = %q, want the cache's reply", got)
	}
	legs, _ := f.snapshot()
	var sent []string
	for _, leg := range legs {
		sent = append(sent, leg...)
	}
	if !strings.Contains(strings.Join(sent, "|"), "CLIENT SETNAME inspector") ||
		!strings.Contains(strings.Join(sent, "|"), "OBJECT ENCODING k") {
		t.Fatalf("cache saw %v", sent)
	}
}

// A full session is unchanged.
func TestRedisSessionFullAllowsWrites(t *testing.T) {
	f := newFakeRedis()
	c, _, _ := startRedisSession(t, f, time.Hour)
	if got := c.do("SET", "k", "v"); got != "+OK\r\n" {
		t.Fatalf("SET = %q", got)
	}
}
