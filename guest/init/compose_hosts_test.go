// adr: 20261208090000
package main

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestHostsWithExtraEntries(t *testing.T) {
	entries := []api.HostEntry{{Host: "db.internal", IP: "203.0.113.7"}, {Host: "v6", IP: "2001:db8::1"}}
	got, changed := hostsWithExtraEntries("127.0.0.1\tlocalhost", entries)
	want := "127.0.0.1\tlocalhost\n203.0.113.7\tdb.internal\n2001:db8::1\tv6\n"
	if !changed || got != want {
		t.Fatalf("hosts = %q (changed %v), want %q", got, changed, want)
	}
	// A line already present, however spaced, is not repeated.
	if again, changed := hostsWithExtraEntries("203.0.113.7   db.internal\n", entries[:1]); changed || again != "203.0.113.7   db.internal\n" {
		t.Fatalf("repeated entry: %q (changed %v)", again, changed)
	}
	if same, changed := hostsWithExtraEntries("x\n", nil); changed || same != "x\n" {
		t.Fatalf("no entries changed the file: %q", same)
	}
}
