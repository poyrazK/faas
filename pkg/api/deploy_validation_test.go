package api

import (
	"net/http"
	"strings"
	"testing"
)

// adr: 678
func TestValidProjectImage(t *testing.T) {
	for _, tc := range []struct {
		ref  string
		want bool
	}{
		{"docker.io/library/nginx:1.27", true},
		{"registry.example.com:5000/team/app:release-1", true},
		{"ghcr.io/team/app@sha256:" + strings.Repeat("a", 64), true},
		{"nginx:latest", false},
		{"https://example.com/app:v1", false},
		{"example.com/app:bad tag", false},
		{"example.com/app@sha256:short", false},
		{"example.com/a/../app:v1", false},
		{"example.com//app:v1", false},
		{"example.com/app:v1\n", false},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			if got := ValidProjectImage(tc.ref); got != tc.want {
				t.Fatalf("ValidProjectImage = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestValidFunctionRuntime(t *testing.T) {
	for _, runtime := range FunctionRuntimes {
		if !ValidFunctionRuntime(runtime) {
			t.Errorf("ValidFunctionRuntime(%q) = false", runtime)
		}
	}
	for _, runtime := range []string{"", "node", "Node22", "python311", "go124_alpine"} {
		if ValidFunctionRuntime(runtime) {
			t.Errorf("ValidFunctionRuntime(%q) = true", runtime)
		}
	}
}

// ADR-987: binary is a function runtime built from a Dockerfile that runs on
// go124's base and runner; every other runtime is its own base.
func TestFunctionBinaryRuntime(t *testing.T) {
	if !ValidFunctionRuntime(FunctionRuntimeBinary) {
		t.Fatal("binary is not an accepted function runtime")
	}
	if got := FunctionBaseRuntime(FunctionRuntimeBinary); got != "go124" {
		t.Fatalf("FunctionBaseRuntime(binary) = %q, want go124", got)
	}
	for _, runtime := range FunctionRuntimes {
		if runtime != FunctionRuntimeBinary && FunctionBaseRuntime(runtime) != runtime {
			t.Errorf("FunctionBaseRuntime(%q) = %q, want itself", runtime, FunctionBaseRuntime(runtime))
		}
		if FunctionRuntimeBuildsFromDockerfile(runtime) != (runtime == FunctionRuntimeBinary) {
			t.Errorf("FunctionRuntimeBuildsFromDockerfile(%q) = %v", runtime, FunctionRuntimeBuildsFromDockerfile(runtime))
		}
	}
}

// adr: 987
func TestFunctionDockerfileProblem(t *testing.T) {
	for _, tc := range []struct {
		runtime       string
		hasDockerfile bool
		wantTitle     string
	}{
		{FunctionRuntimeBinary, true, ""},
		{FunctionRuntimeBinary, false, "Dockerfile required"},
		{"go124", false, ""},
		{"node22", true, "Dockerfile functions unsupported"},
	} {
		prob := FunctionDockerfileProblem(tc.runtime, tc.hasDockerfile)
		got := ""
		if prob != nil {
			got = prob.Title
			if prob.Status != http.StatusBadRequest {
				t.Errorf("%s dockerfile=%v: status %d, want 400", tc.runtime, tc.hasDockerfile, prob.Status)
			}
		}
		if got != tc.wantTitle {
			t.Errorf("%s dockerfile=%v: problem %q, want %q", tc.runtime, tc.hasDockerfile, got, tc.wantTitle)
		}
	}
}

func TestValidDeploymentImage(t *testing.T) {
	valid := "registry.example.com/team/app@sha256:1111111111111111111111111111111111111111111111111111111111111111"
	if !ValidDeploymentImage(valid) {
		t.Fatalf("ValidDeploymentImage(%q) = false", valid)
	}
	if digest, ok := DeploymentImageDigest(valid); !ok || digest != "@sha256:1111111111111111111111111111111111111111111111111111111111111111" {
		t.Fatalf("DeploymentImageDigest = (%q, %t)", digest, ok)
	}
	for _, ref := range []string{
		"registry.example.com/team/app:latest",
		"app@sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"registry.example.com/team/app@sha256:1111",
		"registry.example.com/team/app@sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		" registry.example.com/team/app@sha256:1111111111111111111111111111111111111111111111111111111111111111",
		"registry.example.com/team/app@sha256:1111111111111111111111111111111111111111111111111111111111111111\n",
	} {
		if ValidDeploymentImage(ref) {
			t.Errorf("ValidDeploymentImage(%q) = true", ref)
		}
	}
}

// adr: 083
func TestValidateExistingAppShape(t *testing.T) {
	if _, problem := ValidateExistingAppShape("app", "", "app", ""); problem != nil {
		t.Fatalf("unchanged app shape rejected: %+v", problem)
	}
	// adr: 20261223120000 §9 — the second deploy of an app that only releases agents.
	if _, problem := ValidateExistingAppShape("agents", "", "app", ""); problem != nil {
		t.Fatalf("redeploy of an agents app rejected: %+v", problem)
	}
	if field, problem := ValidateExistingAppShape("agents", "", "function", "node22"); problem == nil || field != "app.class" {
		t.Fatalf("function deploy to an agents app = (%q, %+v)", field, problem)
	}
	if field, problem := ValidateExistingAppShape("app", "", "function", "node22"); problem == nil || field != "app.class" || problem.Code != CodeValidation {
		t.Fatalf("class mismatch = (%q, %+v)", field, problem)
	}
	if field, problem := ValidateExistingAppShape("function", "node22", "function", "python312"); problem == nil || field != "app.runtime" || problem.Code != CodeValidation {
		t.Fatalf("runtime mismatch = (%q, %+v)", field, problem)
	}
}
