// adr: 20261218142233 §7 — an owner grants a tool to another account for a
// version range and a daily cap; the grantee calls it as OWNER.TOOL, the
// call is recorded in the owner's account under the grant, and an account
// without a grant cannot see or call the tool.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	grantee      = "22222222-2222-2222-2222-222222222222"
	granteeEmail = "b@example.com"
	stranger     = "33333333-3333-3333-3333-333333333333"
	ownerHandle  = "owner"
)

func (s *toolStore) GrantSandboxTool(_ context.Context, a agentstore.SandboxToolGrantCreate) (agentstore.SandboxToolGrant, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	s.grants = slices.DeleteFunc(s.grants, func(g agentstore.SandboxToolGrant) bool {
		return g.ToolID == a.ToolID && g.GranteeKind == a.GranteeKind && (g.GranteeID == a.GranteeID || g.GranteeID == a.PendingID)
	})
	if len(s.grants) >= a.GrantsMax {
		return agentstore.SandboxToolGrant{}, &agentstore.LimitError{Limit: "SandboxToolGrantsMax", Max: a.GrantsMax, Observed: len(s.grants) + 1}
	}
	g := a.SandboxToolGrant
	g.ID, g.ToolName = s.nextID("grant"), "analyze-report"
	s.grants = append(s.grants, g)
	return g, nil
}

func (s *toolStore) SandboxToolGrants(context.Context, string) ([]agentstore.SandboxToolGrant, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	return slices.Clone(s.grants), nil
}

func (s *toolStore) RevokeSandboxToolGrant(_ context.Context, _, _, id string) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	n := len(s.grants)
	s.grants = slices.DeleteFunc(s.grants, func(g agentstore.SandboxToolGrant) bool { return g.ID == id })
	if len(s.grants) == n {
		return agentstore.ErrNotFound
	}
	return nil
}

