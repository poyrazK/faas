package api

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Network and secrets of an agent written in code (ADR-20261226200000 §6).
// A version without AgentEgress runs without a network device.

// AgentEgress is what a run of a version may reach. Everything else is closed.
type AgentEgress struct {
	// AppID is the app that the secret groups are linked to. Gregale sets it.
	AppID string `json:"app_id,omitempty"`
	// Allow holds public domain names. A name opens itself and every name
	// below it, on ports 80 and 443.
	Allow []string `json:"allow,omitempty"`
	// Secrets are secret group values that requests to their hosts carry. The
	// run sees placeholders.
	Secrets []AgentSecret `json:"secrets,omitempty"`
}

// AgentSecret is one of them.
type AgentSecret struct {
	// Env is the variable that holds the placeholder.
	Env string `json:"env"`
	// From is the live value. TestFrom is what a run that does not serve
	// customers gets in its place: a preview, a dev run, a test or a replay.
	From     SandboxCredentialSecret  `json:"from"`
	TestFrom *SandboxCredentialSecret `json:"test_from,omitempty"`
	// Hosts are the only places the value may go. They are open to the run.
	Hosts []string `json:"hosts"`
	// Headers and Query name where the placeholder is replaced, besides the
	// Authorization header.
	Headers []string `json:"headers,omitempty"`
	Query   []string `json:"query,omitempty"`
}

// AgentSecretMissingValue takes the place of a value that a run may not have,
// so that the host answers as it does to a wrong key.
const AgentSecretMissingValue = "gregale-no-value-for-this-run"

// ParseAgentSecretRef reads "group/KEY".
func ParseAgentSecretRef(ref string) (SandboxCredentialSecret, error) {
	group, key, ok := strings.Cut(ref, "/")
	if !ok || group == "" || ValidateEnvKey(key) != nil {
		return SandboxCredentialSecret{}, fmt.Errorf("%q must be a secret group and a key, such as payments/STRIPE_KEY", ref)
	}
	return SandboxCredentialSecret{Group: group, Key: key}, nil
}

// Groups are the secret group values that e names, each once.
func (e *AgentEgress) Groups() []SandboxCredentialSecret {
	if e == nil {
		return nil
	}
	seen := map[SandboxCredentialSecret]bool{}
	for _, s := range e.Secrets {
		seen[s.From] = true
		if s.TestFrom != nil {
			seen[*s.TestFrom] = true
		}
	}
	return slices.SortedFunc(maps.Keys(seen), func(a, b SandboxCredentialSecret) int {
		return cmp.Or(strings.Compare(a.Group, b.Group), strings.Compare(a.Key, b.Key))
	})
}

// AllowRules are the domain names a run may reach: the listed ones and the
// hosts of the secrets, sorted. None means no network.
func (e *AgentEgress) AllowRules() []string {
	if e == nil {
		return nil
	}
	rules := slices.Clone(e.Allow)
	for _, s := range e.Secrets {
		for _, h := range s.Hosts {
			rules = append(rules, SandboxCredentialHostRule(h))
		}
	}
	slices.Sort(rules)
	return slices.Compact(rules)
}

// Validate checks e and puts its names in order. Its messages use the names
// that the agent's code has.
func (e *AgentEgress) Validate() error {
	if len(e.Allow) > AgentNetworkAllowMax {
		return fmt.Errorf("network.allow has %d names; at most %d are allowed", len(e.Allow), AgentNetworkAllowMax)
	}
	for _, name := range e.Allow {
		if !ValidSandboxEgressRule(name) {
			return fmt.Errorf("network.allow: %q must be a lowercase public domain name, such as api.example.com", name)
		}
	}
	creds := make([]SandboxCredential, 0, len(e.Secrets))
	for _, s := range e.Secrets {
		creds = append(creds, SandboxCredential{Env: s.Env, Hosts: s.Hosts, Secret: &s.From, Headers: s.Headers, Query: s.Query})
		for _, h := range s.Hosts {
			if !ValidSandboxEgressRule(SandboxCredentialHostRule(h)) {
				return fmt.Errorf("secrets.%s.hosts: %q is not a public domain name", s.Env, h)
			}
		}
	}
	if prob := ValidateSandboxCredentials(creds); prob != nil {
		detail := prob.Detail
		for i, s := range e.Secrets {
			detail = strings.ReplaceAll(detail, fmt.Sprintf("credentials[%d]", i), "secrets."+s.Env)
		}
		return errors.New(detail)
	}
	if n := len(e.AllowRules()); n > SandboxEgressRulesMax {
		return fmt.Errorf("network.allow and the hosts of the secrets are %d names; at most %d are allowed", n, SandboxEgressRulesMax)
	}
	slices.Sort(e.Allow)
	e.Allow = slices.Compact(e.Allow)
	slices.SortFunc(e.Secrets, func(a, b AgentSecret) int { return strings.Compare(a.Env, b.Env) })
	return nil
}
