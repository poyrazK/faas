package builderd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDockerfileGlobalArgs(t *testing.T) {
	cases := []struct {
		name       string
		dockerfile string
		want       []string
	}{
		{"none", "FROM node:22\nARG LATE\n", nil},
		{"before first FROM only", "ARG A\nARG B=1\nFROM x\nARG C\nFROM y\n", []string{"A", "B"}},
		{"several names", "ARG A B=2 C\nFROM x\n", []string{"A", "B", "C"}},
		{"lowercase instruction", "arg GREGALE_RUNNER_NODE22\nfrom ${GREGALE_RUNNER_NODE22}\n", []string{"GREGALE_RUNNER_NODE22"}},
		{"comments and blank lines", "# syntax=docker/dockerfile:1\n\n# a comment\nARG A\n\nFROM x\n", []string{"A"}},
		{"continuation", "ARG A \\\n  B\nFROM x\n", []string{"A", "B"}},
		{"backtick escape", "# escape=`\nARG A `\n  B\nFROM x\n", []string{"A", "B"}},
		{"crlf", "ARG A\r\nFROM x\r\n", []string{"A"}},
		{"from in continuation is one instruction", "FROM \\\n x\nARG A\n", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dockerfileGlobalArgs(tc.dockerfile); !slices.Equal(got, tc.want) {
				t.Fatalf("dockerfileGlobalArgs = %q, want %q", got, tc.want)
			}
		})
	}
}

func runnerBaseEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestSelectDockerfileRunnerBase(t *testing.T) {
	node22 := "registry.example/runner-node22@sha256:" + strings.Repeat("a", 64)
	env := runnerBaseEnv(map[string]string{"FAAS_DEPLOY_BASE_REF_NODE22": node22})
	container := state.App{Type: state.AppTypeApp}
	const declared = "ARG GREGALE_RUNNER_NODE22\nFROM ${GREGALE_RUNNER_NODE22}\nCOPY . /app\n"

	cases := []struct {
		name       string
		app        state.App
		fw         Framework
		dockerfile string
		env        func(string) string
		want       dockerfileRunnerBase
		userErr    bool
		infraErr   bool
	}{
		{name: "declared", app: container, fw: FrameworkDocker, dockerfile: declared, env: env,
			want: dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE22", Runtime: "node22", Ref: node22, Claimed: true}},
		{name: "not declared", app: container, fw: FrameworkDocker, dockerfile: "FROM node:22\n", env: env},
		{name: "declared after FROM is not global", app: container, fw: FrameworkDocker, dockerfile: "FROM node:22\nARG GREGALE_RUNNER_NODE22\n", env: env},
		{name: "railpack build ignores Dockerfile", app: container, fw: FrameworkNode, dockerfile: declared, env: env},
		{name: "unreadable Dockerfile", app: container, fw: FrameworkDocker, dockerfile: "", env: env},
		{name: "unknown runtime", app: container, fw: FrameworkDocker, dockerfile: "ARG GREGALE_RUNNER_NODE18\nFROM x\n", env: env, userErr: true},
		{name: "wrong case", app: container, fw: FrameworkDocker, dockerfile: "ARG gregale_runner_node22\nFROM x\n", env: env, userErr: true},
		{name: "two runtimes", app: container, fw: FrameworkDocker, dockerfile: "ARG GREGALE_RUNNER_NODE22 GREGALE_RUNNER_NODE24\nFROM x\n", env: env, userErr: true},
		{name: "same runtime twice", app: container, fw: FrameworkDocker, dockerfile: "ARG GREGALE_RUNNER_NODE22\nARG GREGALE_RUNNER_NODE22\nFROM x\n", env: env,
			want: dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE22", Runtime: "node22", Ref: node22, Claimed: true}},
		{name: "shared runtime off fills but does not claim", app: container, fw: FrameworkDocker, dockerfile: declared,
			env:  runnerBaseEnv(map[string]string{"FAAS_DEPLOY_BASE_REF_NODE22": node22, SharedRuntimeEnv: "0"}),
			want: dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE22", Runtime: "node22", Ref: node22}},
		{name: "app with another runtime fills but does not claim", app: state.App{Type: state.AppTypeApp, Runtime: "python312"}, fw: FrameworkDocker, dockerfile: declared, env: env,
			want: dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE22", Runtime: "node22", Ref: node22}},
		{name: "job fills but does not claim", app: state.App{Type: state.AppTypeApp, Manifest: state.AppManifest{ExecutionMode: api.ExecutionModeJob}}, fw: FrameworkDocker, dockerfile: declared, env: env,
			want: dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE22", Runtime: "node22", Ref: node22}},
		{name: "unpinned base on a named node", app: container, fw: FrameworkDocker, dockerfile: declared,
			env: runnerBaseEnv(map[string]string{"FAAS_NODE_NAME": "bhs-2", "FAAS_DEPLOY_BASE_REF_NODE22": "registry.example/runner-node22:latest"}), infraErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := selectDockerfileRunnerBase(tc.app, tc.fw, tc.dockerfile, tc.env)
			switch {
			case tc.userErr:
				if !errors.Is(err, errDockerfileRunnerBase) {
					t.Fatalf("err = %v, want a runner base user error", err)
				}
				return
			case tc.infraErr:
				if err == nil || errors.Is(err, errDockerfileRunnerBase) {
					t.Fatalf("err = %v, want an infrastructure error", err)
				}
				return
			case err != nil:
				t.Fatalf("selectDockerfileRunnerBase: %v", err)
			}
			if got != tc.want {
				t.Fatalf("runner base = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestWithRunnerBaseArg(t *testing.T) {
	base := dockerfileRunnerBase{Arg: "GREGALE_RUNNER_NODE24", Runtime: "node24", Ref: "r@sha256:" + strings.Repeat("b", 64), Claimed: true}
	if got := withRunnerBaseArg(nil, dockerfileRunnerBase{}); got != nil {
		t.Fatalf("no runner base changed nil options: %+v", got)
	}
	got := withRunnerBaseArg(nil, base)
	if got == nil || got.Args[base.Arg] != base.Ref || len(got.Args) != 1 {
		t.Fatalf("nil options = %+v, want only the runner base argument", got)
	}
	customer := &api.DockerfileBuildOptions{Args: map[string]string{"NODE_ENV": "production"}, Target: "runtime"}
	got = withRunnerBaseArg(customer, base)
	if got.Args["NODE_ENV"] != "production" || got.Args[base.Arg] != base.Ref || got.Target != "runtime" {
		t.Fatalf("options = %+v, want customer options plus the runner base argument", got)
	}
	if _, mutated := customer.Args[base.Arg]; mutated {
		t.Fatal("withRunnerBaseArg mutated the customer's options")
	}
	if got.SHA256() == customer.SHA256() {
		t.Fatal("the runner base argument must change the options hash the guest acknowledges")
	}
}
