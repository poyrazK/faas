package sandboxes_test

// adr: 20270101075000 — a session's private calls from its side, and an app's
// from the app's.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxPrivateCalls(ctx context.Context, accountID, id string, after *agentstore.SandboxPrivateCallCursor, limit int) ([]agentstore.SandboxPrivateCallGroup, error) {
	f.mu.Lock()
	_, err := f.find(accountID, id)
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.AppSandboxCalls(ctx, "", after, limit)
}

func (f *fakeStore) AppSandboxCalls(_ context.Context, _ string, after *agentstore.SandboxPrivateCallCursor, limit int) ([]agentstore.SandboxPrivateCallGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rows := f.privateCalls
	for i, g := range rows {
		if after != nil && g.ID == after.ID && g.Minute.Equal(after.Minute) {
			rows = rows[i+1:]
			break
		}
	}
	return rows[:min(limit, len(rows))], nil
}

func (f *fakeStore) SandboxPrivateRefusals(ctx context.Context, accountID, id string, before int64, limit int) ([]agentstore.SandboxPrivateRefusal, error) {
	f.mu.Lock()
	_, err := f.find(accountID, id)
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.AppSandboxRefusals(ctx, "", before, limit)
}

func (f *fakeStore) AppSandboxRefusals(_ context.Context, _ string, before int64, limit int) ([]agentstore.SandboxPrivateRefusal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var rows []agentstore.SandboxPrivateRefusal
	for _, e := range f.privateRefusals {
		if before == 0 || e.ID < before {
			rows = append(rows, e)
		}
	}
	return rows[:min(limit, len(rows))], nil
}

func TestPrivateCallHistory(t *testing.T) {
	f := newFixture(t)
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	app := state.App{ID: "app-1", Slug: "billing"}
	appCalls := func(w http.ResponseWriter, r *http.Request, acct state.Account) { f.h.GetAppCalls(w, r, acct, app) }
	appRefusals := func(w http.ResponseWriter, r *http.Request, acct state.Account) { f.h.GetAppRefusals(w, r, acct, app) }
	all := map[string]func(http.ResponseWriter, *http.Request, state.Account){"calls": f.h.GetPrivateCalls, "refusals": f.h.GetPrivateRefusals,
		"app calls": appCalls, "app refusals": appRefusals}
	for name, h := range all {
		var prob api.Problem
		if code := f.call(t, h, pro(), http.MethodGet, "", "", sb.ID, &prob); code < 400 || prob.Code != api.CodeSandboxUnsupported {
			t.Fatalf("%s with the switch off = %d %+v", name, code, prob)
		}
	}
	f.h.TrafficLog = true
	at := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	out := agentstore.SandboxPrivateParty{SandboxID: sb.ID, Direction: "out", Kind: "app", PeerID: "app-1", Peer: "billing", Environment: "default", Port: 80}
	in := out
	in.Direction, in.Port = "in", 5432
	group := func(id int64, p agentstore.SandboxPrivateParty) agentstore.SandboxPrivateCallGroup {
		return agentstore.SandboxPrivateCallGroup{ID: id, SandboxPrivateCallKey: agentstore.SandboxPrivateCallKey{Minute: at, SandboxPrivateParty: p, Result: "allowed"},
			SandboxPrivateCallCounts: agentstore.SandboxPrivateCallCounts{Calls: id, Responses5xx: 1, BytesUp: 4, BytesDown: 5}}
	}
	f.store.privateCalls = []agentstore.SandboxPrivateCallGroup{group(9, out), group(4, in)}
	f.store.privateRefusals = []agentstore.SandboxPrivateRefusal{{ID: 9, At: at, SandboxPrivateParty: out, Reason: "app_refuses", Attempts: 2}, {ID: 4, At: at, SandboxPrivateParty: in, Reason: "port", Attempts: 1}}

	var calls, more api.SandboxPrivateCalls
	if code := f.call(t, f.h.GetPrivateCalls, pro(), http.MethodGet, "/x?limit=1", "", sb.ID, &calls); code != http.StatusOK || len(calls.Calls) != 1 || calls.NextCursor == "" || calls.RetentionDays != 30 ||
		calls.Calls[0].Environment != "production" || calls.Calls[0].Peer != "billing" || calls.Calls[0].BytesUp != 4 || calls.Calls[0].Responses5xx != 1 {
		t.Fatalf("calls = %d %+v", code, calls)
	}
	if code := f.call(t, f.h.GetPrivateCalls, pro(), http.MethodGet, "/x?limit=1&cursor="+calls.NextCursor, "", sb.ID, &more); code != http.StatusOK || len(more.Calls) != 1 || more.Calls[0].Direction != "in" || more.NextCursor != "" {
		t.Fatalf("second page = %d %+v", code, more)
	}
	var appSide api.AppSandboxCalls
	if code := f.call(t, appCalls, pro(), http.MethodGet, "", "", "", &appSide); code != http.StatusOK || appSide.App != "billing" || len(appSide.Calls) != 2 ||
		appSide.Calls[0].Direction != "in" || appSide.Calls[1].Direction != "out" || appSide.Calls[0].BytesUp != 5 || appSide.Calls[0].SandboxID != sb.ID {
		t.Fatalf("app calls = %d %+v", code, appSide)
	}
	var refused, last api.SandboxPrivateRefusals
	if code := f.call(t, f.h.GetPrivateRefusals, pro(), http.MethodGet, "/x?limit=1", "", sb.ID, &refused); code != http.StatusOK || len(refused.Refusals) != 1 || refused.Refusals[0].Attempts != 2 {
		t.Fatalf("refusals = %d %+v", code, refused)
	}
	if code := f.call(t, f.h.GetPrivateRefusals, pro(), http.MethodGet, "/x?cursor="+refused.NextCursor, "", sb.ID, &last); code != http.StatusOK || len(last.Refusals) != 1 || last.Refusals[0].Reason != "port" {
		t.Fatalf("second page of refusals = %d %+v", code, last)
	}
	var appRefused api.AppSandboxRefusals
	if code := f.call(t, appRefusals, pro(), http.MethodGet, "/x?limit=1", "", "", &appRefused); code != http.StatusOK || len(appRefused.Refusals) != 1 || appRefused.Refusals[0].Direction != "in" || appRefused.NextCursor == "" {
		t.Fatalf("app refusals = %d %+v", code, appRefused)
	}

	for name, h := range all {
		for _, bad := range []string{"limit=0", "limit=x", "cursor=!", "cursor=e30"} {
			if code := f.call(t, h, pro(), http.MethodGet, "/x?"+bad, "", sb.ID, nil); code < 400 || code >= 500 {
				t.Errorf("%s?%s = %d", name, bad, code)
			}
		}
	}
	other := pro()
	other.ID = "33333333-3333-3333-3333-333333333333"
	for _, name := range []string{"calls", "refusals"} {
		if code := f.call(t, all[name], other, http.MethodGet, "", "", sb.ID, nil); code != http.StatusNotFound {
			t.Errorf("another account's %s = %d", name, code)
		}
	}
}
