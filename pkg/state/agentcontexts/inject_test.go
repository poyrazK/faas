package agentcontexts_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

func TestPinnedForInjection(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{
		"instructions/style.md": "Short sentences.\n", "knowledge/go.md": "not pinned\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml":       "requires: [base@live]\npinned: [instructions/**, rules.md]\n",
		"instructions/ui.md": "Use Dialog.\n", "rules.md": "No modals on mobile.\n", "knowledge/nav.md": "drawer\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	res, files, err := s.Pinned(ctx, acct, "frontend", 0)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Package+"/"+f.Path)
	}
	want := 0
	for _, f := range res.Files {
		if f.Pinned {
			want++
		}
	}
	if len(files) != want || want != 3 || res.ID == "" {
		t.Fatalf("pinned %v of resolution %+v", paths, res.Files)
	}
	text := agentcontext.RenderPinned(files)
	if !strings.Contains(text, "<!-- context: base@1/instructions/style.md -->") || strings.Contains(text, "not pinned") {
		t.Fatalf("render = %q", text)
	}
	if _, _, err := s.Pinned(ctx, acct, "ghost", 0); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("unknown package err = %v", err)
	}
	big := strings.Repeat("x", api.AgentContextInjectMaxBytes/2+1)
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "huge", map[string]string{
		"instructions/a.md": big, "instructions/b.md": big + "y"}), "", false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Pinned(ctx, acct, "huge", 0); !errors.Is(err, agentcontexts.ErrPinnedTooLarge) {
		t.Fatalf("oversized pinned text err = %v", err)
	}
}

// adr: 20261218233807 — an injected run's pinned files reached the model; only
// the ones it had to read itself can be unread.
func TestInjectedFilesAreNotUnread(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{
		"instructions/style.md": "Short sentences.\n", "knowledge/go.md": "go\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml": "requires: [base@live]\n", "instructions/ui.md": "Use Dialog.\n", "knowledge/nav.md": "drawer\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	res, err := s.Resolve(ctx, acct, "frontend", 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Resolve(ctx, acct, "base", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{
		"instructions/style.md": "Long sentences.\n", "knowledge/go.md": "go\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	newer, err := s.Resolve(ctx, acct, "base", 2)
	if err != nil {
		t.Fatal(err)
	}
	inject := func(r api.AgentContextResolution) agentcontexts.ReadEvent {
		return agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: r, Package: r.Root.Name, Version: r.Root.Version}
	}
	read := agentcontexts.ReadEvent{Kind: api.AgentContextEventRead, Resolution: res, Package: "frontend", Version: 1, Path: "knowledge/nav.md"}
	all := "base@1/instructions/style.md base@1/knowledge/go.md frontend@1/instructions/ui.md"
	for _, tc := range []struct {
		name   string
		events []agentcontexts.ReadEvent
		want   string
	}{
		{"injected", []agentcontexts.ReadEvent{inject(res), inject(res)}, "base@1/knowledge/go.md frontend@1/knowledge/nav.md"},
		{"injected-and-read", []agentcontexts.ReadEvent{inject(res), read}, "base@1/knowledge/go.md"},
		{"read-only", []agentcontexts.ReadEvent{read}, all},
		{"dependency-injected", []agentcontexts.ReadEvent{read, inject(other)}, "base@1/knowledge/go.md frontend@1/instructions/ui.md"},
		{"newer-dependency-injected", []agentcontexts.ReadEvent{read, inject(newer)}, all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, ev := range tc.events {
				if err := s.RecordRead(ctx, acct, tc.name, ev); err != nil {
					t.Fatal(err)
				}
			}
			d, err := s.RunDetail(ctx, acct, tc.name)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(d.Unread, " "); got != tc.want {
				t.Fatalf("unread = %q, want %q", got, tc.want)
			}
		})
	}
}

