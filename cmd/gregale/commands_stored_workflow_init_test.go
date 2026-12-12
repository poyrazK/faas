package main_test

import (
	"encoding/json"
	"github.com/onebox-faas/faas/cmd/gregale"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCmdStoredWorkflowsInitCreatesLocalStarter(t *testing.T) {
	main.ResetJSONOut(t)
	output := main.CaptureStoredWorkflowStdout(t)
	dir := filepath.Join(t.TempDir(), "report")
	if code := main.CmdStoredWorkflows([]string{"init", "--template", "scheduled-report", "--path", dir}); code != 0 {
		t.Fatalf("exit=%d", code)
	}
	if _, ok := main.ReadStoredWorkflowDefinition(filepath.Join(dir, "stored_workflow.yaml")); !ok {
		t.Fatal("generated definition cannot be loaded by CLI")
	}
	if !strings.Contains(output.String(), "README.md") {
		t.Fatalf("missing setup instructions: %s", output.String())
	}
	marker := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if code := main.CmdStoredWorkflowsInit([]string{"--template", "contact-sync", "--path", dir}); code != 1 {
		t.Fatalf("overwrote existing destination: %d", code)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "keep" {
		t.Fatalf("existing files changed: %q %v", data, err)
	}
}

// ADR-20261207230000: the plain listing names each starter's trigger, so the
// platform-event starters are discoverable.
func TestCmdStoredWorkflowsInitListShowsTriggers(t *testing.T) {
	main.ResetJSONOut(t)
	output := main.CaptureStoredWorkflowStdout(t)
	if code := main.CmdStoredWorkflowsInit([]string{"--list"}); code != 0 {
		t.Fatalf("list exit=%d", code)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 10 {
		t.Fatalf("list lines: %q", lines)
	}
	for _, want := range []string{"alert-incident-io", "event gregale.alerts/alert.*", "scheduled-report", "schedule 0 9 * * 1-5"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("list missing %q:\n%s", want, output.String())
		}
	}
}

func TestCmdStoredWorkflowsInitJSONAndDiscovery(t *testing.T) {
	main.ResetJSONOut(t)
	(*main.JsonOutput) = true
	output := main.CaptureStoredWorkflowStdout(t)
	if code := main.CmdStoredWorkflowsInit([]string{"--list"}); code != 0 {
		t.Fatalf("list exit=%d", code)
	}
	var list struct {
		Templates []string `json:"templates"`
		Starters  []struct {
			Name    string `json:"name"`
			Trigger string `json:"trigger"`
		} `json:"starters"`
	}
	if err := json.Unmarshal(output.Bytes(), &list); err != nil || len(list.Templates) != 10 || len(list.Starters) != 10 {
		t.Fatalf("list=%s err=%v", output.String(), err)
	}
	triggers := map[string]string{}
	for _, starter := range list.Starters {
		triggers[starter.Name] = starter.Trigger
	}
	if triggers["deploy-failed-slack"] != "event gregale.deployments/deployment.failed" || triggers["contact-sync"] != "manual" {
		t.Fatalf("starter triggers: %v", triggers)
	}
	output.Reset()
	dir := filepath.Join(t.TempDir(), "approval")
	if code := main.CmdStoredWorkflowsInit([]string{"--template", "approval-flow", "--path", dir}); code != 0 {
		t.Fatalf("create exit=%d", code)
	}
	var receipt struct {
		Template string   `json:"template"`
		Path     string   `json:"path"`
		Files    []string `json:"files"`
	}
	if err := json.Unmarshal(output.Bytes(), &receipt); err != nil || receipt.Template != "approval-flow" || receipt.Path != dir || len(receipt.Files) != 8 {
		t.Fatalf("receipt=%s err=%v", output.String(), err)
	}
	for _, args := range [][]string{nil, {"--list", "--template", "contact-sync"}, {"--template", "unknown"}, {"--list", "unexpected"}} {
		if code := main.CmdStoredWorkflowsInit(args); code != 1 {
			t.Fatalf("accepted %v: %d", args, code)
		}
	}
}