func (s *toolStore) GrantedSandboxTools(_ context.Context, callerID string, orgIDs []string) ([]agentstore.SandboxToolGrant, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	var out []agentstore.SandboxToolGrant
	for _, g := range s.grants {
		if g.AccountID != callerID && (g.GranteeID == callerID || slices.Contains(orgIDs, g.GranteeID)) {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *toolStore) BindSandboxToolGrant(_ context.Context, id, pendingID, accountID string) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	for i := range s.grants {
		if s.grants[i].ID == id && s.grants[i].GranteeID == pendingID {
			s.grants[i].GranteeID = accountID
			return nil
		}
	}
	return agentstore.ErrNotFound
}

// toolAccounts knows the owner, one grantee and nobody else.
type toolAccounts struct{}

func (toolAccounts) AccountByID(_ context.Context, id string) (state.Account, error) {
	return state.Account{ID: id, Plan: api.PlanPro}, nil
}

func (toolAccounts) AccountByEmail(_ context.Context, email string) (state.Account, error) {
	if email == granteeEmail {
		verified := time.Unix(1, 0)
		return state.Account{ID: grantee, Email: email, Plan: api.PlanPro, EmailVerifiedAt: &verified}, nil
	}
	return state.Account{}, state.ErrNotFound
}

func (toolAccounts) OrgBySlug(_ context.Context, slug string) (state.Org, error) {
	if slug == ownerHandle {
		owner := account
		return state.Org{ID: "org-owner", Slug: ownerHandle, Personal: true, PersonalOwnerAccountID: &owner}, nil
	}
	return state.Org{}, state.ErrNotFound
}

func (toolAccounts) OrgByPersonalAccount(_ context.Context, id string) (state.Org, error) {
	if id == account {
		return state.Org{ID: "org-owner", Slug: ownerHandle, Personal: true}, nil
	}
	return state.Org{}, state.ErrNotFound
}

func (toolAccounts) ListOrgsForAccount(context.Context, string) ([]state.Org, error) { return nil, nil }

func proAccount(id string) state.Account { return state.Account{ID: id, Plan: api.PlanPro} }

// grantedTool is a ready analyze-report its owner has granted to grantee
// with body.
func grantedTool(t *testing.T, body string) (*fixture, *toolStore) {
	t.Helper()
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	f.h.ToolAccounts = toolAccounts{}
	var g api.SandboxToolGrant
	if code := grantCall(t, f, body, &g); code != http.StatusCreated || g.Grantee.Label != granteeEmail {
		t.Fatalf("grant = %d %+v", code, g)
	}
	return f, ts
}

func grantCall(t *testing.T, f *fixture, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-tools/analyze-report/grants", strings.NewReader(body))
	r.SetPathValue("name", "analyze-report")
	w := httptest.NewRecorder()
	f.h.GrantTool(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

// callAs posts a call of name by acct.
func callAs(t *testing.T, f *fixture, acct state.Account, name, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-tools/"+name+"/calls", strings.NewReader(body))
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	f.h.CallTool(w, r, acct)
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

func readCallAs(f *fixture, acct state.Account, name, id string) int {
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/"+name+"/calls/"+id, nil)
	r.SetPathValue("name", name)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.GetToolCall(w, r, acct)
	return w.Code
}

func TestGrantedToolRunsInTheOwnersAccount(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	var listed api.ListGrantedSandboxToolsResponse
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools-granted", nil)
	w := httptest.NewRecorder()
	f.h.ListGrantedTools(w, r, proAccount(grantee))
	_ = json.Unmarshal(w.Body.Bytes(), &listed)
	if w.Code != http.StatusOK || len(listed.Tools) != 1 || listed.Tools[0].Name != "owner.analyze-report" ||
		listed.Tools[0].Version != 1 || len(listed.Tools[0].InputSchema) == 0 {
		t.Fatalf("granted = %d %s", w.Code, w.Body)
	}
	var call api.SandboxToolCall
	if code := callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, &call); code != http.StatusAccepted {
		t.Fatalf("call = %d %+v", code, call)
	}
	c := ts.calls[0]
	if c.AccountID != account || c.CallerAccountID != grantee || c.GrantID == "" {
		t.Fatalf("recorded %+v", c)
	}
	if code := readCallAs(f, proAccount(grantee), "owner.analyze-report", call.ID); code != http.StatusOK {
		t.Fatalf("grantee read = %d", code)
	}
	for name, acct := range map[string]state.Account{"analyze-report": proAccount(grantee), "owner.analyze-report": pro()} {
		if code := readCallAs(f, acct, name, call.ID); code != http.StatusNotFound {
			t.Errorf("%s by %s = %d, want 404", name, acct.ID, code)
		}
	}
	if code := readCallAs(f, pro(), "analyze-report", call.ID); code != http.StatusOK {
		t.Fatalf("owner read = %d", code)
	}
}

func TestGrantedToolRefusesOthersAndUncoveredVersions(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5,"min_version":2}`)
	for name, tc := range map[string]struct {
		acct state.Account
		tool string
		want string
	}{
		"stranger":        {proAccount(stranger), "owner.analyze-report", api.CodeSandboxToolNotFound},
		"unknown owner":   {proAccount(grantee), "nobody.analyze-report", api.CodeSandboxToolNotFound},
		"version outside": {proAccount(grantee), "owner.analyze-report", api.CodeSandboxToolNotReady},
	} {
		var p api.Problem
		callAs(t, f, tc.acct, tc.tool, `{"input":{"ticker":"ACME"}}`, &p)
		if p.Code != tc.want {
			t.Errorf("%s: %+v, want %s", name, p, tc.want)
		}
	}
	if len(ts.calls) != 0 {
		t.Fatalf("refused calls recorded %d", len(ts.calls))
	}
}

func TestGrantToolChecksItsRequest(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	f.h.ToolAccounts = toolAccounts{}
	for body, want := range map[string]string{
		`{"grantee":"` + granteeEmail + `","calls_per_day":0}`:                                  api.CodeValidation,
		`{"grantee":"` + granteeEmail + `","calls_per_day":10001}`:                              api.CodeValidation,
		`{"grantee":"` + granteeEmail + `","calls_per_day":1,"max_version":0,"min_version":-1}`: api.CodeValidation,
		`{"grantee":"` + granteeEmail + `","calls_per_day":1,"min_version":3,"max_version":2}`:  api.CodeValidation,
		`{"grantee":"` + granteeEmail + `","calls_per_day":1,"expires_in_days":400}`:            api.CodeValidation,
		`{"grantee":"no-such-org","calls_per_day":1}`:                                           api.CodeSandboxToolGranteeNotFound,
		`{"calls_per_day":1}`: api.CodeValidation,
	} {
		var p api.Problem
		if grantCall(t, f, body, &p); p.Code != want {
			t.Errorf("%s: %+v, want %s", body, p, want)
		}
	}
	if len(ts.grants) != 0 {
		t.Fatalf("refused grants recorded %d", len(ts.grants))
	}
	f.h.ToolAccounts = nil
	var p api.Problem
	if grantCall(t, f, `{"grantee":"`+granteeEmail+`","calls_per_day":1}`, &p); !strings.Contains(p.Detail, "grants") {
		t.Fatalf("grants off = %+v", p)
	}
}

func TestRevokedGrantStopsCalls(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	id := ts.grants[0].ID
	r := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("/v1/sandbox-tools/analyze-report/grants/%s", id), nil)
	r.SetPathValue("name", "analyze-report")
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.RevokeToolGrant(w, r, pro())
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", w.Code, w.Body)
	}
	var p api.Problem
	if callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, &p); p.Code != api.CodeSandboxToolNotFound {
		t.Fatalf("after revoke = %+v", p)
	}
}

// A grant to an email answers alike whether an account has it or not: one
// no account has proved is pending, and the account that later proves the
// email finds the tool granted, bound to it on that first use.
func TestGrantToUnprovedEmailIsPending(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	f.h.ToolAccounts = toolAccounts{}
	var known, unknown api.SandboxToolGrant
	if code := grantCall(t, f, `{"grantee":"`+granteeEmail+`","calls_per_day":1}`, &known); code != http.StatusCreated {
		t.Fatalf("grant to a known email = %d", code)
	}
	if code := grantCall(t, f, `{"grantee":"Later@Example.com","calls_per_day":1}`, &unknown); code != http.StatusCreated ||
		unknown.Grantee != (api.SandboxToolGrantee{Kind: known.Grantee.Kind, Label: "later@example.com"}) {
		t.Fatalf("grant to an unknown email = %d %+v, want the shape of %+v", code, unknown, known.Grantee)
	}
	pending := agentstore.SandboxToolGrantPendingID("later@example.com")
	if ts.grants[1].GranteeID != pending {
		t.Fatalf("unknown email recorded under %q, want pending %q", ts.grants[1].GranteeID, pending)
	}
	// Granting the email again replaces the pending grant.
	if code := grantCall(t, f, `{"grantee":"later@example.com","calls_per_day":2}`, &unknown); code != http.StatusCreated || len(ts.grants) != 2 {
		t.Fatalf("regrant = %d, %d grants", code, len(ts.grants))
	}
	later := proAccount("44444444-4444-4444-4444-444444444444")
	later.Email = "later@example.com"
	var none api.ListGrantedSandboxToolsResponse
	if listGrantedAs(t, f, later, &none); len(none.Tools) != 0 {
		t.Fatalf("an unverified account saw a pending grant: %+v", none)
	}
	verified := time.Unix(2, 0)
	later.EmailVerifiedAt = &verified
	var listed api.ListGrantedSandboxToolsResponse
	if listGrantedAs(t, f, later, &listed); len(listed.Tools) != 1 || listed.Tools[0].Name != ownerHandle+".analyze-report" {
		t.Fatalf("granted to the proved email = %+v", listed)
	}
	if ts.grants[1].GranteeID != later.ID {
		t.Fatalf("pending grant bound to %q, want %q", ts.grants[1].GranteeID, later.ID)
	}
}

func listGrantedAs(t *testing.T, f *fixture, acct state.Account, out any) {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.ListGrantedTools(w, httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/granted", nil), acct)
	if w.Code != http.StatusOK {
		t.Fatalf("list granted = %d %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), out)
}
