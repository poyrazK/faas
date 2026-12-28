package agenttools

import (
	"slices"
	"sort"
)

// Door is one way an agent reaches the catalog's tools (amendment 4, "The
// rule").
type Door string

const (
	// DoorRAP is apid's RAP toolset, for a stateless agent. It renders the
	// whole catalog.
	DoorRAP Door = "rap"
	// DoorGateway is the capability gateway's /mcp, for a harness in an
	// agent run's VM. It lists the call-class tools as their *Gateway
	// declarations say.
	DoorGateway Door = "gateway"
	// DoorHostedMCP is the hosted MCP server's sandbox toolset
	// (pkg/mcpmanagement), for an agent outside Gregale with an agent key.
	// It keeps one tool per browser action and its own arguments; the
	// catalog names which of its tools runs each action.
	DoorHostedMCP Door = "hosted_mcp"
)

// Doors are every door, in the order the parity test reports them.
var Doors = []Door{DoorRAP, DoorGateway, DoorHostedMCP}

// Offer is how one door offers one action of a catalog tool: under which
// of the door's tools, or why it does not. Exactly one field is set.
type Offer struct {
	// Tool is the door's tool that runs the action.
	Tool string
	// Excluded says why the door does not offer the action.
	Excluded string
}

// NoAction is the action of a tool without an action argument
// (gregale_browse, gregale_sleep, …) in the door tables.
const NoAction = ""

// ToolActions are a tool's actions for the door tables: its Actions, or
// NoAction alone for a tool without an action argument.
func ToolActions(t Tool) []string {
	if len(t.Actions) == 0 {
		return []string{NoAction}
	}
	return slices.Clone(t.Actions)
}

// AllOptions are the Options with every switch on: the catalog as the
// widest control plane declares it, which the parity test walks.
var AllOptions = Options{BrowserExtract: true, BrowserFormActions: true, BrowserHelp: true, BrowserTypeSecret: true,
	Desktop: DesktopOptions{Steps: true, Text: true, ChooseFile: true, Help: true, TypeSecret: true}}

// The reasons a door gives for a whole class of tools.
const (
	excludedWaitOrSpawnGateway = "a wait or spawn tool answers later or outlives the call; a VM run cannot hold an MCP call open for days " +
		"(amendment 4, Tool classes)"
	excludedWaitOrSpawnHosted = "it wakes a RAP thread when it ends; a hosted MCP client has no thread to wake"
)

// gatewayExcluded says why the gateway leaves out each action its
// declarations drop. The *Gateway functions remove these actions; the
// parity test holds the two together.
var gatewayExcluded = map[string]map[string]string{
	NameBrowser: {
		BrowserGatewayOmitsAction: "its pdf_url is read with an account credential, which a run in a VM does not hold",
		"extract":                 "it calls a model through one of the account's AI gateway integrations, which a run's policy does not name",
		"drag":                    "a switched form action (ADR-20261211201414 §8); the gateway lists only gregale_browser's first actions",
		"request_help":            "nobody is watching a run to help it",
		"type_secret":             "a run is handed no account secret to type",
		"check":                   "a switched form action (ADR-20261211201414 §8); the gateway lists only gregale_browser's first actions",
	},
	NameSandbox: {
		"checkpoint":       "a checkpoint belongs to the RAP thread that saved it, and a run has no thread",
		"list_checkpoints": "a checkpoint belongs to the RAP thread that saved it, and a run has no thread",
		"restore":          "a checkpoint belongs to the RAP thread that saved it, and a run has no thread",
		"fork":             "a fork starts from a checkpoint, which belongs to a RAP thread, and a run has no thread",
	},
	NameDesktop: {
		"steps":        "a switched action (amendment 23); the gateway declares none of gregale_desktop's switched actions",
		"find_text":    "a switched action (amendment 25); the gateway declares none of gregale_desktop's switched actions",
		"choose_file":  "a switched action (amendment 26); the gateway declares none of gregale_desktop's switched actions",
		"request_help": "nobody is watching a run to help it",
		"type_secret":  "a run is handed no account secret to type",
	},
}

// gatewayTool is the declaration the gateway lists for a call-class tool.
func gatewayTool(name string) (Tool, bool) {
	switch name {
	case NameBrowse:
		return Browse(), true
	case NameBrowser:
		return BrowserGateway(), true
	case NameSandbox:
		return SandboxGateway(), true
	case NameDesktop:
		return DesktopGateway(), true
	}
	return Tool{}, false
}

// hostedSessionOpen and hostedSessionClose open and close any hosted
// session: a browser session is gregale_create_sandbox with browser: true,
// a desktop is its preset desktop.
const (
	hostedSessionOpen  = "gregale_create_sandbox"
	hostedSessionClose = "gregale_close_sandbox"
	hostedDesktopShot  = "gregale_screenshot_sandbox_desktop"
	hostedDesktopAct   = "gregale_act_sandbox_desktop"
)

