package gregalemanifest

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
)

// agentDefinitionVersion is the format the SDK's agentDefinition writes.
const agentDefinitionVersion = 1

// AgentCodeModel is the model an agent written in code calls.
type AgentCodeModel struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	// Integration names the account's AI integration; empty takes the only
	// one of the provider.
	Integration string `yaml:"integration,omitempty"`
}

// AgentCodeTool is a tool that runs in the agent's own machine.
type AgentCodeTool struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	// ReadOnly, Untrusted and RequiresApproval decide what a call needs
	// before it runs (ADR-20261226200000 §5).
	ReadOnly         bool `yaml:"read_only,omitempty"`
	Untrusted        bool `yaml:"untrusted,omitempty"`
	RequiresApproval bool `yaml:"requires_approval,omitempty"`
}

// AgentCodeSecret is a secret of an agent in code. From and TestFrom are
// "group/KEY".
type AgentCodeSecret struct {
	From     string   `yaml:"from"`
	TestFrom string   `yaml:"test_from,omitempty"`
	Exposed  bool     `yaml:"exposed,omitempty"`
	Hosts    []string `yaml:"hosts,omitempty"`
	Headers  []string `yaml:"headers,omitempty"`
	Query    []string `yaml:"query,omitempty"`
}

// AgentDefinition is what an agent's code says about it
// (ADR-20261226200000 §3). A build writes it, so it is untrusted.
type AgentDefinition struct {
	Version    int             `yaml:"version"`
	Model      AgentCodeModel  `yaml:"model"`
	AgentTools []AgentCodeTool `yaml:"agent_tools"`
	Network    struct {
		Allow []string `yaml:"allow"`
	} `yaml:"network,omitempty"`
	Secrets map[string]AgentCodeSecret `yaml:"secrets,omitempty"`

	// The settings gregale.yaml has too, under the same names and checks.
	Description   string                `yaml:"description,omitempty"`
	RAMMB         int                   `yaml:"ram_mb,omitempty"`
	Timeout       string                `yaml:"timeout,omitempty"`
	BudgetUSD     string                `yaml:"budget_usd,omitempty"`
	Tools         map[string]string     `yaml:"tools,omitempty"`
	ToolCalls     int                   `yaml:"tool_calls,omitempty"`
	TaintMode     string                `yaml:"taint_mode,omitempty"`
	Deliver       []AgentDeliveryConfig `yaml:"deliver,omitempty"`
	RecordContent bool                  `yaml:"record_content,omitempty"`
	KeepWorkspace bool                  `yaml:"keep_workspace,omitempty"`
	ResultSchema  map[string]any        `yaml:"result_schema,omitempty"`
	Triggers      []AgentTriggerConfig  `yaml:"triggers,omitempty"`
	Tests         []AgentTestConfig     `yaml:"tests,omitempty"`
	Rollout       *AgentRolloutConfig   `yaml:"rollout,omitempty"`

	Sensitive             []string                  `yaml:"sensitive,omitempty"`
	PauseDuringModelCalls *bool                     `yaml:"pause_during_model_calls,omitempty"`
	WebSearch             *AgentWebSearchConfig     `yaml:"web_search,omitempty"`
	Connections           []AgentConnectionConfig   `yaml:"connections,omitempty"`
	CallerTools           []AgentCallerToolConfig   `yaml:"caller_tools,omitempty"`
	Private               *AgentPrivateConfig       `yaml:"private,omitempty"`
	ToolRules             []AgentToolRuleConfig     `yaml:"tool_rules,omitempty"`
	ToolLimits            []AgentToolLimitConfig    `yaml:"tool_limits,omitempty"`
	LoopLimit             int                       `yaml:"loop_limit,omitempty"`
	Memory                *AgentMemoryConfig        `yaml:"memory,omitempty"`
	Scoring               *AgentScoringConfig       `yaml:"scoring,omitempty"`
	OutcomeChecks         []AgentOutcomeCheckConfig `yaml:"outcome_checks,omitempty"`
	Fanout                *AgentFanoutConfig        `yaml:"fanout,omitempty"`
}

