package product

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// releaseAll releases Product Control to every app owner without releasing
// the workers, for handler tests that keep the workers off.
func releaseAll(string) bool { return true }

// adr: 20261215133653 — Product Control is decided by the product_control
// flag for the account that owns an app; Enabled still releases everyone.
func TestProductControlReleaseHooks(t *testing.T) {
	anywhere := false
	s := &Service{Released: func(id string) bool { return id == "owner" }, ReleasedAnywhere: func() bool { return anywhere }}
	if s.On() || !s.OnFor("owner") || s.OnFor("other") {
		t.Fatalf("release hooks: on=%v owner=%v other=%v", s.On(), s.OnFor("owner"), s.OnFor("other"))
	}
	h := s.Gate(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	serve := func() int {
		w := httptest.NewRecorder()
		h(w, httptest.NewRequest(http.MethodGet, "/v1/product-control/portal.js", nil))
		return w.Code
	}
	if code := serve(); code != http.StatusNotFound {
		t.Fatalf("gate while the flag reaches nobody: %d", code)
	}
	anywhere = true
	if code := serve(); code != http.StatusNoContent {
		t.Fatalf("gate once some account has the flag: %d", code)
	}
	forced := &Service{Enabled: true}
	if !forced.On() || !forced.OnFor("anyone") {
		t.Fatal("Enabled must release every account")
	}
	if (&Service{}).On() || (&Service{}).OnFor("owner") {
		t.Fatal("a service without hooks releases no account")
	}
}
