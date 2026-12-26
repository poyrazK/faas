// adr: 20261225220552 §6
package sandboxpreview_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxpreview"
)

type fakeNames struct {
	domains []string
	names   map[string]int
	err     error
	reads   atomic.Int64
}

func (f *fakeNames) NameDomains(context.Context) ([]string, error) { return f.domains, nil }

func (f *fakeNames) Name(_ context.Context, label, domain string) (string, int, error) {
	f.reads.Add(1)
	if f.err != nil {
		return "", 0, f.err
	}
	port, ok := f.names[label+"."+domain]
	if !ok {
		return "", 0, sandboxpreview.ErrNoRoute
	}
	return sandboxID, port, nil
}

func TestChosenNames(t *testing.T) {
	const own = "preview.theirs.com"
	f := newFixture(t)
	f.routes.route.Domains = []string{own}
	names := &fakeNames{domains: []string{own}, names: map[string]int{"demo." + own: 8080, "admin." + own: 3000, "old." + own: 9999}}
	f.h.Names = names
	for _, h := range []string{"shop.example.com", "www.shop.example.com", own, "localhost", "a.demo." + own} {
		if f.h.MatchCustom(t.Context(), h) {
			t.Errorf("%s matched", h)
		}
	}
	if n := names.reads.Load(); n != 0 {
		t.Fatalf("other hosts cost %d reads", n)
	}
	for range 3 {
		if f.h.MatchCustom(t.Context(), "free."+own) {
			t.Fatal("a name nobody has matched")
		}
	}
	if n := names.reads.Load(); n != 1 {
		t.Fatalf("an absent name cost %d reads, want 1", n)
	}
	if !f.h.MatchCustom(t.Context(), "DEMO."+own+":443") {
		t.Fatal("the chosen name did not match")
	}
	if rec := f.do(t, "demo."+own, "/a"); rec.Code != http.StatusOK || rec.Body.String() != "hello /a" {
		t.Fatalf("public name = %d %q", rec.Code, rec.Body)
	}
	if rec := f.do(t, "admin."+own, "/"); rec.Code != http.StatusNotFound {
		t.Fatalf("private name without a token = %d", rec.Code)
	}
	if rec := f.do(t, "admin."+own, "/", "Authorization", "Bearer "+f.token(t, sandboxID, 3000)); rec.Code != http.StatusOK {
		t.Fatalf("private name with its token = %d", rec.Code)
	}
	if rec := f.do(t, "old."+own, "/"); rec.Code != http.StatusNotFound {
		t.Fatalf("a name of a closed port = %d", rec.Code)
	}
}

// A name whose session's account no longer has the domain is not served, and
// a failed read is a retryable error, not an unknown app.
func TestChosenNamesFailClosed(t *testing.T) {
	const own = "preview.theirs.com"
	f := newFixture(t)
	names := &fakeNames{domains: []string{own}, names: map[string]int{"demo." + own: 8080}}
	f.h.Names = names
	if f.h.MatchCustom(t.Context(), "demo."+own) {
		t.Fatal("matched on a domain the account does not have")
	}
	names.err = errors.New("database is down")
	if !f.h.MatchCustom(t.Context(), "b."+own) {
		t.Fatal("a failed read routed the host as an app")
	}
	if rec := f.do(t, "b."+own, "/"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a failed read = %d, want 503", rec.Code)
	}
}