// agentCodeModelVars are the variables the SDK's models read their
// provider's address from.
var agentCodeModelVars = map[string]string{
	api.AgentModelAnthropic: "ANTHROPIC_BASE_URL",
	api.AgentModelOpenAI:    "OPENAI_BASE_URL",
}

// validateCode checks an entry whose settings are in the agent's code: it has
// a name and a file, so that no setting has two homes.
func (a *AgentConfig) validateCode() error {
	if err := agentcode.ValidFile(a.Code); err != nil {
		return fmt.Errorf("code %w", err)
	}
	if other := (AgentConfig{Name: a.Name, Code: a.Code, CodeSource: a.CodeSource}); !reflect.DeepEqual(*a, other) {
		return errors.New("an agent with code takes only name and code here; the other settings belong in defineAgent")
	}
	return nil
}

// AgentCodeFiles lists the files of the agents written in code.
func (m *Manifest) AgentCodeFiles() []string {
	if m == nil {
		return nil
	}
	var files []string
	for i := range m.Agents {
		if file := m.Agents[i].Code; file != "" && !slices.Contains(files, file) {
			files = append(files, file)
		}
	}
	return files
}

// ResolveAgentCode records where the agents of AgentCodeFiles are in the
// deployed source.
func (m *Manifest) ResolveAgentCode(codes map[string]agentimage.Code) error {
	for i := range m.Agents {
		a := &m.Agents[i]
		if a.Code == "" {
			continue
		}
		if a.CodeSource = codes[a.Code]; a.CodeSource.Digest == "" {
			return fmt.Errorf("agents.%s: code %s is not in the source", a.Name, a.Code)
		}
	}
	return nil
}

// ParseAgentDefinition reads and checks the settings a build wrote for an
// agent. It returns the agent as gregale.yaml would declare it, with the
// command of its image, and the definition itself.
func ParseAgentDefinition(name, file string, raw []byte, plan api.Plan) (AgentConfig, AgentDefinition, error) {
	var d AgentDefinition
	fail := func(err error) (AgentConfig, AgentDefinition, error) {
		return AgentConfig{}, AgentDefinition{}, fmt.Errorf("agents.%s: %w", name, err)
	}
	if len(raw) > api.AgentDefinitionMaxBytes {
		return fail(fmt.Errorf("the settings in %s have %d bytes; at most %d are allowed", file, len(raw), api.AgentDefinitionMaxBytes))
	}
	// JSON is YAML, and one decoder keeps one set of field names and rules.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&d); err != nil {
		return fail(fmt.Errorf("the settings in %s cannot be read: %w", file, err))
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return fail(fmt.Errorf("the settings in %s are followed by other output; do not print while the file is imported", file))
	}
	if d.Version != agentDefinitionVersion {
		return fail(fmt.Errorf("%s uses format %d of another @gregale/sdk-node version; this Gregale reads %d", file, d.Version, agentDefinitionVersion))
	}
	a, err := d.config(name)
	if err == nil {
		// An agent in code may leave its integration open; yaml may not.
		a.Models = map[string]string{d.Model.Provider: cmp.Or(d.Model.Integration, d.Model.Provider)}
		err = a.validateSettings(plan)
		a.Models[d.Model.Provider] = d.Model.Integration
	}
	if err == nil && a.Egress != nil && api.SandboxEgressRulesExtended(a.Egress.Allow) && !api.SandboxEgressAddressRules[plan.PlanIndex()] {
		err = fmt.Errorf("network.allow: the %s plan opens ports 80 and 443 only; other ports need a paid plan", plan)
	}
	if err != nil {
		return fail(err)
	}
	return a, d, nil
}

