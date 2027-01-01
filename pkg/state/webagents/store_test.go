package webagents_test

// adr: 20261223163000

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/webagents"
)

const (
	account  = "11111111-1111-1111-1111-111111111111"
	app      = "33333333-3333-3333-3333-333333333333"
	otherApp = "44444444-4444-4444-4444-444444444444"
)

func open(t *testing.T) *webagents.Store {
	t.Helper()
	pool := pgtest.Open(t)
	names, err := migrations.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var up string
	for _, n := range names { // in order
		if strings.HasSuffix(n.Name(), "_web_agent_live_settings.sql") || strings.HasSuffix(n.Name(), "_web_agent_tests.sql") || strings.HasSuffix(n.Name(), "_web_agent_services.sql") {
			raw, err := migrations.FS.ReadFile(n.Name())
			if err != nil {
				t.Fatal(err)
			}
			part, _, _ := strings.Cut(string(raw), "-- +goose Down")
			up += part
		}
	}
	for _, q := range []string{`CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL)`, up, up, // the second run proves replay
		`INSERT INTO apps VALUES ('` + app + `','` + account + `'),('` + otherApp + `','` + account + `')`} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	return webagents.New(pool)
}

func to(settings string) func(json.RawMessage) (json.RawMessage, error) {
	return func(json.RawMessage) (json.RawMessage, error) { return json.RawMessage(settings), nil }
}

