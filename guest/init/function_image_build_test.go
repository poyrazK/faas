//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFunctionImageBecomesTheDeployBase(t *testing.T) {
	dir := t.TempDir()
	m := api.BuildManifest{Workdir: dir, Runtime: "node24", RuntimeBaseRef: "registry/runner@sha256:1", Framework: api.FrameworkRailpackNode,
		Function: true, FunctionImage: &api.FunctionImage{Packages: []string{"ffmpeg"}, Run: []string{"echo 'it'"}}}
	restore, err := prepareRailpackConfig(m)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "railpack.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Deploy struct {
			Base map[string]string `json:"base"`
		} `json:"deploy"`
		Steps map[string]struct {
			Inputs        []any            `json:"inputs"`
			Commands      []map[string]any `json:"commands"`
			Secrets       []string         `json:"secrets"`
			DeployOutputs []any            `json:"deployOutputs"`
		} `json:"steps"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	step := got.Steps[functionImageStep]
	if got.Deploy.Base["step"] != functionImageStep || got.Deploy.Base["image"] != "" {
		t.Errorf("deploy base = %v", got.Deploy.Base)
	}
	if want := []any{map[string]any{"image": m.RuntimeBaseRef}}; !reflect.DeepEqual(step.Inputs, want) {
		t.Errorf("step inputs = %v", step.Inputs)
	}
	if len(step.Commands) != 3 || step.Commands[2]["cmd"] != `sh -c 'mkdir -p /etc/gregale && : > /etc/gregale/function-image'` || step.Commands[1]["cmd"] != `sh -c 'echo '\''it'\'''` {
		t.Errorf("step commands = %v", step.Commands)
	}
	if step.Secrets == nil || len(step.Secrets) != 0 || step.DeployOutputs == nil || len(step.DeployOutputs) != 0 {
		t.Errorf("secrets %v and deployOutputs %v must be present and empty", step.Secrets, step.DeployOutputs)
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "railpack.json")); !os.IsNotExist(err) {
		t.Errorf("overlay left behind: %v", err)
	}
}

func TestFunctionImageRefusesAnUnknownBase(t *testing.T) {
	m := api.BuildManifest{Workdir: t.TempDir(), Runtime: "go124", RuntimeBaseRef: "r", Function: true, FunctionImage: &api.FunctionImage{Packages: []string{"curl"}}}
	if _, err := prepareRailpackConfig(m); err == nil {
		t.Fatal("go124 has no package manager and was accepted")
	}
}