// hostedOffered names the hosted MCP tool that runs each action. Its
// arguments are the hosted server's own: a browser tool takes Playwright
// MCP's refs (e12) and sandbox_id, where gregale_browser takes a numbered
// ref and session_id; nothing a hosted client sends today changes.
var hostedOffered = map[string]map[string]string{
	NameBrowser: {
		"open":         hostedSessionOpen,
		"navigate":     "gregale_sandbox_browser_navigate",
		"click":        "gregale_sandbox_browser_click",
		"hover":        "gregale_sandbox_browser_hover",
		"type":         "gregale_sandbox_browser_type",
		"select":       "gregale_sandbox_browser_select_option",
		"press":        "gregale_sandbox_browser_press_key",
		"wait":         "gregale_sandbox_browser_wait_for",
		"snapshot":     "gregale_sandbox_browser_snapshot",
		"tab_open":     "gregale_sandbox_browser_tabs",
		"tab_switch":   "gregale_sandbox_browser_tabs",
		"tab_close":    "gregale_sandbox_browser_tabs",
		"network":      "gregale_sandbox_browser_network",
		"console":      "gregale_sandbox_browser_console",
		"network_body": "gregale_sandbox_browser_network_body",
		"pdf":          "gregale_sandbox_browser_pdf",
		"extract":      "gregale_sandbox_browser_extract",
		"drag":         "gregale_sandbox_browser_drag",
		"request_help": "gregale_sandbox_browser_request_help",
		"type_secret":  "gregale_sandbox_browser_type_secret",
		"close":        hostedSessionClose,
	},
	NameSandbox: {
		"open":             hostedSessionOpen,
		"exec":             "gregale_run_sandbox_command",
		"read_file":        "gregale_read_sandbox_file",
		"write_file":       "gregale_write_sandbox_file",
		"list_files":       "gregale_list_sandbox_files",
		"checkpoint":       "gregale_create_sandbox_checkpoint",
		"list_checkpoints": "gregale_list_sandbox_checkpoints",
		"restore":          "gregale_start_sandbox_checkpoint",
		"fork":             "gregale_fork_sandbox",
		"close":            hostedSessionClose,
	},
	NameDesktop: {
		"open":         hostedSessionOpen,
		"screenshot":   hostedDesktopShot,
		"click":        hostedDesktopAct,
		"double_click": hostedDesktopAct,
		"triple_click": hostedDesktopAct,
		"right_click":  hostedDesktopAct,
		"middle_click": hostedDesktopAct,
		"move":         hostedDesktopAct,
		"drag":         hostedDesktopAct,
		"mouse_down":   hostedDesktopAct,
		"mouse_up":     hostedDesktopAct,
		"scroll":       hostedDesktopAct,
		"type":         hostedDesktopAct,
		"key":          hostedDesktopAct,
		"launch":       hostedDesktopAct,
		// The act tool's open.
		"open_target": hostedDesktopAct,
		// The screenshot tool's windows, tree, zoom and find_text.
		"windows":      hostedDesktopShot,
		"tree":         hostedDesktopShot,
		"zoom":         hostedDesktopShot,
		"find_text":    hostedDesktopShot,
		"element":      hostedDesktopAct,
		"choose_file":  hostedDesktopAct,
		"type_secret":  hostedDesktopAct,
		"request_help": hostedDesktopAct,
		"steps":        hostedDesktopAct,
		"close":        hostedSessionClose,
	},
}

// hostedExcluded says why the hosted MCP server leaves out the actions it
// does not offer.
var hostedExcluded = map[string]map[string]string{
	NameBrowse: {
		NoAction: "a hosted client opens a browser session (gregale_create_sandbox with browser: true) and navigates it; " +
			"a one-shot read would be a second way to do the same",
	},
	NameBrowser: {
		"scroll": "Playwright MCP's snapshot covers the whole page, so a hosted client has nothing to scroll to read it",
		"back":   "Playwright MCP's browser_navigate_back is not offered yet; a hosted client navigates to the URL again",
		"check":  "a hosted client clicks the checkbox, radio button or switch (gregale_sandbox_browser_click)",
	},
}

// DoorOffer says how door offers action of the catalog tool named tool.
// An action the door's tables do not cover comes back as the zero Offer,
// which the parity test fails.
func DoorOffer(door Door, tool Tool, action string) Offer {
	switch door {
	case DoorRAP:
		return Offer{Tool: tool.Name}
	case DoorGateway:
		if tool.Class != ClassCall {
			return Offer{Excluded: excludedWaitOrSpawnGateway}
		}
		if g, ok := gatewayTool(tool.Name); ok && slices.Contains(ToolActions(g), action) {
			return Offer{Tool: tool.Name}
		}
		return Offer{Excluded: gatewayExcluded[tool.Name][action]}
	case DoorHostedMCP:
		if tool.Class != ClassCall {
			return Offer{Excluded: excludedWaitOrSpawnHosted}
		}
		if name := hostedOffered[tool.Name][action]; name != "" {
			return Offer{Tool: name}
		}
		return Offer{Excluded: hostedExcluded[tool.Name][action]}
	}
	return Offer{}
}

// DoorTables are every action each door's tables name for a tool, offered
// or excluded: the parity test checks each against the catalog's actions,
// so a table cannot name an action the catalog has dropped.
func DoorTables(door Door) map[string][]string {
	out := map[string][]string{}
	var tables []map[string]map[string]string
	switch door {
	case DoorGateway:
		tables = []map[string]map[string]string{gatewayExcluded}
	case DoorHostedMCP:
		tables = []map[string]map[string]string{hostedExcluded, hostedOffered}
	}
	for _, table := range tables {
		for tool, actions := range table {
			for action := range actions {
				out[tool] = append(out[tool], action)
			}
		}
	}
	for tool := range out {
		sort.Strings(out[tool])
	}
	return out
}

// HostedMCPTools are the hosted MCP server's tools that run a catalog
// action, sorted and without repeats. pkg/mcpmanagement's parity test
// checks that each is a tool of its sandbox toolset.
func HostedMCPTools() []string {
	var names []string
	for _, actions := range hostedOffered {
		for _, name := range actions {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return slices.Compact(names)
}
