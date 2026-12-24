package gpuendpoints

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	maxSecretNames = 100
	// MaxSecretBytes bounds the values of one endpoint before sealing.
	MaxSecretBytes = 128 << 10
	secretPrefix   = "gpu-endpoint:"
)

var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,126}$`)

// RegistryAuth is the login of a private image's registry.
type RegistryAuth struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// Secrets are the environment values and registry login of an endpoint. Every
// environment value is treated as secret.
type Secrets struct {
	Env      map[string]string `json:"env,omitempty"`
	Registry *RegistryAuth     `json:"registry,omitempty"`
}

func (Secrets) String() string        { return "[REDACTED]" }
func (Secrets) GoString() string      { return "gpuendpoints.Secrets{[REDACTED]}" }
func (RegistryAuth) String() string   { return "[REDACTED]" }
func (RegistryAuth) GoString() string { return "gpuendpoints.RegistryAuth{[REDACTED]}" }

func (s Secrets) validate() error {
	if len(s.Env) > maxSecretNames {
		return fmt.Errorf("%w: at most %d environment values", ErrInvalid, maxSecretNames)
	}
	total := 0
	for key, value := range s.Env {
		if !envKeyPattern.MatchString(key) || strings.ContainsRune(value, 0) {
			return fmt.Errorf("%w: environment value %q", ErrInvalid, key)
		}
		total += len(key) + len(value)
	}
	if s.Registry != nil {
		if s.Registry.Username == "" || s.Registry.Password == "" {
			return fmt.Errorf("%w: a registry login needs a username and a password", ErrInvalid)
		}
		total += len(s.Registry.Username) + len(s.Registry.Password)
	}
	if total > MaxSecretBytes {
		return fmt.Errorf("%w: environment values exceed %d bytes", ErrInvalid, MaxSecretBytes)
	}
	return nil
}

// Sealer encrypts for the daemon that applies endpoints. apid has only this.
type Sealer func(ctx context.Context, namespace string, plaintext []byte) ([]byte, error)

// Opener decrypts and returns the namespace a value was sealed under.
type Opener func(ctx context.Context, sealed []byte) (namespace string, plaintext []byte, err error)

type sealedSecrets struct {
	blob  []byte
	names []string
}

func (s *Service) seal(ctx context.Context, accountID string, secrets Secrets) (sealedSecrets, error) {
	if err := secrets.validate(); err != nil {
		return sealedSecrets{}, err
	}
	names := slices.Sorted(maps.Keys(secrets.Env))
	if len(names) == 0 && secrets.Registry == nil {
		return sealedSecrets{names: []string{}}, nil
	}
	if s.sealer == nil {
		return sealedSecrets{}, fmt.Errorf("%w: secrets cannot be sealed", ErrUnavailable)
	}
	plaintext, err := json.Marshal(secrets)
	if err != nil {
		return sealedSecrets{}, fmt.Errorf("gpu endpoints: encode secrets: %w", err)
	}
	blob, err := s.sealer(ctx, secretPrefix+accountID, plaintext)
	if err != nil {
		return sealedSecrets{}, fmt.Errorf("gpu endpoints: seal secrets: %w", err)
	}
	return sealedSecrets{blob: blob, names: append([]string{}, names...)}, nil
}

// open refuses a value sealed for another account, so a row copied between
// tenants cannot be decrypted into the wrong container.
func (s *Service) open(ctx context.Context, endpoint Endpoint) (Secrets, error) {
	if len(endpoint.sealed) == 0 {
		return Secrets{}, nil
	}
	if s.opener == nil {
		return Secrets{}, fmt.Errorf("%w: secrets cannot be opened here", ErrUnavailable)
	}
	namespace, plaintext, err := s.opener(ctx, endpoint.sealed)
	if err != nil {
		return Secrets{}, fmt.Errorf("gpu endpoints: open secrets: %w", err)
	}
	if namespace != secretPrefix+endpoint.AccountID {
		return Secrets{}, fmt.Errorf("%w: secrets belong to another account", ErrInvalid)
	}
	var secrets Secrets
	if err := json.Unmarshal(plaintext, &secrets); err != nil {
		// The decoder's error may quote the value.
		return Secrets{}, fmt.Errorf("%w: stored secrets are not readable", ErrInvalid)
	}
	return secrets, nil
}
