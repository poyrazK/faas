package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/mcphosting"
)

func TestMCPDeployBehaviorOptInAndPreflight(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, mcpDeployBehaviorFile)
	open := mcphosting.Config{Endpoint: "/mcp", Auth: mcphosting.AuthConfig{Mode: mcphosting.AuthOpen}}
	protected := mcphosting.Config{Endpoint: "/mcp", Auth: mcphosting.AuthConfig{Mode: "external-oauth"}}
	options := mcpDeployOptions{checkBehavior: true}
	if _, err := loadMCPDeployBehaviorGate(dir, open, options); err == nil {
		t.Fatal("opt-in accepted a missing fixture")
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"cases":[{"name":"test","kind":"auth","credential":"missing","expected_status":401}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if gate, err := loadMCPDeployBehaviorGate(dir, open, mcpDeployOptions{}); err != nil || gate != nil {
		t.Fatalf("fixture file alone enabled behavior checks: %v", err)
	}
	if _, err := loadMCPDeployBehaviorGate(dir, open, options); err == nil {
		t.Fatal("opt-in accepted a non-tool fixture")
	}
	if err := os.WriteFile(path, []byte(`{"version":1,"cases":[{"name":"test","kind":"tool","target":"add","expected_result":{"content":[]}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if gate, err := loadMCPDeployBehaviorGate(dir, open, options); err != nil || gate == nil || len(gate.spec.SHA256) != 64 {
		t.Fatalf("did not load reviewed fixture: %v", err)
	}
	if _, err := loadMCPDeployBehaviorGate(dir, protected, options); err == nil {
		t.Fatal("unreviewed platform fixtures accepted a protected endpoint")
	}
	options.acceptBehaviorChange = true
	if _, err := loadMCPDeployBehaviorGate(dir, open, options); err == nil {
		t.Fatal("enabled an override on a required behavior gate")
	}
}
