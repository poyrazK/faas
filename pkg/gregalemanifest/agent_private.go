package gregalemanifest

import "github.com/onebox-faas/faas/pkg/api"

// AgentPrivateConfig is an agent's private access (ADR-20261230130000 §1).
type AgentPrivateConfig struct {
	Apps       []AgentPrivateAppConfig       `yaml:"apps,omitempty"`
	Connectors []AgentPrivateConnectorConfig `yaml:"connectors,omitempty"`
}

// AgentPrivateAppConfig is one app environment the agent calls. An empty
// Environment is production.
type AgentPrivateAppConfig struct {
	App         string `yaml:"app"`
	Environment string `yaml:"environment,omitempty"`
	ReadOnly    bool   `yaml:"read_only,omitempty"`
	Trusted     bool   `yaml:"trusted,omitempty"`
}

// AgentPrivateConnectorConfig is a connector and the services of it the agent
// connects to.
type AgentPrivateConnectorConfig struct {
	Connector string   `yaml:"connector"`
	Services  []string `yaml:"services"`
	ReadOnly  bool     `yaml:"read_only,omitempty"`
	Trusted   bool     `yaml:"trusted,omitempty"`
}

// Access is the section as a capability policy holds it, nil without one.
func (c *AgentPrivateConfig) Access() *api.AgentPrivateAccess {
	if c == nil {
		return nil
	}
	var out api.AgentPrivateAccess
	for _, a := range c.Apps {
		out.Apps = append(out.Apps, api.AgentPrivateApp(a))
	}
	for _, s := range c.Connectors {
		out.Connectors = append(out.Connectors, api.AgentPrivateConnector(s))
	}
	return &out
}

// SetPrivate writes a policy's private access to the section.
func (a *AgentConfig) SetPrivate(p *api.AgentPrivateAccess) {
	if p == nil {
		return
	}
	a.Private = &AgentPrivateConfig{}
	for _, app := range p.Apps {
		a.Private.Apps = append(a.Private.Apps, AgentPrivateAppConfig(app))
	}
	for _, s := range p.Connectors {
		a.Private.Connectors = append(a.Private.Connectors, AgentPrivateConnectorConfig(s))
	}
}
