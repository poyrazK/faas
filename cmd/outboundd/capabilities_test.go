package main

import (
	"io"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/outbound"
)

// adr: 20261027090016 amendment 4 — each gateway tool is off until its own
// switch is on, and a catalog tool refuses an apid address that would carry
// the run's lease over the network in the clear.
func TestCapabilityToolsReadTheirSwitches(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	enabled := func(env map[string]string) map[string]bool {
		t.Helper()
		tools, err := capabilityTools(func(k string) string { return env[k] }, nil, log)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, tool := range tools {
			out[tool.Name()] = tool.Enabled()
		}
		return out
	}
	if got := enabled(nil); len(got) != 5 || got["web_fetch"] || got["gregale_browse"] || got["gregale_browser"] || got["gregale_sandbox"] ||
		got["gregale_desktop"] {
		t.Fatalf("with no switch set: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_WEB_FETCH": "1"}); !got["web_fetch"] || got["gregale_browse"] {
		t.Fatalf("with web_fetch on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSE": " 1 "}); got["web_fetch"] || !got["gregale_browse"] {
		t.Fatalf("with gregale_browse on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSE": " 1 "}); got["gregale_browser"] {
		t.Fatalf("gregale_browse's switch turned gregale_browser on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSER": "1"}); got["web_fetch"] || got["gregale_browse"] || !got["gregale_browser"] {
		t.Fatalf("with gregale_browser on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_SANDBOX": "1"}); got["web_fetch"] || got["gregale_browse"] || got["gregale_browser"] ||
		!got["gregale_sandbox"] {
		t.Fatalf("with gregale_sandbox on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_DESKTOP": "1"}); got["web_fetch"] || got["gregale_browse"] || got["gregale_browser"] ||
		got["gregale_sandbox"] || !got["gregale_desktop"] {
		t.Fatalf("with gregale_desktop on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_SANDBOX": "1"}); got["gregale_desktop"] {
		t.Fatalf("gregale_sandbox's switch turned gregale_desktop on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSER": "1"}); got["gregale_sandbox"] {
		t.Fatalf("gregale_browser's switch turned gregale_sandbox on: %v", got)
	}
	if got := enabled(map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSE": "true"}); got["gregale_browse"] {
		t.Fatalf("a value other than 1 switched gregale_browse on: %v", got)
	}

	tools, err := capabilityTools(func(k string) string {
		return map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSE": "1", "FAAS_OUTBOUND_APID_URL": "http://10.0.0.5:8081"}[k]
	}, nil, log)
	if err == nil {
		t.Fatalf("plain http to another host was accepted: %v", tools)
	}
	if tools, err = capabilityTools(func(k string) string {
		return map[string]string{"FAAS_OUTBOUND_AGENT_TOOL_BROWSER": "1", "FAAS_OUTBOUND_APID_URL": "http://10.0.0.5:8081"}[k]
	}, nil, log); err == nil {
		t.Fatalf("gregale_browser accepted plain http to another host: %v", tools)
	}
	// Off, the address is not read: a bad one cannot stop the daemon.
	if _, err := capabilityTools(func(k string) string {
		return map[string]string{"FAAS_OUTBOUND_APID_URL": "http://10.0.0.5:8081"}[k]
	}, nil, log); err != nil {
		t.Fatal(err)
	}
	var _ outbound.CatalogCapabilityTool = &outbound.AgentToolBrowse{}
	var _ outbound.CatalogCapabilityTool = &outbound.AgentToolBrowser{}
	var _ outbound.CatalogCapabilityTool = &outbound.AgentToolSandbox{}
}
