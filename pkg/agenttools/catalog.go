// Package agenttools is the one catalog of the tools Gregale gives agents
// (ADR-20261027090016 amendment 4). It declares each tool once: its name,
// description, input schema, actions, class, whether it is sensitive, and
// the limits that bound it. The doors an agent reaches tools through render
// this catalog and declare no schema of their own.
//
// The package holds declarations and the shape of a tool's result, as pure
// functions: no handler and no I/O. The component that owns a tool's rows
// runs it.
//
// apid's RAP toolset (pkg/apid/agents) renders the whole catalog, and the
// capability gateway (pkg/outbound) renders the call-class tools it offers.
// The hosted MCP server's sandbox toolset (pkg/mcpmanagement) keeps its own
// arguments, one tool per browser action; doors.go names which of its tools
// runs each catalog action. For every action, each door offers it or gives
// a reason it does not (doors.go, the amendment's parity test). The
// gateway's web_fetch still declares its own tool.
package agenttools

// The catalog's tool names. A door never renames a tool.
const (
	NameSleep           = "gregale_sleep"
	NameRun             = "gregale_run"
	NameGitHubSubscribe = "gregale_github_subscribe"
	NameBrowse          = "gregale_browse"
	NameBrowser         = "gregale_browser"
	NameDesktop         = "gregale_desktop"
	NameSandbox         = "gregale_sandbox"
	NamePipeline        = "gregale_pipeline"
	NameTask            = "gregale_task"
)

// Class says which doors may list a tool (amendment 4, "Tool classes").
type Class string

const (
	// ClassCall answers within the call's timeout. The capability gateway
	// and the RAP toolset may both list it.
	ClassCall Class = "call"
	// ClassWait answers when something later happens. Only a door whose
	// caller can be woken later lists it: the RAP toolset.
	ClassWait Class = "wait"
	// ClassSpawn starts work that can outlive the call. Only the RAP
	// toolset lists it.
	ClassSpawn Class = "spawn"
)

// Tool is one tool's declaration.
type Tool struct {
	Name        string
	Description string
	// GatewayDescription is the description the capability gateway lists,
	// where the result is the call's answer and not a later wake. Empty
	// for a tool the gateway does not offer yet.
	GatewayDescription string
	// InputSchema is the JSON Schema of the tool's arguments.
	InputSchema map[string]any
	// DisplayScript is RAP's display script: how a runtime shows one call.
	// Other doors ignore it.
	DisplayScript string
	Class         Class
	// Sensitive marks a tool the gateway treats as sensitive (the ADR's §3).
	Sensitive bool
	// Actions are the values of the tool's action argument, in the schema's
	// order; nil for a tool without one. A door that offers one tool per
	// action maps this list.
	Actions []string
	// Limits name the entries of pkg/api's limits that bound the tool.
	Limits []string
}

// Options are the switches that change a tool's declaration: the actions a
// control plane offers.
type Options struct {
	// BrowserExtract lists gregale_browser's extract action
	// (ADR-20261210083758 §7).
	BrowserExtract bool
	// BrowserFormActions lists gregale_browser's form and page actions
	// (ADR-20261211201414 §8).
	BrowserFormActions bool
	// BrowserHelp lists gregale_browser's request_help
	// (ADR-20261202083459 amendment 1).
	BrowserHelp bool
	// BrowserTypeSecret lists its type_secret, and open's credentials
	// (ADR-20261202083459 amendment 2).
	BrowserTypeSecret bool
	// Desktop are gregale_desktop's optional actions.
	Desktop DesktopOptions
}

// Catalog is every tool as o declares it, in the order doors list them.
// Whether a door lists a tool is the door's decision: the catalog includes
// tools a control plane has switched off.
func Catalog(o Options) []Tool {
	return []Tool{Sleep(), Run(), GitHubSubscribe(), Browse(), Browser(o.browser()), Desktop(o.Desktop),
		Sandbox(), Pipeline(), Task()}
}
