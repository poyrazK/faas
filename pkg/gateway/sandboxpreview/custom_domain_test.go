// adr: 20261225220552
package sandboxpreview_test

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewsOnACustomersDomain(t *testing.T) {
	const own = "preview.theirs.com"
	f := newFixture(t)
	f.routes.route.Domains = []string{own}
	host := func(port int, id, domain string) string { return strconv.Itoa(port) + "-" + id + "." + domain }
	public := host(8080, sandboxID, own)
	if !f.h.MatchCustom(t.Context(), public) {
		t.Fatal("the account's own domain did not match")
	}
	if rec := f.do(t, public, "/a"); rec.Code != http.StatusOK || rec.Body.String() != "hello /a" {
		t.Fatalf("public port = %d %q", rec.Code, rec.Body)
	}
	// A private port still needs its token, and a hidden port stays hidden.
	if rec := f.do(t, host(3000, sandboxID, own), "/"); rec.Code != http.StatusNotFound {
		t.Fatalf("private port without a token = %d", rec.Code)
	}
	if rec := f.do(t, host(3000, sandboxID, own), "/", "Authorization", "Bearer "+f.token(t, sandboxID, 3000)); rec.Code != http.StatusOK {
		t.Fatalf("private port with its token = %d", rec.Code)
	}
	reads := f.routes.reads.Load()
	for _, h := range []string{"shop.theirs.com", "theirs.com", "8080-" + sandboxID, "www.preview.theirs.com"} {
		if f.h.MatchCustom(t.Context(), h) {
			t.Errorf("%s matched", h)
		}
	}
	if got := f.routes.reads.Load(); got != reads {
		t.Errorf("hosts without a sandbox label read %d routes", got-reads)
	}
	// Another domain, a deeper name and a session that does not exist route
	// like any other host, and never reach the sandbox.
	for _, h := range []string{host(8080, sandboxID, "preview.other.com"), host(8080, sandboxID, "x."+own),
		host(8080, "00000000-0000-4000-8000-000000000000", own)} {
		if f.h.MatchCustom(t.Context(), h) {
			t.Errorf("%s matched", h)
		}
		if rec := f.do(t, h, "/"); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d", h, rec.Code)
		}
	}
}

// A downgraded account keeps its rows but not the feature.
func TestPreviewDomainsEndWithThePlan(t *testing.T) {
	f := newFixture(t)
	f.routes.route.Domains, f.routes.route.Plan = []string{"preview.theirs.com"}, api.PlanHobby
	if f.h.MatchCustom(t.Context(), "8080-"+sandboxID+".preview.theirs.com") {
		t.Fatal("a Hobby account's domain matched")
	}
	if rec := f.do(t, "8080-"+sandboxID+"."+domain, "/"); rec.Code != http.StatusOK {
		t.Fatalf("the platform address = %d", rec.Code)
	}
}
