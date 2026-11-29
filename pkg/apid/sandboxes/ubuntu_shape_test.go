package sandboxes_test

// adr: 20261128180407 — preset ubuntu boots the platform's Ubuntu image as an
// image session, sandbox_unsupported until the operator names the image; the
// operator's ephemeral shape raises ephemeral RAM and vCPU caps, and while it
// is disabled admission is exactly as before.

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCreateUbuntu(t *testing.T) {
	f := newFixture(t)
	var ensured []api.SandboxImageSource
	f.h.EnsureImage = func(_ context.Context, _ state.Account, src api.SandboxImageSource) (string, string, *api.Problem) {
		ensured = append(ensured, src)
		return "11111111-1111-1111-1111-111111111111", src.Image, nil
	}
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"ubuntu"}`, "", &p); code != http.StatusUnprocessableEntity ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("without the image = %d %+v", code, p)
	}

	const image = "ghcr.io/onebox-faas/sandbox-ubuntu@sha256:" + "cd0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
	f.h.UbuntuImage = image
	sb, code := f.create(t, pro(), `{"preset":"ubuntu"}`)
	if code != http.StatusCreated || sb.Preset != api.SandboxPresetImage || sb.Image != image || sb.RAMMB != api.SandboxImageDefaultRAMMB {
		t.Fatalf("create = %d %+v", code, sb)
	}
	if len(ensured) != 1 || ensured[0].Image != image || ensured[0].Pull != "" || ensured[0].RegistryAuth != nil {
		t.Fatalf("ensured %+v", ensured)
	}
	for _, body := range []string{
		`{"preset":"ubuntu","image":"ghcr.io/acme/box"}`,
		`{"preset":"ubuntu","template":"mine"}`,
		`{"preset":"ubuntu","pull":"always"}`,
		`{"preset":"ubuntu","browser":true,"ram_mb":1024}`,
	} {
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p); code != http.StatusBadRequest {
			t.Fatalf("%s = %d %+v", body, code, p)
		}
	}
	if len(ensured) != 1 {
		t.Fatalf("a refused request cached an image: %+v", ensured)
	}
	// The code interpreter keeps its own image.
	f.h.CodeInterpreterImage = "ghcr.io/onebox-faas/sandbox-code-interpreter@sha256:" + "ab0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcd"
	if sb, code := f.create(t, pro(), `{"preset":"code-interpreter"}`); code != http.StatusCreated || sb.Image != f.h.CodeInterpreterImage {
		t.Fatalf("code interpreter = %d %+v", code, sb)
	}
}

func TestEphemeralShapeDisabledKeepsTodaysCaps(t *testing.T) {
	for _, shape := range []func(api.Plan) api.SandboxEphemeralShape{
		nil,
		// Overrides are ignored while the policy is disabled.
		api.SandboxEphemeralShapePolicy{Plans: map[api.Plan]api.SandboxEphemeralShapePlan{api.PlanPro: {RAMMB: 8192, VCPU: 4}}}.For,
	} {
		f := newFixture(t)
		f.h.EphemeralShape = shape
		max := api.AgentRunRAMMBMax[api.PlanPro.PlanIndex()]
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","vcpu":2}`, "", &p); code != http.StatusBadRequest {
			t.Fatalf("vcpu on an ephemeral session = %d %+v", code, p)
		}
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","ram_mb":4096}`, "", &p); code != http.StatusForbidden ||
			p.Code != api.CodeAgentLimit || !limitIs(p, max, 4096) {
			t.Fatalf("ram above AgentRunRAMMBMax = %d %+v", code, p)
		}
		if sb, code := f.create(t, pro(), `{"preset":"codex"}`); code != http.StatusCreated || sb.VCPU != 0 {
			t.Fatalf("default create = %d %+v", code, sb)
		}
	}
}

func TestEphemeralShapeEnabledRaisesCaps(t *testing.T) {
	f := newFixture(t)
	policy, err := api.ParseSandboxEphemeralShapePolicy([]byte(`{"enabled":true,"plans":{"pro":{"ram_mb":8192,"vcpu":4}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f.h.EphemeralShape = policy.For
	sb, code := f.create(t, pro(), `{"preset":"codex","ram_mb":8192,"vcpu":4}`)
	if code != http.StatusCreated || sb.RAMMB != 8192 || sb.VCPU != 4 || f.store.admitted.VCPU != 4 {
		t.Fatalf("create within the raised caps = %d %+v (admitted %+v)", code, sb, f.store.admitted)
	}
	var p api.Problem
	for body, want := range map[string][2]int{
		`{"preset":"codex","vcpu":5}`:      {4, 5},
		`{"preset":"codex","ram_mb":8704}`: {8192, 8704},
		`{"preset":"codex","volume_gb":1}`: {0, 0},
	} {
		code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", body, "", &p)
		if want[0] == 0 {
			if code != http.StatusBadRequest && code != http.StatusUnprocessableEntity {
				t.Fatalf("%s = %d %+v", body, code, p)
			}
			continue
		}
		if code != http.StatusForbidden || p.Code != api.CodeAgentLimit || !limitIs(p, want[0], want[1]) {
			t.Fatalf("%s = %d %+v", body, code, p)
		}
	}
	// A plan the policy leaves out keeps the agent-run caps, but may name vcpu.
	hobby := state.Account{ID: account, Plan: api.PlanHobby}
	if code := f.call(t, f.h.Create, hobby, http.MethodPost, "/v1/sandboxes", `{"preset":"codex","vcpu":2}`, "", &p); code != http.StatusForbidden ||
		!limitIs(p, api.AgentRunVCPUMax[api.PlanHobby.PlanIndex()], 2) {
		t.Fatalf("hobby vcpu 2 = %d %+v", code, p)
	}
	if sb, code := f.create(t, hobby, `{"preset":"codex","vcpu":1}`); code != http.StatusCreated || sb.VCPU != 1 {
		t.Fatalf("hobby vcpu 1 = %d %+v", code, sb)
	}
}

// An ephemeral session that names no vcpu gets the plan's default within the
// operator's cap, and the cap's limit error names the runtime config key.
func TestEphemeralShapeDefaultVCPUWithinCap(t *testing.T) {
	f := newFixture(t)
	policy, err := api.ParseSandboxEphemeralShapePolicy([]byte(`{"enabled":true,"plans":{"pro":{"ram_mb":4096,"vcpu":1}}}`))
	if err != nil {
		t.Fatal(err)
	}
	f.h.EphemeralShape = policy.For
	if sb, code := f.create(t, pro(), `{"preset":"codex"}`); code != http.StatusCreated || f.store.admitted.VCPU != 1 {
		t.Fatalf("default vcpu under a 1-vCPU cap = %d %+v (admitted %+v)", code, sb, f.store.admitted)
	}
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","vcpu":2}`, "", &p); code != http.StatusForbidden ||
		!limitIs(p, 1, 2) || !strings.Contains(p.Detail, "sandbox_ephemeral_shape.vcpu") {
		t.Fatalf("vcpu above the cap = %d %+v", code, p)
	}
}

func limitIs(p api.Problem, max, observed int) bool {
	return p.Limit != nil && *p.Limit == int64(max) && p.Observed != nil && *p.Observed == int64(observed)
}
