package gregalemanifest

import (
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// DevSandboxConfig is `dev.sandbox`: what `gregale sandbox dev` does in this
// directory without flags (ADR-20261218140941 amendment 7). A flag wins over
// its key. Deploys ignore it.
//
//	dev:
//	  sandbox:
//	    command: npm install && npm run dev
//	    ports: [3000]
type DevSandboxConfig struct {
	// Command runs in the sandbox, in the synced directory, with sh -c.
	Command string `yaml:"command,omitempty"`
	// Ports are forwarded from the same ports of this computer.
	Ports []int `yaml:"ports,omitempty"`
	// To is the sandbox directory to sync with, inside /workspace.
	To string `yaml:"to,omitempty"`
	// The rest shape the session dev starts, as `sandbox session create`.
	Preset   string `yaml:"preset,omitempty"`
	Template string `yaml:"template,omitempty"`
	RAMMB    int    `yaml:"ram_mb,omitempty"`
	Network  string `yaml:"network,omitempty"`
	Docker   bool   `yaml:"docker,omitempty"`
}

// Validate checks what does not depend on the plan or the platform's
// presets, which the API answers for.
func (c *DevSandboxConfig) Validate() error {
	if c == nil {
		return nil
	}
	if len(c.Command) > api.DevWatchCommandMaxBytes || strings.ContainsRune(c.Command, 0) {
		return fmt.Errorf("dev.sandbox.command must be at most %d bytes", api.DevWatchCommandMaxBytes)
	}
	seen := map[int]bool{}
	for _, p := range c.Ports {
		if p < 1 || p > 65535 {
			return fmt.Errorf("dev.sandbox.ports: %d is not a port number from 1 to 65535", p)
		}
		if seen[p] {
			return fmt.Errorf("dev.sandbox.ports: %d is listed twice", p)
		}
		seen[p] = true
	}
	if c.To != "" && c.To != "/workspace" && !strings.HasPrefix(c.To, "/workspace/") {
		return errors.New("dev.sandbox.to must be a directory inside /workspace")
	}
	if c.Preset != "" && c.Template != "" {
		return errors.New("dev.sandbox: set preset or template, not both")
	}
	if c.RAMMB < 0 {
		return errors.New("dev.sandbox.ram_mb must be a positive number of megabytes")
	}
	switch c.Network {
	case "", api.SandboxNetworkNone, api.SandboxNetworkRegistries, api.SandboxNetworkWeb:
	default:
		return fmt.Errorf("dev.sandbox.network must be none, registries or web, not %q", c.Network)
	}
	return nil
}