// adr: 20261218233807 amendment 16 — the files under rules/ come with the
// resolution, and a rule added for the task is recorded once and not unread.
func TestRuleFilesAndEvents(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "base", map[string]string{"rules/go.md": "---\npaths: ['*.go']\n---\nGo\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{
		"context.yaml": "requires: [base@live]\npinned: [rules/all.md]\n", "rules/all.md": "All\n", "rules/sql.md": "---\nwords: [sql]\n---\nSQL\n",
		"rules/big.md": strings.Repeat("x", api.AgentContextRuleMaxBytes+1), "knowledge/nav.md": "drawer\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	res, _, err := s.Pinned(ctx, acct, "frontend", 0)
	if err != nil {
		t.Fatal(err)
	}
	rules, leftOut, err := s.RuleFiles(ctx, acct, res)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 2 || leftOut != 0 || rules[0].Path != "rules/go.md" || rules[0].Package != "base" || rules[1].Path != "rules/sql.md" || !strings.Contains(string(rules[1].Text), "SQL") {
		t.Fatalf("rules = %+v", rules)
	}
	for range 2 {
		if err := s.RecordRead(ctx, acct, "task", agentcontexts.ReadEvent{Kind: api.AgentContextEventInject, Resolution: res, Package: "frontend", Version: 1, Rules: []agentcontext.PinnedFile{rules[1].PinnedFile}}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.RunDetail(ctx, acct, "task")
	if err != nil {
		t.Fatal(err)
	}
	added := 0
	for _, e := range d.Events {
		if e.Kind == api.AgentContextEventInject && e.Path == "rules/sql.md" {
			added++
		}
	}
	if got := strings.Join(d.Unread, " "); added != 1 || got != "base@1/rules/go.md frontend@1/knowledge/nav.md frontend@1/rules/big.md" {
		t.Fatalf("recorded %d times, unread %q", added, got)
	}
}

// adr: 20261218233807 amendment 16 — files without conditions take no rule's
// place, and rules over the limit of all packages together are counted.
func TestRuleFilesLimit(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	push := func(name, manifest string, plain, rules int) {
		files := map[string]string{"context.yaml": manifest}
		for i := range plain {
			files[fmt.Sprintf("rules/%s/a%03d.md", name, i)] = fmt.Sprintf("plain %d\n", i)
		}
		for i := range rules {
			files[fmt.Sprintf("rules/%s/r%03d.md", name, i)] = fmt.Sprintf("---\nwords: [w%d]\n---\n", i)
		}
		if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, name, files), "", false); err != nil {
			t.Fatal(err)
		}
	}
	push("base", "name: base\n", 90, 60)
	push("frontend", "requires: [base@live]\n", 0, 60)
	res, _, err := s.Pinned(ctx, acct, "frontend", 0)
	if err != nil {
		t.Fatal(err)
	}
	rules, leftOut, err := s.RuleFiles(ctx, acct, res)
	if err != nil || len(rules) != api.AgentContextRulesMax || leftOut != 20 {
		t.Fatalf("%d rules, %d left out, %v", len(rules), leftOut, err)
	}
}

func TestContextBindings(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	const (
		app      = "aaaaaaaa-0000-0000-0000-000000000001"
		aiInt    = "bbbbbbbb-0000-0000-0000-000000000001"
		plainInt = "bbbbbbbb-0000-0000-0000-000000000002"
	)
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO apps (id, account_id, slug) VALUES ($1, $2, 'web')`, []any{app, acct}},
		{`INSERT INTO outbound_integrations (id, account_id, name, ai_provider) VALUES ($1, $2, 'openai', 'openai'), ($3, $2, 'stripe', NULL)`, []any{aiInt, acct, plainInt}},
		{`INSERT INTO outbound_app_bindings (account_id, app_id, integration_id) VALUES ($1, $2, $3), ($1, $2, $4)`, []any{acct, app, aiInt, plainInt}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "frontend", map[string]string{"instructions/ui.md": "Use Dialog.\n"}), "", false); err != nil {
		t.Fatal(err)
	}
	b, err := s.SetBinding(ctx, acct, app, aiInt, "frontend", 0)
	if err != nil || b.Context != "frontend@live" || b.Inject != api.AgentContextInjectPinned || b.PinnedTokens == 0 {
		t.Fatalf("SetBinding = %+v, %v", b, err)
	}
	if b, err = s.SetBinding(ctx, acct, app, aiInt, "frontend", 1); err != nil || b.Context != "frontend@1" {
		t.Fatalf("rebind = %+v, %v", b, err)
	}
	for _, tc := range []struct {
		name, integration, pkg string
		acct                   string
	}{
		{"not an AI integration", plainInt, "frontend", acct},
		{"unknown package", aiInt, "ghost", acct},
		{"another account", aiInt, "frontend", other},
	} {
		if _, err := s.SetBinding(ctx, tc.acct, app, tc.integration, tc.pkg, 0); !errors.Is(err, agentcontexts.ErrNotFound) {
			t.Errorf("%s: err = %v; want ErrNotFound", tc.name, err)
		}
	}
	list, err := s.ListBindings(ctx, acct)
	if err != nil || len(list) != 1 || list[0].App != "web" || list[0].IntegrationName != "openai" || list[0].Context != "frontend@1" {
		t.Fatalf("ListBindings = %+v, %v", list, err)
	}
	if err := s.Delete(ctx, acct, "frontend"); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListBindings(ctx, acct); len(list) != 0 {
		t.Fatalf("deleting the package left bindings: %+v", list)
	}
	if err := s.DeleteBinding(ctx, acct, app, aiInt); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("DeleteBinding of none = %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM outbound_app_bindings`); err != nil {
		t.Fatal(err)
	}
}
