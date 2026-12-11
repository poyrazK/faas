package issuecustomers_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/issuecustomers"
	"github.com/onebox-faas/faas/pkg/state"
)

type fakeStore struct {
	linked   []string
	affected bool
	actor    string
}

func (f *fakeStore) ListIssueCustomerLinks(context.Context, string, string, string) (api.IssueCustomerLinks, error) {
	return api.IssueCustomerLinks{IssueID: "i", Customers: []api.IssueCustomerLink{}}, nil
}

func (f *fakeStore) LinkIssueCustomers(_ context.Context, _, _, _, actor string, ids []string, affected bool) (api.IssueCustomerLinks, error) {
	f.linked, f.affected, f.actor = ids, affected, actor
	return api.IssueCustomerLinks{IssueID: "i", Added: int64(len(ids)), Customers: []api.IssueCustomerLink{}}, nil
}

func (f *fakeStore) UnlinkIssueCustomer(_ context.Context, _, _, _, id string) (bool, error) {
	return id == knownTenant, nil
}

var knownTenant = uuid.NewString()

type fakeHost struct {
	store  *fakeStore
	audits []string
}

func (h *fakeHost) Store() (state.IssueCustomerLinkStore, bool) { return h.store, true }

func (h *fakeHost) ResolveRef(_ context.Context, accountID, ref string) (state.PlatformTenant, error) {
	if ref == "acme" {
		return state.PlatformTenant{ID: knownTenant, AccountID: accountID}, nil
	}
	return state.PlatformTenant{}, state.ErrNotFound
}

func (h *fakeHost) IssueApp(http.ResponseWriter, *http.Request, state.Account) (state.App, bool) {
	return state.App{ID: "app", Slug: "my-api"}, true
}

func (h *fakeHost) WriteIssueError(w http.ResponseWriter, err error) {
	api.WriteProblem(w, api.ErrInternal(err.Error()))
}

// Actor stands in for the team member behind the request.
func (h *fakeHost) Actor(*http.Request, state.Account) string { return "member" }

func (h *fakeHost) Audit(_ context.Context, action, _ string, _ map[string]any) {
	h.audits = append(h.audits, action)
}

func (h *fakeHost) Log() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func call(t *testing.T, handler func(http.ResponseWriter, *http.Request, state.Account), method, customer, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.SetPathValue("issue_id", uuid.NewString())
	r.SetPathValue("customer", customer)
	w := httptest.NewRecorder()
	handler(w, r, state.Account{ID: "acct"})
	return w
}

// adr: 20261209093623 — slice 4: names resolve to tenant UUIDs before the
// store sees them; an unknown ref or a malformed name links nothing.
func TestLinkResolvesNames(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		status int
		linked []string
	}{
		{"uuid and ref", `{"customers":["` + knownTenant + `","ref:acme"]}`, http.StatusOK, []string{knownTenant, knownTenant}},
		{"affected only", `{"affected":true}`, http.StatusOK, []string{}},
		{"unknown ref", `{"customers":["ref:nobody"]}`, http.StatusNotFound, nil},
		{"malformed", `{"customers":["acme"]}`, http.StatusBadRequest, nil},
		{"empty", `{}`, http.StatusBadRequest, nil},
		{"unknown field", `{"customer":["ref:acme"]}`, http.StatusBadRequest, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host := &fakeHost{store: &fakeStore{}}
			w := call(t, issuecustomers.Service{Host: host}.Link, http.MethodPost, "", tc.body)
			if w.Code != tc.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.status, w.Body)
			}
			if tc.linked == nil {
				if host.store.linked != nil || len(host.audits) != 0 {
					t.Fatalf("store reached: %v, audits %v", host.store.linked, host.audits)
				}
				return
			}
			if strings.Join(host.store.linked, ",") != strings.Join(tc.linked, ",") {
				t.Fatalf("linked %v, want %v", host.store.linked, tc.linked)
			}
			if host.store.actor != "member" {
				t.Fatalf("actor %q, want the member behind the request", host.store.actor)
			}
			var out api.IssueCustomerLinks
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.IssueID != "i" {
				t.Fatalf("body %s: %v", w.Body, err)
			}
		})
	}
}

// adr: 20261209093623 — slice 4: unlink answers 204 for a linked customer
// and 404 otherwise, and audits only a removal.
func TestUnlink(t *testing.T) {
	host := &fakeHost{store: &fakeStore{}}
	svc := issuecustomers.Service{Host: host}
	if w := call(t, svc.Unlink, http.MethodDelete, "ref:acme", ""); w.Code != http.StatusNoContent {
		t.Fatalf("unlink by ref: %d %s", w.Code, w.Body)
	}
	if w := call(t, svc.Unlink, http.MethodDelete, uuid.NewString(), ""); w.Code != http.StatusNotFound {
		t.Fatalf("unlink unlinked: %d", w.Code)
	}
	if w := call(t, svc.Unlink, http.MethodDelete, "not-a-name", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("unlink malformed: %d", w.Code)
	}
	if len(host.audits) != 1 || host.audits[0] != "issue.customer_unlinked" {
		t.Fatalf("audits %v", host.audits)
	}
}
