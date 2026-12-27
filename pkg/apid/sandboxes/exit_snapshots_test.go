// adr: 20261227155200 §1, §5 — snapshot_on_exit waits for the operator's
// switch, the account's checkpoints and a plan with them, is for ephemeral
// sessions without volumes or an identity, and the session's view says how it
// went.
package sandboxes_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestCreateWithExitSnapshot(t *testing.T) {
	const ask = `{"preset":"codex","snapshot_on_exit":true}`
	free := pro()
	free.Plan = api.PlanFree
	for _, tc := range []struct {
		name, body string
		off        bool
		noFlag     bool
		acct       state.Account
		status     int
		code       string
	}{
		{name: "on", body: ask, acct: pro(), status: http.StatusCreated},
		{name: "from a checkpoint", body: `{"checkpoint":"warm","snapshot_on_exit":true}`, acct: pro(), status: http.StatusCreated},
		{name: "the switch off", body: ask, off: true, acct: pro(), status: http.StatusUnprocessableEntity, code: api.CodeSandboxUnsupported},
		{name: "the account without checkpoints", body: ask, noFlag: true, acct: pro(), status: http.StatusUnprocessableEntity, code: api.CodeSandboxUnsupported},
		{name: "a plan without checkpoints", body: ask, acct: free, status: http.StatusForbidden, code: api.CodeAgentLimit},
		{name: "persistent", body: `{"preset":"codex","kind":"persistent","snapshot_on_exit":true}`, acct: pro(), status: http.StatusBadRequest, code: api.CodeValidation},
		{name: "named volumes", body: `{"preset":"codex","snapshot_on_exit":true,"volumes":[{"volume":"data","mount_path":"/data"}]}`, acct: pro(),
			status: http.StatusBadRequest, code: api.CodeValidation},
		{name: "a persistent start", body: `{"checkpoint":"warm","kind":"persistent","snapshot_on_exit":true}`, acct: pro(),
			status: http.StatusBadRequest, code: api.CodeValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, cs := checkpointFixture(t, readyCheckpoint())
			f.h.ExitSnapshots, f.h.NamedVolumes = !tc.off, true
			f.h.CapabilityOn = func(_ state.Account, capability string) bool {
				return capability != "sandbox-checkpoints" || !tc.noFlag
			}
			var got struct {
				api.Sandbox
				Code string `json:"code"`
			}
			if code := f.call(t, f.h.Create, tc.acct, http.MethodPost, "/v1/sandboxes", tc.body, "", &got); code != tc.status || got.Code != tc.code {
				t.Fatalf("create = %d %+v", code, got)
			}
			if tc.status != http.StatusCreated {
				return
			}
			if cs.started != nil {
				if !cs.started.ExitSnapshot {
					t.Fatalf("started %+v", cs.started)
				}
				return
			}
			if !f.store.admitted.ExitSnapshot || got.ExitSnapshot == nil || got.ExitSnapshot.State != api.SandboxExitSnapshotPending {
				t.Fatalf("admitted %+v, view %+v", f.store.admitted, got.ExitSnapshot)
			}
		})
	}
}

func TestExitSnapshotView(t *testing.T) {
	f, _ := checkpointFixture(t, readyCheckpoint())
	f.h.ExitSnapshots = true
	sb, code := f.create(t, pro(), `{"preset":"codex","snapshot_on_exit":true}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	for _, tc := range []struct {
		name             string
		state            string
		checkpoint, fail string
		want, wantCode   string
	}{
		{"running", agentstore.SandboxReady, "", "", api.SandboxExitSnapshotPending, ""},
		{"saved", agentstore.SandboxClosed, "00000000-0000-4000-8000-0000000000c1", "", api.SandboxExitSnapshotSaved, ""},
		{"over the cap", agentstore.SandboxExpired, "", api.SandboxExitSnapshotCheckpointLimit, api.SandboxExitSnapshotFailed, api.SandboxExitSnapshotCheckpointLimit},
		{"its VM lost", agentstore.SandboxFailed, "", "", api.SandboxExitSnapshotFailed, api.SandboxExitSnapshotNotCaptured},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &f.store.sessions[0]
			s.State, s.ExitSnapshot, s.ExitCheckpointID, s.ExitSnapshotError = tc.state, true, tc.checkpoint, tc.fail
			var got api.Sandbox
			if code := f.call(t, f.h.Get, pro(), http.MethodGet, "", "", sb.ID, &got); code != http.StatusOK || got.ExitSnapshot == nil {
				t.Fatalf("get = %d %+v", code, got.ExitSnapshot)
			}
			e := got.ExitSnapshot
			if e.State != tc.want || e.CheckpointID != tc.checkpoint || (e.Error != nil) != (tc.wantCode != "") {
				t.Fatalf("view = %+v", e)
			}
			if e.Error != nil && (e.Error.Code != tc.wantCode || e.Error.Message == "") {
				t.Fatalf("error = %+v", e.Error)
			}
		})
	}
}
