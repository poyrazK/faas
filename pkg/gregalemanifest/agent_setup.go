package gregalemanifest

import (
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// AgentSetupConfig is what prepares an agent's checkout: a command with
// network access, whose result is shared by the runs of commits with the same
// lockfiles. Written as text it is the command alone.
type AgentSetupConfig struct {
	Run       string   `yaml:"run"`
	Lockfiles []string `yaml:"lockfiles,omitempty"`
}

// NewAgentSetupConfig is the setup as the file has it; nil for none.
func NewAgentSetupConfig(s *api.AgentSetup) *AgentSetupConfig {
	if s == nil {
		return nil
	}
	return &AgentSetupConfig{Run: s.Run, Lockfiles: s.Lockfiles}
}

// AgentSetup is the setup as the API has it; nil for none.
func (a *AgentConfig) AgentSetup() *api.AgentSetup {
	if a.Setup == nil {
		return nil
	}
	return &api.AgentSetup{Run: a.Setup.Run, Lockfiles: a.Setup.Lockfiles}
}

// UnmarshalYAML reads the command alone or the long form. A field it does not
// know is an error here too: decoding a node does not check them.
func (s *AgentSetupConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node.Kind == yaml.ScalarNode {
		*s = AgentSetupConfig{}
		return node.Decode(&s.Run)
	}
	if node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			if key := node.Content[i].Value; key != "run" && key != "lockfiles" {
				return fmt.Errorf("line %d: setup has no field %q; it takes run and lockfiles", node.Content[i].Line, key)
			}
		}
	}
	type plain AgentSetupConfig
	return node.Decode((*plain)(s))
}

// MarshalYAML writes the short form when it says all.
func (s AgentSetupConfig) MarshalYAML() (any, error) {
	if len(s.Lockfiles) == 0 {
		return s.Run, nil
	}
	type plain AgentSetupConfig
	return plain(s), nil
}
