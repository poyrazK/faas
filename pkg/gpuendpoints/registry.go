package gpuendpoints

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

var envNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// BackendConfig identifies one place that runs endpoints. It holds the names
// of secret environment variables, never their values.
type BackendConfig struct {
	ID        string            `json:"id"`
	Driver    string            `json:"driver"`
	Region    string            `json:"region"`
	Namespace string            `json:"namespace"`
	Settings  map[string]string `json:"settings,omitempty"`
	SecretEnv map[string]string `json:"secret_env,omitempty"`
}

// Config lists backends and, per region, the order in which new endpoints try
// them. A backend must stay listed while an endpoint uses it.
type Config struct {
	Backends  []BackendConfig     `json:"backends"`
	Placement map[string][]string `json:"placement"`
}

type Backend struct {
	ID           string
	Region       string
	Fingerprint  string
	Capabilities Capabilities
	Provider     Provider
}

type Factory func(BackendConfig, func(string) string) (Provider, error)

type Registry struct {
	backends  map[string]Backend
	placement map[string][]string
	secretEnv []string
}

func NewRegistry(config Config, getenv func(string) string, factories map[string]Factory) (*Registry, error) {
	registry := &Registry{backends: map[string]Backend{}, placement: map[string][]string{}}
	for _, entry := range config.Backends {
		backend, err := newBackend(entry, getenv, factories)
		if err != nil {
			return nil, err
		}
		if _, exists := registry.backends[backend.ID]; exists {
			return nil, fmt.Errorf("gpu endpoints: duplicate backend %s", backend.ID)
		}
		registry.backends[backend.ID] = backend
		registry.secretEnv = append(registry.secretEnv, slices.Collect(maps.Values(entry.SecretEnv))...)
	}
	for region, order := range config.Placement {
		for _, id := range order {
			if backend, ok := registry.backends[id]; !ok || backend.Region != region {
				return nil, fmt.Errorf("gpu endpoints: placement of region %q names a missing backend or one in another region", region)
			}
		}
		registry.placement[region] = append([]string(nil), order...)
	}
	return registry, nil
}

func newBackend(config BackendConfig, getenv func(string) string, factories map[string]Factory) (Backend, error) {
	if !namePattern.MatchString(config.ID) || !namePattern.MatchString(config.Driver) || !namePattern.MatchString(config.Region) ||
		config.Namespace == "" || len(config.Namespace) > 255 {
		return Backend{}, fmt.Errorf("gpu endpoints: invalid backend identity %q", config.ID)
	}
	for key, name := range config.SecretEnv {
		if !namePattern.MatchString(key) || !envNamePattern.MatchString(name) {
			return Backend{}, fmt.Errorf("gpu endpoints: backend %s has an invalid secret variable name", config.ID)
		}
	}
	factory, ok := factories[config.Driver]
	if !ok {
		return Backend{}, fmt.Errorf("gpu endpoints: backend %s uses unknown driver %s", config.ID, config.Driver)
	}
	provider, err := factory(config, getenv)
	if err != nil {
		return Backend{}, fmt.Errorf("gpu endpoints: configure backend %s: %w", config.ID, err)
	}
	capabilities := provider.Capabilities()
	if err := capabilities.Validate(); err != nil {
		return Backend{}, fmt.Errorf("gpu endpoints: backend %s cannot serve endpoints: %w", config.ID, err)
	}
	return Backend{ID: config.ID, Region: config.Region, Fingerprint: fingerprint(config), Capabilities: capabilities, Provider: provider}, nil
}

// CheckSecrets fails when a variable a backend names is empty. The daemon that
// calls providers checks it; apid only places endpoints and holds no keys.
func (r *Registry) CheckSecrets(getenv func(string) string) error {
	for _, name := range r.secretEnv {
		if getenv(name) == "" {
			return fmt.Errorf("gpu endpoints: secret variable %s is empty", name)
		}
	}
	return nil
}

// Place picks the first backend of the region that supports the spec and that
// usable accepts.
func (r *Registry) Place(spec Spec, usable func(Backend) bool) (Backend, error) {
	for _, id := range r.placement[spec.Region] {
		backend := r.backends[id]
		if backend.Capabilities.Supports(spec) == nil && usable(backend) {
			return backend, nil
		}
	}
	return Backend{}, ErrUnsupported
}

// Resolve returns the backend an endpoint was placed on. A removed or
// repurposed backend fails closed instead of falling back to another.
func (r *Registry) Resolve(id, placedFingerprint string) (Backend, error) {
	backend, ok := r.backends[id]
	if !ok || backend.Fingerprint != placedFingerprint {
		return Backend{}, fmt.Errorf("%w: backend %s is missing or changed identity", ErrUnavailable, id)
	}
	return backend, nil
}

// fingerprint leaves SecretEnv out: rotating a key must not change placement.
func fingerprint(config BackendConfig) string {
	encoded, _ := json.Marshal(struct {
		Driver    string            `json:"driver"`
		Region    string            `json:"region"`
		Namespace string            `json:"namespace"`
		Settings  map[string]string `json:"settings"`
	}{config.Driver, config.Region, config.Namespace, config.Settings})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}
