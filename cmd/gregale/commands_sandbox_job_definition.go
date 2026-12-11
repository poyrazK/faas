package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

const sandboxJobDefinitionMaxBytes = 64 << 10

// sandboxJobDefinition adds file metadata to the existing job request.
// source selects a local directory. Repository and snapshot settings use the
// same fields as the API and MCP.
type sandboxJobDefinition struct {
	Version int    `json:"version"`
	Source  string `json:"source,omitempty"`
	api.CreateSandboxJobRequest
}

func readSandboxJobDefinition(path string) (sandboxJobDefinition, error) {
	var definition sandboxJobDefinition
	absolute, err := filepath.Abs(path)
	if err != nil {
		return definition, err
	}
	raw, err := readSimulationJSONFile(absolute, sandboxJobDefinitionMaxBytes)
	if err != nil {
		return definition, err
	}
	keys := json.NewDecoder(bytes.NewReader(raw))
	keys.UseNumber()
	if err := rejectDuplicateJSONFields(keys, "sandbox job definition"); err != nil {
		return definition, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&definition); err != nil {
		return definition, err
	}
	if definition.Version != 1 {
		return definition, errors.New("sandbox job definition version must be 1")
	}
	if err := validateSandboxJobDefinitionNetwork(definition.Network); err != nil {
		return definition, err
	}
	if definition.Source != "" && !filepath.IsAbs(definition.Source) {
		definition.Source = filepath.Join(filepath.Dir(absolute), definition.Source)
	}
	return definition, nil
}

func validateSandboxJobDefinitionNetwork(network *api.SandboxNetwork) error {
	if network == nil {
		return nil
	}
	switch network.Mode {
	case "", api.SandboxNetworkNone, api.SandboxNetworkRegistries:
		if len(network.Allow)+len(network.Deny) > 0 || network.EgressProxy != "" {
			return api.ErrValidation("network.allow, network.deny, and network.egress_proxy require network.mode web")
		}
	case api.SandboxNetworkWeb:
	default:
		return api.ErrValidation("network.mode must be none, registries or web")
	}
	if network.EgressProxy != "" && !api.ValidSandboxEgressProxyName(network.EgressProxy) {
		return api.ErrValidation("network.egress_proxy must be a valid sandbox egress proxy name")
	}
	for _, rules := range []struct {
		field   string
		domains []string
	}{{"network.allow", network.Allow}, {"network.deny", network.Deny}} {
		if len(rules.domains) > api.SandboxEgressRulesMax {
			return api.ErrValidation(fmt.Sprintf("%s accepts at most %d rules", rules.field, api.SandboxEgressRulesMax))
		}
		for _, domain := range rules.domains {
			r, err := api.ParseSandboxEgressRule(domain)
			if err != nil {
				return api.ErrValidation(fmt.Sprintf("%s rule %q %s", rules.field, domain, err))
			}
			if rules.field == "network.deny" && r.Port != 0 {
				return api.ErrValidation(fmt.Sprintf("%s rule %q names a port; a deny rule closes its name or range on every port", rules.field, domain))
			}
		}
	}
	return nil
}
