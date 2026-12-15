package state

import (
	"context"
	"encoding/json"
)

// RuntimeAppSecretGrants is the deployment's secret selection intent read in
// the same snapshot as its environment owner and runtime values.
type RuntimeAppSecretGrants struct {
	OverrideEnvSecrets   json.RawMessage
	Sidecars             json.RawMessage
	ReloadSignal         string
	SidecarReloadSignals map[string]string
}

// RuntimeAppValuesSnapshot contains plaintext configuration and sealed secret
// inputs for one deployment. Delivery observations are not configuration.
type RuntimeAppValuesSnapshot struct {
	ReleaseSecretsPinned    bool
	ReleaseSecretVersionIDs map[string]string
	RuntimeAppEnvSnapshot
	ProjectConfig *RuntimeProjectConfig
	Secrets       []AppSecret
	SecretGrants  RuntimeAppSecretGrants
	Configuration RuntimeAppConfiguration
	SidecarLayers []DeploymentSidecarLayer

	// InheritedSecrets are the project environment secrets the deployment
	// inherits (ADR-1139), without the keys the app sets itself.
	InheritedSecrets []ProjectEnvironmentSecret
}

type RuntimeAppValuesStore interface {
	RuntimeAppValuesForDeployment(context.Context, string, string, string) (RuntimeAppValuesSnapshot, error)
}
