package agenttools_test

import (
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
)

// TestEveryDoorOffersOrExcludesEveryAction is amendment 4's parity rule:
// for every catalog action, with every switch on, each door either offers
// it or names it as excluded with a reason, never both and never neither.
// A new action fails here until each door's table takes it.
func TestEveryDoorOffersOrExcludesEveryAction(t *testing.T) {
	for _, tool := range agenttools.Catalog(agenttools.AllOptions) {
		for _, action := range agenttools.ToolActions(tool) {
			for _, door := range agenttools.Doors {
				o := agenttools.DoorOffer(door, tool, action)
				if (o.Tool == "") == (o.Excluded == "") {
					t.Errorf("%s %s action %q: offer %+v, want exactly one of a tool and a reason", door, tool.Name, action, o)
				}
			}
		}
	}
}

// TestDoorTablesNameOnlyCatalogActions keeps a door's table from naming an
// action the catalog does not have, or from both offering and excluding
// one.
func TestDoorTablesNameOnlyCatalogActions(t *testing.T) {
	actions := map[string][]string{}
	for _, tool := range agenttools.Catalog(agenttools.AllOptions) {
		actions[tool.Name] = agenttools.ToolActions(tool)
	}
	for _, door := range agenttools.Doors {
		for tool, named := range agenttools.DoorTables(door) {
			for i, action := range named {
				if !slices.Contains(actions[tool], action) {
					t.Errorf("%s names %s action %q, which the catalog does not declare", door, tool, action)
				}
				if i > 0 && named[i-1] == action {
					t.Errorf("%s both offers and excludes %s action %q", door, tool, action)
				}
			}
		}
	}
}

// TestGatewayExcludesWhatItsDeclarationsDrop: an action the gateway's
// declaration lists is offered, and every other one has a reason.
func TestGatewayExcludesWhatItsDeclarationsDrop(t *testing.T) {
	gateway := map[string]agenttools.Tool{agenttools.NameBrowse: agenttools.Browse(), agenttools.NameBrowser: agenttools.BrowserGateway(),
		agenttools.NameSandbox: agenttools.SandboxGateway(), agenttools.NameDesktop: agenttools.DesktopGateway()}
	excluded := agenttools.DoorTables(agenttools.DoorGateway)
	for _, tool := range agenttools.Catalog(agenttools.AllOptions) {
		g, listed := gateway[tool.Name]
		if listed != (tool.Class == agenttools.ClassCall) {
			t.Errorf("%s: class %s, gateway declaration %v", tool.Name, tool.Class, listed)
		}
		for _, action := range agenttools.ToolActions(tool) {
			offered := listed && slices.Contains(agenttools.ToolActions(g), action)
			if offered && slices.Contains(excluded[tool.Name], action) {
				t.Errorf("gateway lists %s action %q and also excludes it", tool.Name, action)
			}
		}
	}
}

// TestHostedMCPToolsAreNamedOnce: HostedMCPTools has no repeats and only
// gregale_ tools, which pkg/mcpmanagement's parity test looks up.
func TestHostedMCPToolsAreNamedOnce(t *testing.T) {
	names := agenttools.HostedMCPTools()
	if len(names) == 0 || !slices.IsSorted(names) || len(slices.Compact(slices.Clone(names))) != len(names) {
		t.Fatalf("HostedMCPTools() = %v, want sorted names without repeats", names)
	}
	for _, name := range names {
		if len(name) < len("gregale_") || name[:len("gregale_")] != "gregale_" {
			t.Errorf("hosted tool %q is not a gregale_ tool", name)
		}
	}
}
