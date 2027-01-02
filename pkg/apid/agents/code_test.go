// adr: 20261226200000
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const codeYAML = "agents:\n  - { name: support, code: agents/support.ts }\n"

var codeDigest = strings.Repeat("c", 64)

type fakeCodeStore struct {
	fakeImageStore
	waiting  []agentstore.CodeVersion
	defined  []agentstore.DeployedAgent
	refused  []string
	defineBy error
}

func (f *fakeCodeStore) CodeVersionsToDefine(context.Context, int) ([]agentstore.CodeVersion, error) {
	return f.waiting, nil
}

func (f *fakeCodeStore) DefineCodeVersion(_ context.Context, _ agentstore.CodeVersion, d agentstore.DeployedAgent) error {
	if f.defineBy == nil {
		f.defined = append(f.defined, d)
	}
	return f.defineBy
}

func (f *fakeCodeStore) RefuseCodeVersion(_ context.Context, _ agentstore.CodeVersion, reason string) error {
	f.refused = append(f.refused, reason)
	return nil
}

func codeManifest(t *testing.T) *gregalemanifest.Manifest {
	t.Helper()
	m, err := gregalemanifest.ParseBytes([]byte(codeYAML))
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ResolveAgentCode(map[string]agentimage.Code{"agents/support.ts": {Dir: ".", File: "agents/support.ts", Digest: codeDigest}}); err != nil {
		t.Fatal(err)
	}
	if err := m.ValidateForPlan(api.PlanPro); err != nil {
		t.Fatalf("resolved manifest: %v", err)
	}
	return m
}

func TestResolveDeploymentPinsCode(t *testing.T) {
	store := &fakeStore{}
	_, prob := newHandler(store).ResolveDeployment(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro},
		agentstore.DeployTarget{AppID: "app", Scope: "default"}, codeManifest(t))
	if prob != nil {
		t.Fatal(prob)
	}
	got := store.declared[0].Spec
	if got.Code == nil || got.Code.File != "agents/support.ts" || got.Harness.Image != agentimage.Ref(codeDigest) || got.PromptTemplate != agentcode.PromptTemplate {
		t.Fatalf("spec %+v", got)
	}
}

