package gpuendpoints

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync/atomic"
)

const (
	// ConfigEnv names the backend file. Without it the feature does not exist
	// in a daemon.
	ConfigEnv = "FAAS_GPU_ENDPOINTS_CONFIG"
	// PolicyKey is the runtime configuration key of Policy.
	PolicyKey     = "gpu_endpoints_policy"
	maxConfigSize = 1 << 20
	maxRate       = 1_000_000_000
)

// Drivers are the adapters this build has. None is chosen yet
// (ADR-20261224103256), so a file that names one does not load.
func Drivers() map[string]Factory { return map[string]Factory{} }

// LoadRegistry reads the backend file. It returns nil when none is configured.
func LoadRegistry(getenv func(string) string, drivers map[string]Factory) (*Registry, error) {
	path := getenv(ConfigEnv)
	if path == "" {
		return nil, nil
	}
	file, err := os.Open(path) //nolint:forbidigo // operator-controlled daemon configuration
	if err != nil {
		return nil, errors.New("gpu endpoints: cannot open the backend file")
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxConfigSize+1))
	if err != nil || len(raw) > maxConfigSize {
		return nil, errors.New("gpu endpoints: the backend file is unreadable or too large")
	}
	var config Config
	if err := decodeStrict(raw, &config); err != nil {
		return nil, fmt.Errorf("gpu endpoints: backend file: %w", err)
	}
	return NewRegistry(config, getenv, drivers)
}

type policyJSON struct {
	Enabled       bool                          `json:"enabled"`
	ProviderRates map[string]map[GPUClass]int64 `json:"provider_rates"`
}

// ParsePolicy reads the operator's runtime configuration value.
func ParsePolicy(raw json.RawMessage) (Policy, error) {
	var value policyJSON
	if err := decodeStrict(raw, &value); err != nil {
		return Policy{}, err
	}
	for backend, rates := range value.ProviderRates {
		if !namePattern.MatchString(backend) {
			return Policy{}, fmt.Errorf("%w: backend %q", ErrInvalid, backend)
		}
		for class, rate := range rates {
			if !class.Valid() || rate < 1 || rate > maxRate {
				return Policy{}, fmt.Errorf("%w: price of %s on %s", ErrInvalid, class, backend)
			}
		}
	}
	return Policy(value), nil
}

// LivePolicy holds the current policy. Its zero value is off.
type LivePolicy struct{ current atomic.Pointer[Policy] }

func (l *LivePolicy) Get() Policy {
	if policy := l.current.Load(); policy != nil {
		return *policy
	}
	return Policy{}
}

// Apply replaces the policy, or keeps the old one when raw is not valid.
func (l *LivePolicy) Apply(raw json.RawMessage) error {
	policy, err := ParsePolicy(raw)
	if err != nil {
		return err
	}
	l.current.Store(&policy)
	return nil
}

func decodeStrict(raw []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("trailing data")
	}
	return nil
}
