package state

import (
	"encoding/json"

	"github.com/google/uuid"
)

// RuntimeProjectConfig identifies the project configuration document that
// supplied inherited variables for a boot. Version zero is the initial
// empty document. A nil observation means the version is unknown.
type RuntimeProjectConfig struct {
	EnvironmentID string `json:"environment_id"`
	Version       int64  `json:"version"`
}

func (c RuntimeProjectConfig) valid() bool {
	id, err := uuid.Parse(c.EnvironmentID)
	return err == nil && id != uuid.Nil && c.Version >= 0
}

func runtimeProjectConfigJSON(config *RuntimeProjectConfig, inheritedSecretKeys []string) []byte {
	if config == nil {
		return nil
	}
	raw, _ := json.Marshal(struct {
		*RuntimeProjectConfig
		InheritedSecretKeys []string `json:"inherited_secret_keys,omitzero"`
	}{config, inheritedSecretKeys})
	return raw
}

func decodeRuntimeProjectConfig(raw []byte, wakeID string) (*RuntimeProjectConfig, []string) {
	var receipt struct {
		EnvironmentID       string   `json:"environment_id"`
		Version             *int64   `json:"version"`
		WakeID              string   `json:"wake_id"`
		InheritedSecretKeys []string `json:"inherited_secret_keys"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &receipt) != nil || receipt.Version == nil || receipt.WakeID != wakeID {
		return nil, nil
	}
	config := &RuntimeProjectConfig{EnvironmentID: receipt.EnvironmentID, Version: *receipt.Version}
	if !config.valid() {
		return nil, nil
	}
	return config, receipt.InheritedSecretKeys
}
