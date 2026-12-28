package apidserver

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
)

// cardRecorder is an agent store that only records cards.
type cardRecorder struct {
	agents.Store
	saved, copied map[string]string
}

func (c *cardRecorder) SaveAgentCard(_ context.Context, _, _, deployment string, card []byte) error {
	c.saved[deployment] = string(card)
	return nil
}

func (c *cardRecorder) CopyAgentCard(_ context.Context, from, to string) error {
	c.copied[to] = from
	return nil
}

// adr: 20261218143724 §2.1 — a pushed production build stores its agent card
// like an uploaded one, so does a branch build, whose release may be promoted
// into production, and a retry copies the card
// of the deployment it retries.
func TestAgentCardOnPushAndRetry(t *testing.T) {
	m, err := gregalemanifest.ParseBytes([]byte(`agent:
  card:
    name: Reviewer
    description: Reviews contracts for other agents.
    skills:
      - id: review
        description: Review a contract.
`))
	if err != nil {
		t.Fatal(err)
	}
	cards := &cardRecorder{saved: map[string]string{}, copied: map[string]string{}}
	s := &server{store: state.NewMemStore(), agentAPI: &agents.Handler{Store: cards}}
	ctx := t.Context()
	for _, scope := range []string{"", "staging"} {
		prepare, problem := s.prepareBridgeBuild(ctx, state.Account{ID: "acct"}, state.App{ID: "app"}, m, scope)
		if problem != nil {
			t.Fatal(problem)
		}
		if prepare != nil {
			if err := prepare(ctx, state.Deployment{ID: "dep-" + scope}); err != nil {
				t.Fatal(err)
			}
		}
		if cards.saved["dep-"+scope] == "" {
			t.Errorf("scope %q: card not saved", scope)
		}
	}
	if err := s.copyRetriedAgentCard(ctx, "dep-", "dep-2"); err != nil || cards.copied["dep-2"] != "dep-" {
		t.Fatalf("retry copied %v: %v", cards.copied, err)
	}
}

// adr: 20261218143724 slice 3c — a statement has one currency: agent tasks,
// priced in USD, wait for their own revision when the rate cards use another.
func TestStatementAgentTasksCurrency(t *testing.T) {
	tasks := []state.APIConsumerStatementAgentTask{{HandoffID: "h", AmountMillicents: 1000}}
	for _, tc := range []struct {
		name, currency string
		usage          bool
		tasks          []state.APIConsumerStatementAgentTask
		want           string
		billed         int
	}{
		{"no tasks", "EUR", true, nil, "EUR", 0},
		{"USD usage", "USD", true, tasks, "USD", 1},
		{"no rate cards", "", true, tasks, "USD", 1},
		{"EUR usage first", "EUR", true, tasks, "EUR", 0},
		{"then the tasks", "EUR", false, tasks, "USD", 1},
	} {
		currency, billed := statementAgentTasks(tc.currency, tc.usage, tc.tasks)
		if currency != tc.want || len(billed) != tc.billed {
			t.Errorf("%s: %s with %d tasks, want %s with %d", tc.name, currency, len(billed), tc.want, tc.billed)
		}
	}
}

// cardCopyStore is a store whose deployments have cards.
type cardCopyStore struct {
	*state.MemStore // teststorecheck:allow implements the optional DeploymentAgentCardStore, which a statetest wrapper hides
	copied          map[string]string
}

func (c *cardCopyStore) CopyDeploymentAgentCard(_ context.Context, from, to string) error {
	c.copied[to] = from
	return nil
}

// adr: 20261218143724 §2.1 — a promoted release has the agent card of the
// release it promotes, whose artifact it runs.
func TestPromotionCopiesAgentCard(t *testing.T) {
	ctx := t.Context()
	_, mem, _, _, app := NewProjectLifecycleFixture(t)
	store := &cardCopyStore{MemStore: mem, copied: map[string]string{}}
	source, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	target, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	if err := copyPromotedArtifactStamps(ctx, store, source, target.ID); err != nil {
		t.Fatal(err)
	}
	if store.copied[target.ID] != source.ID {
		t.Fatalf("copied cards %v, want %s from %s", store.copied, target.ID, source.ID)
	}
}

// adr: 20261218143724 §2.1 — a GitOps candidate gets the card of its
// workload's own manifest, or the repository's. A manifest without a usable
// card does not stop the sync: GitOps reads nothing else from that file.
func TestEnvironmentGitAgentCard(t *testing.T) {
	card := func(name string) string {
		return "agent:\n  card:\n    name: " + name + "\n    description: Reviews.\n    skills:\n      - id: review\n        description: Review.\n"
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"workload manifest wins", map[string]string{"shop/gregale.yaml": card("Root"), "shop/apps/api/gregale.yaml": card("Local"), "shop/apps/api/x": "x"}, "Local"},
		{"repository manifest", map[string]string{"shop/gregale.yaml": card("Root"), "shop/apps/api/x": "x"}, "Root"},
		{"no manifest", map[string]string{"shop/apps/api/x": "x"}, ""},
		{"manifest without a card", map[string]string{"shop/apps/api/gregale.yaml": "name: api\n"}, ""},
		{"unusable manifest", map[string]string{"shop/apps/api/gregale.yaml": "agent: ["}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv(sourceSpoolRootEnv, root)
			path := filepath.Join(root, "source.tar.gz")
			writeBridgeSourceArchive(t, path, tc.files)
			got := (&server{}).environmentGitAgentCard(t.Context(), path, state.EnvironmentWorkloadSourceRequest{Source: api.EnvironmentWorkloadSource{Directory: "apps/api"}})
			if tc.want == "" && got != nil || tc.want != "" && !strings.Contains(string(got), `"`+tc.want+`"`) {
				t.Fatalf("card %s, want %q", got, tc.want)
			}
		})
	}
}
