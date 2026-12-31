// adr: 20261209094558 §1.4 — a session from a checkpoint is the
// checkpoint's: create refuses any other field instead of dropping it; a
// checkpoint of a session linked to an app starts only for a caller who may
// read the app, and only such a caller deletes it; a persistent start stays within the plan's persistent shape.
package sandboxes_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// checkpointStore serves one checkpoint and records the start it admits.
type checkpointStore struct {
	*fakeStore
	k       agentstore.SandboxCheckpoint
	started *agentstore.SandboxCheckpointStart
	deleted bool
}

func (c *checkpointStore) CreateSandboxCheckpoint(context.Context, agentstore.SandboxCheckpointCreate) (agentstore.SandboxCheckpoint, error) {
	return c.k, nil
}

func (c *checkpointStore) SandboxCheckpoint(context.Context, string, string) (agentstore.SandboxCheckpoint, error) {
	return c.k, nil
}

func (c *checkpointStore) SandboxCheckpoints(context.Context, string) ([]agentstore.SandboxCheckpoint, error) {
	return []agentstore.SandboxCheckpoint{c.k}, nil
}

func (c *checkpointStore) DeleteSandboxCheckpoint(context.Context, string, string) error {
	c.deleted = true
	return nil
}

func (c *checkpointStore) StartSandboxCheckpoint(_ context.Context, a agentstore.SandboxCheckpointStart) ([]agentstore.Sandbox, error) {
	c.started = &a
	for i := range a.Count {
		if n := api.SandboxNumberedName(a.Name, i, a.Count); n != "" && c.named(account, n) >= 0 {
			return nil, &agentstore.SandboxNameTakenError{Name: n}
		}
	}
	out := make([]agentstore.Sandbox, a.Count)
	for i := range out {
		out[i] = agentstore.Sandbox{ID: "00000000-0000-4000-8000-00000000000" + string(rune('a'+i)), AccountID: account,
			Kind: a.Kind, State: agentstore.SandboxQueued, CheckpointID: c.k.ID, TenantID: c.k.TenantID, Name: api.SandboxNumberedName(a.Name, i, a.Count)}
		c.sessions = append(c.sessions, out[i])
	}
	return out, nil
}

func checkpointFixture(t *testing.T, k agentstore.SandboxCheckpoint) (*fixture, *checkpointStore) {
	t.Helper()
	f := newFixture(t)
	cs := &checkpointStore{fakeStore: f.store, k: k}
	f.h.Store, f.h.Persistent, f.h.Checkpoints = cs, true, true
	return f, cs
}

func readyCheckpoint() agentstore.SandboxCheckpoint {
	return agentstore.SandboxCheckpoint{ID: "00000000-0000-4000-8000-0000000000c1", AccountID: account, Name: "warm",
		State: agentstore.SandboxCheckpointReady, Kind: api.SandboxKindEphemeral, Preset: "codex", RAMMB: 1024,
		NetworkMode: "registries"}
}

func TestCreateFromCheckpointRefusesOtherFields(t *testing.T) {
	f, cs := checkpointFixture(t, readyCheckpoint())
	for name, body := range map[string]string{
		"ports":  `{"checkpoint":"warm","ports":[{"port":3000}]}`,
		"docker": `{"checkpoint":"warm","docker":true}`,
		"preset": `{"checkpoint":"warm","preset":"codex"}`,
	} {
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusBadRequest ||
			p.Code != api.CodeValidation {
			t.Errorf("%s = %d %+v", name, code, p)
		}
	}
	if cs.started != nil {
		t.Fatalf("a refused create started %+v", cs.started)
	}
	if _, code := f.create(t, pro(), `{"checkpoint":"warm","labels":{"run":"1"},"idle_timeout_s":120}`); code != http.StatusCreated {
		t.Fatalf("the accepted fields = %d", code)
	}
	// Empty lists and objects an SDK always sends are not fields set.
	if _, code := f.create(t, pro(), `{"checkpoint":"warm","volumes":[],"ports":[],"network":{}}`); code != http.StatusCreated {
		t.Fatalf("empty collections = %d", code)
	}
}

func TestCheckpointOfLinkedAppNeedsAppRead(t *testing.T) {
	k := readyCheckpoint()
	k.RequiresAppRead = true
	f, cs := checkpointFixture(t, k)
	var p api.Problem
	if code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "/v1/sandbox-checkpoints/warm/start", `{"count":2}`, "warm", &p); code != http.StatusForbidden ||
		p.Code != api.CodeForbidden {
		t.Fatalf("start without app read = %d %+v", code, p)
	}
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"checkpoint":"warm"}`, "", &p); code != http.StatusForbidden {
		t.Fatalf("create without app read = %d %+v", code, p)
	}
	if cs.started != nil {
		t.Fatalf("a refused start started %+v", cs.started)
	}
	if code := f.call(t, f.h.DeleteCheckpoint, pro(), http.MethodDelete, "/v1/sandbox-checkpoints/warm", "", "warm", &p); code != http.StatusForbidden || cs.deleted {
		t.Fatalf("delete without app read = %d deleted=%v", code, cs.deleted)
	}
}

func TestPersistentCheckpointStartWithinPlan(t *testing.T) {
	k := readyCheckpoint()
	k.Kind, k.VolumeGB = api.SandboxKindPersistent, api.SandboxVolumeMaxGB[api.PlanPro.PlanIndex()]+1
	f, cs := checkpointFixture(t, k)
	var p api.Problem
	if code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "/v1/sandbox-checkpoints/warm/start", `{"kind":"persistent"}`, "warm", &p); code != http.StatusForbidden ||
		p.Code != api.CodeAgentLimit {
		t.Fatalf("persistent start above SandboxVolumeMaxGB = %d %+v", code, p)
	}
	k.Docker, k.VolumeGB = true, 10
	cs.k = k
	if code := f.call(t, f.h.StartCheckpoint, pro(), http.MethodPost, "/v1/sandbox-checkpoints/warm/start", `{"kind":"persistent"}`, "warm", &p); code != http.StatusUnprocessableEntity ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("Docker checkpoint with Docker off = %d %+v", code, p)
	}
	if cs.started != nil {
		t.Fatalf("a refused start started %+v", cs.started)
	}
}

// ADR-20261209094558: with apid's switches on, a create from a checkpoint
// or with named volumes still needs the account's sandbox-checkpoints or
// sandbox-named-volumes flag, since POST /v1/sandboxes belongs to agents.
func TestCreateNeedsTheAccountsCheckpointAndVolumeFlags(t *testing.T) {
	f, cs := checkpointFixture(t, readyCheckpoint())
	f.h.NamedVolumes = true
	on := map[string]bool{}
	f.h.CapabilityOn = func(_ *http.Request, _ state.Account, capability string) bool { return on[capability] }
	for _, body := range []string{
		`{"checkpoint":"warm"}`,
		`{"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"}]}`,
	} {
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code < 400 ||
			p.Code != api.CodeSandboxUnsupported {
			t.Errorf("%s with the flags off = %d %+v", body, code, p)
		}
	}
	if cs.started != nil {
		t.Fatalf("a refused create started %+v", cs.started)
	}
	on["sandbox-checkpoints"], on["sandbox-named-volumes"] = true, true
	if _, code := f.create(t, pro(), `{"checkpoint":"warm"}`); code != http.StatusCreated {
		t.Fatalf("from a checkpoint with the flag on = %d", code)
	}
	if _, code := f.create(t, pro(), `{"preset":"codex","volumes":[{"volume":"data","mount_path":"/data"}]}`); code != http.StatusCreated {
		t.Fatalf("with a volume and the flag on = %d", code)
	}
}
