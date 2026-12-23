// adr: 20261218142233 §9 — the publisher prices a version and may price a
// grant; a grantee's call keeps the price agreed when it was made and owes
// it only once it succeeded; the owner's own calls are free.
package sandboxes_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func setPrice(t *testing.T, f *fixture, body string, out any) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPut, "/v1/sandbox-tools/analyze-report/price", strings.NewReader(body))
	r.SetPathValue("name", "analyze-report")
	w := httptest.NewRecorder()
	f.h.SetToolPrice(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

func readCallView(t *testing.T, f *fixture, acct state.Account, name, id string) api.SandboxToolCall {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/"+name+"/calls/"+id, nil)
	r.SetPathValue("name", name)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	f.h.GetToolCall(w, r, acct)
	var c api.SandboxToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil || w.Code != http.StatusOK {
		t.Fatalf("read %s = %d %s", id, w.Code, w.Body)
	}
	return c
}

func TestGrantedCallsTakeTheAgreedPrice(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	var v api.SandboxToolVersion
	if code := setPrice(t, f, `{"price_millicents":5000}`, &v); code != http.StatusOK || v.PriceMillicents != 5000 || v.N != 1 {
		t.Fatalf("price = %d %+v", code, v)
	}
	var listed api.ListGrantedSandboxToolsResponse
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools-granted", nil)
	w := httptest.NewRecorder()
	f.h.ListGrantedTools(w, r, proAccount(grantee))
	if _ = json.Unmarshal(w.Body.Bytes(), &listed); len(listed.Tools) != 1 || listed.Tools[0].PriceMillicents != 5000 {
		t.Fatalf("granted = %s", w.Body)
	}
	var granted, own api.SandboxToolCall
	callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, &granted)
	callAs(t, f, pro(), "analyze-report", `{"input":{"ticker":"ACME"}}`, &own)
	if ts.calls[0].PriceMillicents != 5000 || ts.calls[1].PriceMillicents != 0 {
		t.Fatalf("prices = %d, %d; want 5000 for the grantee, 0 for the owner", ts.calls[0].PriceMillicents, ts.calls[1].PriceMillicents)
	}
	if c := readCallView(t, f, proAccount(grantee), "owner.analyze-report", granted.ID); c.Charged || c.PriceMillicents != 5000 {
		t.Fatalf("queued call view = %+v: not charged until it succeeds", c)
	}
	ts.calls[0].State, ts.calls[0].Output = api.SandboxToolCallSucceeded, json.RawMessage(`{"score":0.9}`)
	if c := readCallView(t, f, proAccount(grantee), "owner.analyze-report", granted.ID); !c.Charged {
		t.Fatalf("succeeded call view = %+v, want charged", c)
	}
	ts.calls[1].State, ts.calls[1].Output = api.SandboxToolCallSucceeded, json.RawMessage(`{"score":0.9}`)
	if c := readCallView(t, f, pro(), "analyze-report", own.ID); c.Charged {
		t.Fatalf("owner's own call view = %+v, want free", c)
	}

	// A grant's own price wins over the version's, even a free one.
	var g api.SandboxToolGrant
	if code := grantCall(t, f, `{"grantee":"`+granteeEmail+`","calls_per_day":5,"price_millicents":0}`, &g); code != http.StatusCreated ||
		g.PriceMillicents == nil || *g.PriceMillicents != 0 {
		t.Fatalf("regrant = %d %+v", code, g)
	}
	callAs(t, f, proAccount(grantee), "owner.analyze-report", `{"input":{"ticker":"ACME"}}`, &granted)
	if got := ts.calls[2].PriceMillicents; got != 0 {
		t.Fatalf("price under a free grant = %d", got)
	}
	if ts.calls[0].PriceMillicents != 5000 {
		t.Fatalf("an earlier call's price changed to %d", ts.calls[0].PriceMillicents)
	}
}

func TestToolPricesAreBounded(t *testing.T) {
	f, ts := grantedTool(t, `{"grantee":"`+granteeEmail+`","calls_per_day":5}`)
	for _, body := range []string{`{"price_millicents":-1}`, `{"price_millicents":10000001}`, `{"price_millicents":5,"version":-1}`} {
		var p api.Problem
		if setPrice(t, f, body, &p); p.Code != api.CodeValidation {
			t.Errorf("price %s = %+v, want validation", body, p)
		}
	}
	var p api.Problem
	if setPrice(t, f, `{"price_millicents":5,"version":9}`, &p); p.Code != api.CodeSandboxToolNotFound {
		t.Errorf("unknown version = %+v", p)
	}
	if grantCall(t, f, `{"grantee":"`+granteeEmail+`","calls_per_day":5,"price_millicents":-5}`, &p); p.Code != api.CodeValidation {
		t.Errorf("negative grant price = %+v", p)
	}
	if ts.current().PriceMillicents != 0 {
		t.Fatalf("refused prices changed the version: %d", ts.current().PriceMillicents)
	}
}
