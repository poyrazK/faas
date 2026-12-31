package apidserver

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const sourceAgentsYAML = "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: agents/triage.md\n"

const sourceTeamsYAML = "teams:\n  - name: sorters\n    budget_usd: 1\n    members: [{ agent: triage }]\n    tasks: [{ key: sort, agent: triage, brief: teams/sort.md }]\n"

// Teams follow a flag rule for the app's organization, as their routes do.
func TestDeclaredTeamsFollowTheAppsOrganization(t *testing.T) {
	const org = "0f0e0d0c-0000-4000-8000-000000000001"
	on, s := true, &server{}
	s.seedPlatformFlag(platformflags.AgentTeams, platformflags.Definition{Enabled: true, Rules: []platformflags.Rule{{ID: "org", Orgs: []string{org}, Value: &on}}})
	for id, want := range map[string]bool{org: true, "": false, "0f0e0d0c-0000-4000-8000-000000000002": false} {
		if m := s.manifestAgents(state.Account{ID: "acct", Plan: api.PlanPro}, id); !m.declared || m.teams != want {
			t.Errorf("organization %q: %+v, want teams %v", id, m, want)
		}
	}
}

// adr: 20261223120000 §1 — a source deploy reads each prompt from the
// archive, relative to the manifest, and refuses a missing or linked one.
func TestLoadSourceRefManifestAgents(t *testing.T) {
	for _, tc := range []struct {
		name, root string
		files      map[string]string
		link       bool
		off        bool
		want       string // empty: loaded
	}{
		{name: "at the root", files: map[string]string{"gregale.yaml": sourceAgentsYAML, "agents/triage.md": "Triage"}},
		{name: "beside a service's manifest", root: "web", files: map[string]string{
			"web/gregale.yaml": sourceAgentsYAML, "web/agents/triage.md": "Triage", "agents/triage.md": "wrong"}},
		{name: "missing", files: map[string]string{"gregale.yaml": sourceAgentsYAML}, want: "not a file"},
		{name: "a link", files: map[string]string{"gregale.yaml": sourceAgentsYAML}, link: true, want: "regular file"},
		{name: "flag off", files: map[string]string{"gregale.yaml": sourceAgentsYAML, "agents/triage.md": "Triage"}, off: true, want: `unknown key "agents"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archive := agentSourceArchive(t, tc.files, tc.link)
			m, problem := loadSourceRefManifest(archive, state.App{Slug: "shop", Type: state.AppTypeApp, RootDir: tc.root}, api.PlanPro, manifestAgents{steps: true, declared: !tc.off})
			if tc.want == "" {
				if problem != nil || m.Agents[0].PromptText != "Triage" {
					t.Fatalf("manifest %+v, problem %+v", m, problem)
				}
				return
			}
			if problem == nil || problem.Code != CodeAppManifestInvalid || !strings.Contains(problem.Detail, tc.want) {
				t.Fatalf("problem %+v, want %q", problem, tc.want)
			}
		})
	}
}

// adr: 20261226200000 §3 — an agent in code is found with the package it
// belongs to, and only for an account that has the capability.
func TestLoadSourceRefManifestAgentCode(t *testing.T) {
	files := map[string]string{"web/gregale.yaml": "agents:\n  - { name: support, code: agents/support.ts }\n", "web/agents/support.ts": "x",
		"web/package.json": "{}", "web/package-lock.json": "{}"}
	load := func(code bool) (*gregalemanifest.Manifest, *api.Problem) {
		return loadSourceRefManifest(agentSourceArchive(t, files, false), state.App{Slug: "shop", Type: state.AppTypeApp, RootDir: "web"}, api.PlanPro,
			manifestAgents{steps: true, declared: true, code: code})
	}
	m, problem := load(true)
	if problem != nil {
		t.Fatal(problem)
	}
	if got := m.Agents[0].CodeSource; got.Dir != "web" || got.File != "agents/support.ts" || got.Digest == "" || m.AgentSource.Archive == "" {
		t.Fatalf("code %+v, source %+v", got, m.AgentSource)
	}
	if _, problem = load(false); problem == nil || !strings.Contains(problem.Detail, `unknown key "code"`) {
		t.Fatalf("without the capability: %+v", problem)
	}
	delete(files, "web/package-lock.json")
	if _, problem = load(true); problem == nil || !strings.Contains(problem.Detail, "no lockfile") {
		t.Fatalf("without a lockfile: %+v", problem)
	}
}

func agentSourceArchive(t *testing.T, files map[string]string, link bool) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "source.tar.gz")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for path, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if link {
		if err := tw.WriteHeader(&tar.Header{Name: "agents/triage.md", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, closer := range []func() error{tw.Close, gz.Close, f.Close} {
		if err := closer(); err != nil {
			t.Fatal(err)
		}
	}
	return name
}

// adr: 20261223120000 §2 — a push and a pull request preview both pin the
// agents of their source; a refusal reaches the commit, and an outage is
// retried.
func TestEnqueueBuildPinsAgents(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    githubdpb.EnqueueBuildEventKind
		problem *api.Problem
		want    codes.Code
	}{
		{"push", githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH, nil, codes.OK},
		{"preview", githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST, nil, codes.OK},
		{"refused", githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH, api.NewProblem(409, api.CodeAgentManaged, "x", "managed by app docs"), codes.InvalidArgument},
		{"outage", githubdpb.EnqueueBuildEventKind_EVENT_KIND_PUSH, api.ErrCapacity("down"), codes.Unavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &bridgeStubStore{app: state.App{ID: "app-1", AccountID: "acct-1", Status: state.AppActive},
				account: state.Account{ID: "acct-1", Plan: api.PlanPro}}
			bridge := newBridge(t, store, &bridgeStubNotifier{})
			bridge.agentsAsCode = func(_ state.Account, orgID string) (bool, bool, bool) { return true, true, orgID == "" }
			bridge.deploymentAgents = func(_ context.Context, acct state.Account, app state.App, _ string, m *gregalemanifest.Manifest) (agentPins, *api.Problem) {
				if acct.ID != "acct-1" || acct.Plan != api.PlanPro || app.ID != "app-1" || m.Agents[0].PromptText != "Triage" || len(m.Teams) != 1 {
					t.Errorf("pinned for account %+v, app %s", acct, app.ID)
				}
				return agentPins{versions: json.RawMessage(`{"triage":3}`), teams: json.RawMessage(`{"notes":2}`)}, tc.problem
			}
			path, _ := stageFixtureFile(t, bridge.stagingRoot, "acct-1/app-1/abc123", []byte("x"))
			size := writeBridgeSourceArchive(t, path, map[string]string{"index.js": "x", "gregale.yaml": sourceAgentsYAML + sourceTeamsYAML, "agents/triage.md": "Triage", "teams/sort.md": "Sort"})
			req := &githubdpb.EnqueueBuildRequest{AccountId: "acct-1", AppId: "app-1", CommitSha: "abc123", SourcePath: path,
				SourceUrl: "https://codeload.example.com/repo/tar.gz/abc123", SourceBytes: size, Branch: "main", Pusher: "octocat", EventKind: tc.kind}
			if tc.kind == githubdpb.EnqueueBuildEventKind_EVENT_KIND_PULL_REQUEST {
				req.PullRequestNumber = 7
			}
			_, err := bridge.EnqueueBuild(t.Context(), req)
			if status.Code(err) != tc.want {
				t.Fatalf("EnqueueBuild: %v, want %s", err, tc.want)
			}
			if tc.want == codes.OK && (string(store.createDeploymentReturned.AgentVersions) != `{"triage":3}` || string(store.createDeploymentReturned.AgentTeams) != `{"notes":2}`) {
				t.Fatalf("pins %s %s", store.createDeploymentReturned.AgentVersions, store.createDeploymentReturned.AgentTeams)
			}
		})
	}
}
