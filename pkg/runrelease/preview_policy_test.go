package runrelease

import (
	"strings"
	"testing"
)

// adr: 171
// ADR-171 amendment 1: the code-runs preview may rely on reviewed nested-KVM
// functional evidence, named in the plan and recorded in the result. Only the
// bare-metal facts are relaxed; the target host must still be bare metal.
func TestReleasePreviewVirtualizedEvidencePolicy(t *testing.T) {
	virtualized := func(t *testing.T) *fixture {
		t.Helper()
		f := newFixture(t)
		f.in.Plan.EvidencePolicy = EvidencePolicyPreviewVirtualized
		f.evidence["bare_metal_host"] = false
		f.evidence["p0_3_complete"] = false
		f.evidence["runtime_release_eligibility"] = false
		f.evidence["host"] = map[string]any{"architecture": "x86_64", "virtualization": "amazon", "kvm": true}
		f.saveEvidence(t)
		return f
	}
	t.Run("accepted_and_recorded", func(t *testing.T) {
		r := Evaluate(t.Context(), "preflight", virtualized(t).in)
		if !r.Passed {
			t.Fatalf("preview evidence refused: %+v", r.Checks)
		}
		recorded := false
		for _, c := range r.Checks {
			if c.Name == "evidence_policy" && c.Passed && strings.Contains(c.Detail, "PREVIEW EXCEPTION") {
				recorded = true
			}
		}
		if !recorded {
			t.Fatal("result does not record the preview exception")
		}
	})
	t.Run("native_policy_still_refuses_it", func(t *testing.T) {
		f := virtualized(t)
		f.in.Plan.EvidencePolicy = ""
		if !failed(Evaluate(t.Context(), "preflight", f.in), "native_acceptance") {
			t.Fatal("virtualized evidence enabled production without the preview policy")
		}
	})
	t.Run("target_host_must_be_bare_metal", func(t *testing.T) {
		f := virtualized(t)
		f.in.Host.Virtualization = "amazon"
		if !failed(Evaluate(t.Context(), "preflight", f.in), "host") {
			t.Fatal("preview policy relaxed the target host")
		}
	})
	for name, mutate := range map[string]func(map[string]any){
		"functional_failure": func(e map[string]any) { e["functional_pass"] = false },
		"no_kvm":             func(e map[string]any) { e["host"].(map[string]any)["kvm"] = false },
		"unknown_host":       func(e map[string]any) { e["host"].(map[string]any)["virtualization"] = "" },
		"foreign_vmmd":       func(e map[string]any) { e["release_artifact_sha256"].(map[string]any)["vmmd"] = strings.Repeat("0", 64) },
		"missing_scenario": func(e map[string]any) {
			e["checks"].(map[string]any)["template-clones"].(map[string]any)["passed_tests"] = []any{}
		},
		"leak": func(e map[string]any) { e["process_exits"].(map[string]any)["leakcheck_after"] = 1 },
	} {
		t.Run("still_requires/"+name, func(t *testing.T) {
			f := virtualized(t)
			mutate(f.evidence)
			f.saveEvidence(t)
			if !failed(Evaluate(t.Context(), "preflight", f.in), "native_acceptance") {
				t.Fatal("preview policy accepted incomplete evidence")
			}
		})
	}
	t.Run("unknown_policy", func(t *testing.T) {
		f := newFixture(t)
		f.in.Plan.EvidencePolicy = "anything-goes"
		if r := Evaluate(t.Context(), "preflight", f.in); r.Passed || !failed(r, "plan") {
			t.Fatal("unknown evidence policy accepted")
		}
	})
}
