package api

// Tools of an agent written in code (ADR-20261226200000 §5). They run in the
// agent's own microVM. The program around the agent asks the capability
// gateway before each call, and the gateway decides from what is here.

// AgentCodeTool is one such tool, as the agent's code declares it.
type AgentCodeTool struct {
	Name string `json:"name"`
	// ReadOnly is the developer's statement that the tool changes nothing.
	ReadOnly bool `json:"read_only,omitempty"`
	// Untrusted says that an outsider may have written what it returns, so a
	// call taints the run.
	Untrusted bool `json:"untrusted,omitempty"`
	// Mode is allow unless set.
	Mode string `json:"mode,omitempty"`
}

// EffectiveMode is the tool's mode: the one set, or allow.
func (t AgentCodeTool) EffectiveMode() string {
	if t.Mode != "" {
		return t.Mode
	}
	return AgentCapabilityAllow
}

// CodeTool finds a tool of the agent's own by name.
func (p *AgentCapabilityPolicy) CodeTool(name string) (AgentCodeTool, bool) {
	if p != nil {
		for _, t := range p.CodeTools {
			if t.Name == name {
				return t, true
			}
		}
	}
	return AgentCodeTool{}, false
}

// The gateway's MCP tools about the agent's own tools. Only the program
// around the agent calls them: tools/list leaves them out.
const (
	// AgentAdmitTool asks whether a call may run now, and waits for a person
	// when one has to decide.
	AgentAdmitTool = "gregale_admit"
	// AgentReportTool says how an admitted call ended.
	AgentReportTool = "gregale_report"
)
