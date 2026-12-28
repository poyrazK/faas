// adr: 20261228185458 §4 — an account pages through what its session
// connected to and what it was refused; the log is off by default and never
// another account's.
package sandboxes_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxTraffic(_ context.Context, accountID, id string, after *agentstore.SandboxTrafficCursor, limit int) ([]agentstore.SandboxTrafficGroup, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, id); err != nil {
		return nil, err
	}
	rows := f.traffic
	if after != nil {
		for i, g := range rows {
			if g.Minute.Equal(after.Minute) && g.Host == after.Host && g.Port == after.Port && g.Protocol == after.Protocol && g.Result == after.Result {
				rows = rows[i+1:]
				break
			}
		}
	}
	return rows[:min(limit, len(rows))], nil
}

func (f *fakeStore) SandboxDestinations(_ context.Context, accountID, id string, limit int) ([]agentstore.SandboxDestination, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, id); err != nil {
		return nil, err
	}
	return f.destinations[:min(limit, len(f.destinations))], nil
}

func (f *fakeStore) SandboxTrafficRefusals(_ context.Context, accountID, id string, before int64, limit int) ([]agentstore.SandboxTrafficRefusal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.find(accountID, id); err != nil {
		return nil, err
	}
	var rows []agentstore.SandboxTrafficRefusal
	for _, r := range f.refusals {
		if before == 0 || r.ID < before {
			rows = append(rows, r)
		}
	}
	return rows[:min(limit, len(rows))], nil
}

func TestSessionTraffic(t *testing.T) {
	f := newFixture(t)
	sb, _ := f.create(t, pro(), `{"preset":"codex"}`)
	var prob api.Problem
	if code := f.call(t, f.h.GetTraffic, pro(), http.MethodGet, "", "", sb.ID, &prob); code < 400 || prob.Code != api.CodeSandboxUnsupported {
		t.Fatalf("with the switch off = %d %+v", code, prob)
	}
	f.h.TrafficLog = true
	at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	f.store.traffic = []agentstore.SandboxTrafficGroup{
		{Minute: at, Host: "a.example", Port: 443, Protocol: "tcp", Result: "allowed", Connections: 3, BytesUp: 4, BytesDown: 5},
		{Minute: at, Host: "b.example", Port: 443, Protocol: "tcp", Result: "failed", Connections: 1},
		{Minute: at.Add(-time.Minute), Host: "a.example", Port: 443, Protocol: "tcp", Result: "allowed", Connections: 9}}
	f.store.refusals = []agentstore.SandboxTrafficRefusal{{ID: 9, At: at, Host: "evil.example", Port: 443, Reason: "policy"},
		{ID: 4, At: at, Host: "x.example", Reason: "budget"}}

	var hosts []string
	for cursor, pages := "", 0; ; pages++ {
		var got api.SandboxTraffic
		if code := f.call(t, f.h.GetTraffic, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/traffic?limit=2&cursor="+url.QueryEscape(cursor), "", sb.ID, &got); code != http.StatusOK ||
			got.SandboxID != sb.ID || got.RetentionDays != 30 || pages > 1 {
			t.Fatalf("page %d = %d %+v", pages, code, got)
		}
		for _, e := range got.Traffic {
			hosts = append(hosts, e.Host)
		}
		if cursor = got.NextCursor; cursor == "" {
			break
		}
	}
	if len(hosts) != 3 || hosts[1] != "b.example" || hosts[2] != "a.example" {
		t.Fatalf("hosts over the pages = %v", hosts)
	}
	var first, second api.SandboxTrafficRefusals
	target := "/v1/sandboxes/" + sb.ID + "/traffic/refusals?limit=1&cursor="
	if code := f.call(t, f.h.GetTrafficRefusals, pro(), http.MethodGet, target, "", sb.ID, &first); code != http.StatusOK || len(first.Refusals) != 1 ||
		first.Refusals[0].Reason != "policy" || first.NextCursor == "" {
		t.Fatalf("refusals = %d %+v", code, first)
	}
	if code := f.call(t, f.h.GetTrafficRefusals, pro(), http.MethodGet, target+first.NextCursor, "", sb.ID, &second); code != http.StatusOK ||
		len(second.Refusals) != 1 || second.Refusals[0].Host != "x.example" || second.NextCursor != "" {
		t.Fatalf("second page = %d %+v", code, second)
	}

	for _, bad := range []string{"limit=0", "limit=1001", "limit=x", "cursor=!", "cursor=e30"} {
		for name, h := range map[string]func(http.ResponseWriter, *http.Request, state.Account){"traffic": f.h.GetTraffic, "traffic/refusals": f.h.GetTrafficRefusals} {
			if code := f.call(t, h, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/"+name+"?"+bad, "", sb.ID, nil); code < 400 || code >= 500 {
				t.Errorf("%s?%s = %d", name, bad, code)
			}
		}
	}
	other := pro()
	other.ID = "33333333-3333-3333-3333-333333333333"
	if code := f.call(t, f.h.GetTraffic, other, http.MethodGet, "", "", sb.ID, nil); code != http.StatusNotFound {
		t.Fatalf("another account's read = %d", code)
	}
	if code := f.call(t, f.h.GetTrafficRefusals, other, http.MethodGet, "", "", sb.ID, nil); code != http.StatusNotFound {
		t.Fatalf("another account's refusals = %d", code)
	}
}