// The same settings in code and in yaml give equal versions, apart from what
// runs the agent.
func TestDefineCodeVersions(t *testing.T) {
	definition := `{"version":1,"model":{"provider":"openai","model":"gpt-5","integration":"main"},"agent_tools":[],
		"timeout":"5m","budget_usd":"0.50","tools":{"web_fetch":"approve","gregale_browse":"allow"},"tool_calls":40,
		"deliver":[{"type":"bucket","bucket":"reports"},{"type":"github_comment","field":"comment"}]}`
	yaml := &fakeStore{}
	inYAML := strings.Replace(agentsYAML, "    sensitive: [web_fetch]\n", "", 1)
	if _, prob := newHandler(yaml).ResolveDeployment(context.Background(), state.Account{Plan: api.PlanPro}, agentstore.DeployTarget{AppID: "app"},
		manifestWithPrompt(t, inYAML)); prob != nil {
		t.Fatal(prob)
	}
	version := agentstore.CodeVersion{Agent: "support", Image: agentimage.Ref(codeDigest), Code: agentstore.AgentCode{File: "agents/support.ts", AppID: "app"}}
	run := func(definition string, store *fakeCodeStore, app state.App) {
		t.Helper()
		version.Definition = definition
		store.waiting = []agentstore.CodeVersion{version}
		h := newHandler(&store.fakeStore)
		h.Store = store
		h.Account = func(context.Context, string) (state.Account, error) {
			return state.Account{ID: "acct", Plan: api.PlanPro}, nil
		}
		h.App = func(context.Context, string) (state.App, error) { return app, nil }
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // one pass
		h.RunCodeVersions(ctx)
	}
	store := &fakeCodeStore{}
	run(definition, store, state.App{})
	if len(store.defined) != 1 || len(store.refused) != 0 {
		t.Fatalf("defined %+v, refused %v", store.defined, store.refused)
	}
	got, want := store.defined[0].Spec, yaml.declared[0].Spec
	got.Harness, got.PromptTemplate = want.Harness, want.PromptTemplate
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(want)
	if string(a) != string(b) {
		t.Fatalf("in code %s\nin yaml %s", a, b)
	}

	// The agent's own tools go into the policy, beside other tools or alone.
	const model = `{"version":1,"model":{"provider":"openai","model":"m"}`
	for _, more := range []string{`,"tools":{"web_fetch":"allow"}`, `,"taint_mode":"deny"`} {
		store := &fakeCodeStore{}
		run(model+more+`,"agent_tools":[{"name":"refund","description":"d","requires_approval":true}]}`, store, state.App{})
		if len(store.defined) != 1 {
			t.Fatalf("%s: refused %v", more, store.refused)
		}
		p := store.defined[0].Spec.CapabilityPolicy
		if p.Mode("refund") != api.AgentCapabilityApprove {
			t.Fatalf("%s: policy %+v", more, p)
		}
		if strings.Contains(more, "web_fetch") != p.Allows("web_fetch") || strings.Contains(more, "deny") != (p.TaintMode == api.AgentCapabilityDeny) {
			t.Fatalf("%s: policy %+v", more, p)
		}
	}

	for name, tc := range map[string]struct {
		definition string
		err        error
		app        state.App
		refused    string
		left       bool
	}{
		"unknown setting":   {definition: model + `,"tols":{}}`, refused: "tols"},
		"over the plan":     {definition: model + `,"ram_mb":1048576}`, refused: "ram_mb"},
		"tenant triggers":   {definition: model + `,"triggers":[{"schedule":"0 9 * * *"}]}`, app: state.App{PlatformTenantRequired: true}, refused: "platform tenant"},
		"no integration":    {definition: model + `}`, err: &agentstore.ReferenceError{Agent: "support", Kind: "openai AI integration"}, refused: "no usable openai AI integration; add one"},
		"many integrations": {definition: model + `}`, err: &agentstore.ReferenceError{Agent: "support", Kind: "openai AI integration", Ambiguous: true}, refused: "name the one to use"},
		"an outage":         {definition: model + `}`, err: errors.New("connection reset"), left: true},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeCodeStore{defineBy: tc.err}
			run(tc.definition, store, tc.app)
			if tc.left {
				if len(store.refused) != 0 {
					t.Fatalf("refused %v", store.refused)
				}
				return
			}
			if len(store.refused) != 1 || !strings.Contains(store.refused[0], tc.refused) || !strings.Contains(store.refused[0], "support") && tc.refused != "platform tenant" {
				t.Fatalf("refused %v, want %q", store.refused, tc.refused)
			}
		})
	}
}

// The recipe replaces the package's own Dockerfile, and a full pool makes room.
func TestBuildSourceImagesOfCode(t *testing.T) {
	store := &fakeCodeStore{fakeImageStore: fakeImageStore{images: map[string]agentstore.Image{}, evictable: 1}}
	apps := &buildApps{full: true}
	h := apps.handler(t, &store.fakeImageStore)
	folder := agentPackage(t)
	h.ImageBuilds.Narrow = func(_, _, path string) error {
		raw, err := os.ReadFile(folder)
		if err != nil {
			return err
		}
		return errors.Join(agentimage.ErrNoDockerfile, os.WriteFile(path, raw, 0o600))
	}
	f, err := os.Open(folder) //nolint:forbidigo // the test wrote it.
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	codes, err := agentimage.Codes(f, ".", []string{"agent.ts"})
	if err != nil {
		t.Fatal(err)
	}
	m := &gregalemanifest.Manifest{Agents: []gregalemanifest.AgentConfig{{Name: "support", Code: "agent.ts", CodeSource: codes["agent.ts"]}}}
	if prob := h.BuildSourceImages(context.Background(), state.Account{ID: "acct", Plan: api.PlanPro}, m); prob != nil {
		t.Fatal(prob)
	}
	if len(apps.built) != 1 || store.evicted != 1 || store.images[codes["agent.ts"].Digest].State != agentstore.ImageBuilding {
		t.Fatalf("built %v, evicted %d, images %+v", apps.built, store.evicted, store.images)
	}
}
