package journeys

// adr: 20261209094558 amendment 2 — checkpoints and named volumes are each
// behind an account flag (sandbox-checkpoints, sandbox-named-volumes) and
// apid's FAAS_SANDBOX_* switch. The account's capability view says which
// are released, and the API and CLI agree with it: a released one serves
// its routes and commands, and a hidden one refuses them, including a
// session create that names a checkpoint or a volume.

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"
)

const (
	sandboxCheckpointsCapability  = "sandbox-checkpoints"
	sandboxNamedVolumesCapability = "sandbox-named-volumes"
)

// storageHidden reports whether the account's capability view
// (`gregale feature list`) hides capability.
func (j *sandboxJourney) storageHidden(t *testing.T, capability string) bool {
	t.Helper()
	view := object(t, j.tg.ok(t, time.Minute, "feature", "list").stdout)
	hidden, _ := field(view, "hidden_capabilities").([]any)
	return slices.Contains(hidden, any(capability))
}

// skipStorageHidden skips a step whose capability is not released to the
// account: its routes answer 404 then, which the step would read as a bug.
func (j *sandboxJourney) skipStorageHidden(t *testing.T, capabilities ...string) {
	t.Helper()
	for _, c := range capabilities {
		if j.storageHidden(t, c) {
			t.Skipf("capability %s is not released to this account (`gregale feature list` lists it hidden)", c)
		}
	}
}

// storageGating checks that the API and the CLI follow the capability view
// for checkpoints and named volumes, whichever way each is set.
func (j *sandboxJourney) storageGating(t *testing.T) {
	missing := j.label + "-absent"
	for _, tc := range []struct {
		capability string
		list       string
		cli        []string
		create     map[string]any
		// notFound is the create's refusal while released, when known: the
		// named checkpoint does not exist.
		notFound string
	}{
		{
			capability: sandboxCheckpointsCapability,
			list:       "/v1/sandbox-checkpoints",
			cli:        []string{"sandbox", "checkpoint", "list", "--json"},
			create:     map[string]any{"checkpoint": missing},
			notFound:   "sandbox_checkpoint_not_found",
		},
		{
			capability: sandboxNamedVolumesCapability,
			list:       "/v1/sandbox-volumes",
			cli:        []string{"sandbox", "volume", "list", "--json"},
			create:     map[string]any{"preset": "codex", "labels": map[string]string{"e2ej": j.label}, "volumes": []map[string]any{{"volume": missing, "mount_path": "/data"}}},
			// The volume is resolved as the session is admitted; any
			// refusal but sandbox_unsupported shows the gate let it by.
		},
	} {
		t.Run(tc.capability, func(t *testing.T) {
			hidden := j.storageHidden(t, tc.capability)
			t.Logf("%s hidden for this account: %t", tc.capability, hidden)

			list := j.tg.apiCall(http.MethodGet, tc.list, nil, j.key)
			if list.err != nil {
				t.Fatalf("GET %s: %v", tc.list, list.err)
			}
			cli := j.tg.run(t, 2*time.Minute, tc.cli...)
			create := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", tc.create, j.key)
			if create.err != nil {
				t.Fatalf("create: %v", create.err)
			}
			if create.status/100 == 2 {
				// Never meant to start: close it before failing.
				var v sandboxView
				if json.Unmarshal(create.body, &v) == nil && v.ID != "" {
					j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+v.ID, nil, j.key)
				}
				t.Fatalf("a create naming a missing %s started a session: %s", tc.capability, tail(string(create.body), 300))
			}
			code := problemCode(create.body)

			if hidden {
				if list.status != http.StatusNotFound && problemCode(list.body) != "sandbox_unsupported" {
					t.Errorf("hidden, GET %s = %d %s; want 404 or sandbox_unsupported", tc.list, list.status, tail(string(list.body), 200))
				}
				if cli.exit == 0 {
					t.Errorf("hidden, `gregale %v` succeeded: %s", tc.cli, tail(string(cli.stdout), 200))
				}
				if code != "sandbox_unsupported" {
					t.Errorf("hidden, a create naming one = %d %s; want sandbox_unsupported", create.status, tail(string(create.body), 200))
				}
				return
			}
			if list.status != http.StatusOK {
				t.Errorf("released, GET %s = %d %s", tc.list, list.status, j.tg.redact(tail(string(list.body), 200)))
			}
			if cli.exit != 0 {
				t.Errorf("released, `gregale %v` exit %d: %s", tc.cli, cli.exit, j.tg.redact(tail(string(cli.stderr), 300)))
			}
			if create.status/100 != 4 || code == "sandbox_unsupported" || tc.notFound != "" && code != tc.notFound {
				t.Errorf("released, a create naming a missing one = %d %s; want a refusal other than sandbox_unsupported (%s)", create.status, tail(string(create.body), 200), tc.notFound)
			}
		})
	}
}
