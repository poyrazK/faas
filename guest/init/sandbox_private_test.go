package main

import (
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func privateQuery(t *testing.T, name string, typ dnsmessage.Type) []byte {
	t.Helper()
	m := dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true},
		Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET}}}
	b, err := m.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPrivateDNSAnswers(t *testing.T) {
	d := newPrivateDNS(newPrivateNames([]string{"billing.internal", "billing.staging.internal", "*.sandbox.internal"}), nil)
	for _, tc := range []struct {
		name    string
		typ     dnsmessage.Type
		ours    bool
		rcode   dnsmessage.RCode
		answers int
	}{
		{"billing.internal.", dnsmessage.TypeA, true, dnsmessage.RCodeSuccess, 1},
		{"Billing.Internal.", dnsmessage.TypeA, true, dnsmessage.RCodeSuccess, 1},
		{"billing.internal.", dnsmessage.TypeAAAA, true, dnsmessage.RCodeSuccess, 0},
		{"billing.staging.internal.", dnsmessage.TypeA, true, dnsmessage.RCodeSuccess, 1},
		{"db.sandbox.internal.", dnsmessage.TypeA, true, dnsmessage.RCodeSuccess, 1},
		{"a.b.sandbox.internal.", dnsmessage.TypeA, true, dnsmessage.RCodeNameError, 0},
		// Names the session was not given keep their old answer.
		{"orders.internal.", dnsmessage.TypeA, false, 0, 0},
		{"metadata.google.internal.", dnsmessage.TypeA, false, 0, 0},
		{"example.com.", dnsmessage.TypeA, false, 0, 0},
	} {
		reply := d.answer(privateQuery(t, tc.name, tc.typ))
		if (reply != nil) != tc.ours {
			t.Errorf("%s: answered = %v, want %v", tc.name, reply != nil, tc.ours)
			continue
		}
		if reply == nil {
			continue
		}
		var m dnsmessage.Message
		if err := m.Unpack(reply); err != nil {
			t.Fatal(err)
		}
		if m.ID != 7 || !m.Response || m.RCode != tc.rcode || len(m.Answers) != tc.answers {
			t.Errorf("%s: got %+v", tc.name, m)
		}
	}
	if d.answer([]byte{1, 2, 3}) != nil {
		t.Error("answered a malformed query")
	}
}

func TestPrivateNamesAreStableAndBounded(t *testing.T) {
	p := newPrivateNames([]string{"*.sandbox.internal"})
	first, ok := p.addr("db.sandbox.internal")
	again, _ := p.addr("db.sandbox.internal")
	if !ok || first != again || !netip.MustParsePrefix(privateNet).Contains(first) {
		t.Fatalf("addresses %v and %v", first, again)
	}
	if n, ok := p.name(first); !ok || n != "db.sandbox.internal" {
		t.Fatalf("name(%v) = %q, %v", first, n, ok)
	}
	for i := range privateNamesMax {
		a, ok := p.addr("n" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676%26)) + ".sandbox.internal")
		if !ok || !netip.MustParsePrefix(privateNet).Contains(a) || a.String() == privateDNSAddr {
			t.Fatalf("name %d got %v, %v", i, a, ok)
		}
	}
	if len(p.byName) > privateNamesMax || len(p.byName) != len(p.byAddr) {
		t.Fatalf("%d names, %d addresses", len(p.byName), len(p.byAddr))
	}
}

func TestPrivateResolvConf(t *testing.T) {
	conf, upstream := privateResolvConf("# x\nnameserver 10.100.0.1\nnameserver bad\nnameserver 198.19.0.1\nsearch svc.gregale\noptions ndots:1  timeout:2\n")
	want := "# Gregale private access (guest-init)\nnameserver 198.19.0.1\nsearch svc.gregale\noptions ndots:1 timeout:2\n"
	if conf != want {
		t.Errorf("conf = %q", conf)
	}
	if !slices.Equal(upstream, []string{"10.100.0.1:53"}) {
		t.Errorf("upstream = %v", upstream)
	}
	if conf, upstream := privateResolvConf(""); conf == "" || upstream != nil {
		t.Errorf("empty prior: %q, %v", conf, upstream)
	}
}

func TestPrivateDNSRefusal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream []string
		want     dnsmessage.RCode
	}{
		{"orders.internal.", []string{"10.100.0.1:53"}, dnsmessage.RCodeNameError},
		{"example.com.", []string{"10.100.0.1:53"}, dnsmessage.RCodeServerFailure},
		{"example.com.", nil, dnsmessage.RCodeNameError},
	} {
		d := newPrivateDNS(newPrivateNames(nil), tc.upstream)
		var m dnsmessage.Message
		if err := m.Unpack(d.refusal(privateQuery(t, tc.name, dnsmessage.TypeA))); err != nil {
			t.Fatal(err)
		}
		if m.RCode != tc.want {
			t.Errorf("%s with resolvers %v: %v, want %v", tc.name, tc.upstream, m.RCode, tc.want)
		}
	}
}

// A cold boot whose private access cannot start keeps the reason for the
// host's private_start, and does not run the template's commands.
func TestPrivateStartAnswersTheBootFailure(t *testing.T) {
	root := t.TempDir()
	s := newSandboxServer(t.TempDir(), t.TempDir(), -1, nil, slog.New(slog.DiscardHandler))
	if !s.privateAtBoot(root) {
		t.Fatal("a session without private access did not run its commands")
	}
	p := filepath.Join(root, sandboxPrivateBootRelativePath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s.privateAtBoot(root) {
		t.Fatal("the commands ran without private access")
	}
	_, err := s.privateStart(sandboxproto.Request{Op: sandboxproto.OpPrivateStart, PrivateDomains: []string{"orders.internal"}})
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeStartFailed || !strings.Contains(ge.Message, "decode") {
		t.Fatalf("private_start = %v, want the boot's failure", err)
	}
}