func TestSettingsKeepTheirHistory(t *testing.T) {
	s, ctx := open(t), t.Context()
	if _, err := s.Get(ctx, app); !errors.Is(err, webagents.ErrNotFound) {
		t.Fatalf("an app without settings: %v", err)
	}
	for _, name := range []string{"a", "b", "b", "c"} {
		if err := s.Change(ctx, app, to(`{"name":"`+name+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	agent, err := s.Get(ctx, app)
	if err != nil || agent.Revision != 4 || agent.Hosted || !strings.Contains(string(agent.Settings), `"c"`) {
		t.Fatalf("agent = %+v, %v; a change that changes nothing is no revision", agent, err)
	}
	if err := s.Restore(ctx, app, 2); err != nil {
		t.Fatal(err)
	}
	agent, _ = s.Get(ctx, app)
	versions, err := s.Versions(ctx, app)
	if err != nil || agent.Revision != 5 || !strings.Contains(string(agent.Settings), `"a"`) || len(versions) != 4 || versions[0].Revision != 4 {
		t.Fatalf("after a restore: %+v %+v %v", agent, versions, err)
	}
	if err := s.Restore(ctx, app, 99); !errors.Is(err, webagents.ErrNotFound) {
		t.Fatalf("restore of no version: %v", err)
	}
	refused := errors.New("refused")
	if err := s.Change(ctx, app, func(json.RawMessage) (json.RawMessage, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Fatalf("refused change: %v", err)
	}
	for i := range api.WebAgentVersionsKept + 5 {
		if err := s.Change(ctx, app, to(fmt.Sprintf(`{"name":"n%d"}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	if versions, _ = s.Versions(ctx, app); len(versions) != api.WebAgentVersionsKept {
		t.Fatalf("kept %d versions", len(versions))
	}
}

func TestConcurrentChangesAllCount(t *testing.T) {
	s, ctx := open(t), t.Context()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			err := s.Change(ctx, app, func(now json.RawMessage) (json.RawMessage, error) {
				var m map[string]int
				if err := json.Unmarshal(now, &m); err != nil {
					return nil, err
				}
				m[fmt.Sprint(i)] = 1
				return json.Marshal(m)
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	agent, err := s.Get(ctx, app)
	var m map[string]int
	if err != nil || json.Unmarshal(agent.Settings, &m) != nil || len(m) != 8 {
		t.Fatalf("settings = %s, %v", agent.Settings, err)
	}
}

func TestSiteAndSeen(t *testing.T) {
	s, ctx := open(t), t.Context()
	if err := s.SetSite(ctx, app, "https://a.test", false, nil); !errors.Is(err, webagents.ErrNotFound) {
		t.Fatalf("site of no agent: %v", err)
	}
	if err := s.Ensure(ctx, app, true); err != nil {
		t.Fatal(err)
	}
	for _, pages := range [][]webagents.Page{{{"https://a.test/", "Home", "hi"}, {"https://a.test/b", "B", "b"}}, {{"https://a.test/", "Home", "new"}}} {
		if err := s.SetSite(ctx, app, "https://a.test", true, pages); err != nil {
			t.Fatal(err)
		}
	}
	pages, err := s.Pages(ctx, app)
	agent, getErr := s.Get(ctx, app)
	if err != nil || getErr != nil || len(pages) != 1 || pages[0].Text != "new" || agent.Pages != 1 || agent.PagesRevision != 2 || !agent.SiteMore || agent.SiteReadAt.IsZero() || !agent.Hosted {
		t.Fatalf("pages = %+v agent = %+v %v %v", pages, agent, err, getErr)
	}
	if err := s.SetSite(ctx, app, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Seen(ctx, app, 1); err != nil {
		t.Fatal(err)
	}
	if agent, _ = s.Get(ctx, app); agent.Pages != 0 || !agent.SiteReadAt.IsZero() || agent.SeenRevision != 1 || agent.SeenAt.IsZero() {
		t.Fatalf("agent = %+v", agent)
	}
}

func TestSiteReadsAreCountedPerAccount(t *testing.T) {
	s, ctx := open(t), t.Context()
	at := time.Date(2026, 12, 29, 10, 30, 0, 0, time.UTC)
	for _, id := range []string{app, otherApp} {
		if err := s.Ensure(ctx, id, true); err != nil {
			t.Fatal(err)
		}
	}
	for i, id := range []string{app, otherApp, app} {
		if err := s.TakeRead(ctx, account, id, at, 3); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if err := s.TakeRead(ctx, account, otherApp, at, 3); !errors.Is(err, webagents.ErrTooManyReads) {
		t.Fatalf("fourth read: %v", err)
	}
	if err := s.TakeRead(ctx, account, otherApp, at.Add(time.Hour), 3); err != nil {
		t.Fatalf("next hour: %v", err)
	}
}

// A change of services reaches the running agent and is not in the history.
func TestServices(t *testing.T) {
	s, ctx := open(t), t.Context()
	add := func(name string) func([]api.WebAgentService) ([]api.WebAgentService, error) {
		return func(now []api.WebAgentService) ([]api.WebAgentService, error) {
			return append(now, api.WebAgentService{Name: name, Actions: []api.WebAgentServiceAction{{Tool: name + "_x", InputSchema: json.RawMessage(`{"type":"object"}`)}}}), nil
		}
	}
	if err := s.SetServices(ctx, app, add("shop")); !errors.Is(err, webagents.ErrNotFound) {
		t.Fatalf("an app without settings: %v", err)
	}
	if err := s.Ensure(ctx, app, false); err != nil {
		t.Fatal(err)
	}
	before, err := s.Get(ctx, app)
	if err != nil || len(before.Services) != 0 {
		t.Fatalf("at first: %+v %v", before, err)
	}
	var wait sync.WaitGroup
	for _, name := range []string{"a", "b", "c", "d"} {
		wait.Go(func() {
			if err := s.SetServices(ctx, app, add(name)); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	after, err := s.Get(ctx, app)
	if err != nil || len(after.Services) != 4 || after.PagesRevision != before.PagesRevision+4 || after.Revision != before.Revision {
		t.Fatalf("after 4 changes at once: %+v %v", after, err)
	}
	refused := errors.New("no")
	if err := s.SetServices(ctx, app, func([]api.WebAgentService) ([]api.WebAgentService, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if err := s.SetServices(ctx, app, func([]api.WebAgentService) ([]api.WebAgentService, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if last, err := s.Get(ctx, app); err != nil || len(last.Services) != 0 {
		t.Fatalf("after all were taken away: %+v %v", last, err)
	}
}