func (d *AgentDefinition) config(name string) (AgentConfig, error) {
	variable, ok := agentCodeModelVars[d.Model.Provider]
	if !ok {
		return AgentConfig{}, fmt.Errorf("model: provider %q is not one of %v", d.Model.Provider, slices.Sorted(maps.Keys(agentCodeModelVars)))
	}
	tools, err := d.codeTools()
	if err != nil {
		return AgentConfig{}, err
	}
	egress, err := d.egress()
	if err != nil {
		return AgentConfig{}, err
	}
	for i, t := range d.Tests {
		if _, file := t.Inputs.(string); file {
			return AgentConfig{}, fmt.Errorf("tests[%d].inputs must be an object; import a JSON file to use one", i)
		}
	}
	return AgentConfig{Name: name, Description: d.Description,
		Harness: AgentHarnessConfig{Run: agentcode.RunCommand(), Models: map[string]string{d.Model.Provider: variable}},
		RAMMB:   d.RAMMB, Timeout: d.Timeout, BudgetUSD: d.BudgetUSD, Tools: d.Tools, ToolCalls: d.ToolCalls, TaintMode: d.TaintMode, CodeTools: tools, Egress: egress, Deliver: d.Deliver,
		RecordContent: d.RecordContent, KeepWorkspace: d.KeepWorkspace, ResultSchema: d.ResultSchema,
		Triggers: d.Triggers, Tests: d.Tests, Rollout: d.Rollout,
		Sensitive: d.Sensitive, PauseDuringModelCalls: d.PauseDuringModelCalls,
		WebSearch: d.WebSearch, Connections: d.Connections, CallerTools: d.CallerTools, Private: d.Private,
		ToolRules: d.ToolRules, ToolLimits: d.ToolLimits, LoopLimit: d.LoopLimit,
		Memory: d.Memory, Scoring: d.Scoring, OutcomeChecks: d.OutcomeChecks, Fanout: d.Fanout}, nil
}

// egress is what the agent may reach, or nil for no network.
func (d *AgentDefinition) egress() (*api.AgentEgress, error) {
	if len(d.Network.Allow)+len(d.Secrets) == 0 {
		return nil, nil
	}
	e := &api.AgentEgress{Allow: d.Network.Allow}
	for _, env := range slices.Sorted(maps.Keys(d.Secrets)) {
		in := d.Secrets[env]
		s := api.AgentSecret{Env: env, Exposed: in.Exposed, Hosts: in.Hosts, Headers: in.Headers, Query: in.Query}
		var err error
		if s.From, err = api.ParseAgentSecretRef(in.From); err != nil {
			return nil, fmt.Errorf("secrets.%s.from: %w", env, err)
		}
		if in.TestFrom != "" {
			test, err := api.ParseAgentSecretRef(in.TestFrom)
			if err != nil {
				return nil, fmt.Errorf("secrets.%s.testFrom: %w", env, err)
			}
			if test == s.From {
				return nil, fmt.Errorf("secrets.%s.testFrom must not be the live value", env)
			}
			s.TestFrom = &test
		}
		e.Secrets = append(e.Secrets, s)
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	return e, nil
}

// agentCodeToolName is what the SDK and the model providers accept.
var agentCodeToolName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// codeTools checks the agent's own tools. A name that Gregale uses would let
// one tool pass for another.
func (d *AgentDefinition) codeTools() ([]api.AgentCodeTool, error) {
	if len(d.AgentTools) > api.AgentCodeToolsMax {
		return nil, fmt.Errorf("tools: %d exceed the limit of %d", len(d.AgentTools), api.AgentCodeToolsMax)
	}
	var out []api.AgentCodeTool
	for i, t := range d.AgentTools {
		switch {
		case !agentCodeToolName.MatchString(t.Name):
			return nil, fmt.Errorf("tools[%d]: the name must be 1 to 64 letters, digits, _ or -", i)
		case strings.HasPrefix(t.Name, "gregale_") || t.Name == api.AgentCapabilityWebSearch || slices.Contains(api.AgentCapabilityTools, t.Name):
			return nil, fmt.Errorf("tools[%d]: %s is the name of a Gregale tool", i, t.Name)
		case slices.ContainsFunc(out, func(have api.AgentCodeTool) bool { return have.Name == t.Name }):
			return nil, fmt.Errorf("tools[%d]: %s is named twice", i, t.Name)
		}
		tool := api.AgentCodeTool{Name: t.Name, ReadOnly: t.ReadOnly, Untrusted: t.Untrusted}
		if t.RequiresApproval {
			tool.Mode = api.AgentCapabilityApprove
		}
		out = append(out, tool)
	}
	return out, nil
}
