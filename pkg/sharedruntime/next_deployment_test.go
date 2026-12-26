package sharedruntime

import (
	"encoding/json"
	"errors"
	"testing"
)

// adr: 20261225160000
func TestStampNextDeploymentID(t *testing.T) {
	const id = "0b6f0a0e-3f0e-4c39-9f0e-0a7c5c1f7a11"
	plan := nextPlan(t, "npm run build")
	stamped, err := StampNextDeploymentID(plan, []byte(nextPkg), id)
	if err != nil {
		t.Fatal(err)
	}
	build := buildStep(t, stamped)["variables"].(map[string]any)
	if build[NextDeploymentIDEnv] != id || build["NEXT_TELEMETRY_DISABLED"] != "1" {
		t.Fatalf("build variables = %v", build)
	}
	var out map[string]any
	if err := json.Unmarshal(stamped, &out); err != nil {
		t.Fatal(err)
	}
	if got := out["deploy"].(map[string]any)["variables"].(map[string]any)[NextDeploymentIDEnv]; got != id {
		t.Fatalf("deploy variable = %v", got)
	}
	for _, pkg := range []string{`{"dependencies":{"next":"latest"}}`, `{"dependencies":{"next":"catalog:"}}`, `{"devDependencies":{"next":"^15.1.0"}}`} {
		if _, err := StampNextDeploymentID(plan, []byte(pkg), id); err != nil {
			t.Errorf("%s: %v", pkg, err)
		}
	}
	for name, tc := range map[string]struct {
		plan []byte
		pkg  string
		id   string
	}{
		"already set": {stamped, nextPkg, id},
		"no id":       {plan, nextPkg, ""},
		"no next":     {plan, `{"dependencies":{"express":"^5.0.0"}}`, id},
		"next 13":     {plan, `{"dependencies":{"next":"^13.5.0"}}`, id},
		"bad package": {plan, `{`, id},
	} {
		if _, err := StampNextDeploymentID(tc.plan, []byte(tc.pkg), tc.id); !errors.Is(err, ErrNotNextBuild) {
			t.Errorf("%s: err = %v, want ErrNotNextBuild", name, err)
		}
	}
}
