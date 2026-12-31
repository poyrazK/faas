package api

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// Network and secrets of an agent written in code (ADR-20261226200000 §6).
// A version without AgentEgress runs without a network device.

// AgentEgress is what a run of a version may reach. Everything else is closed.
type AgentEgress struct {
	// AppID is the app that the secret groups are linked to. Gregale sets it.
	AppID string `json:"app_id,omitempty"`
	// Allow holds public domain names. A name opens itself and every name
	// below it, on ports 80 and 443. With a port, such as
	// db.example.com:5432, it opens that TCP port only.
	Allow []string `json:"allow,omitempty"`
	// Secrets are secret group values that requests to their hosts carry. The
	// run sees placeholders, except of the exposed ones.
	Secrets []AgentSecret `json:"secrets,omitempty"`
}

// AgentSecret is one of them.
type AgentSecret struct {
	// Env is the variable that holds the placeholder, or the exposed value.
	Env string `json:"env"`
	// From is the live value. TestFrom is what a run that does not serve
	// customers gets in its place: a preview, a dev run, a test or a replay.
	From     SandboxCredentialSecret  `json:"from"`
	TestFrom *SandboxCredentialSecret `json:"test_from,omitempty"`
	// Exposed puts the value itself into the agent's process, for what no
	// proxy can do: a database password, or a key that signs. It has none of
	// the fields below, as nothing limits where the code sends it.
	Exposed bool `json:"exposed,omitempty"`
	// Hosts are the only places the value may go. They are open to the run.
	Hosts []string `json:"hosts,omitempty"`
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

// Exposed are the secrets whose values the agent's process holds.
func (e *AgentEgress) Exposed() []AgentSecret {
	if e == nil {
		return nil
	}
	var out []AgentSecret
	for _, s := range e.Secrets {
		if s.Exposed {
			out = append(out, s)
		}
	}
	return out
}

// String names the secret as the agent's code does.
func (s AgentSecret) String() string {
	return fmt.Sprintf("%s (%s/%s)", s.Env, s.From.Group, s.From.Key)
}

// ValidAgentExposedValue is a value a process can hold and Gregale can find
// again in what the run writes: UTF-8 without control characters besides line
// breaks and tabs, and not so short that ordinary text holds it.
func ValidAgentExposedValue(v string) bool {
	return len(v) >= SandboxCredentialValueMinBytes && len(v) <= SandboxCredentialValueMaxBytes && utf8.ValidString(v) &&
		!strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 && r != '\n' && r != '\r' && r != '\t' })
}

// AllowRules are the egress rules of a run: the listed names and the hosts of
// the secrets, sorted. None means no network.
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
		if err := validAgentNetworkRule(name); err != nil {
			return fmt.Errorf("network.allow: %q %w", name, err)
		}
	}
	if len(e.Secrets) > SandboxCredentialsMax {
		return fmt.Errorf("secrets: the agent has %d; at most %d are allowed", len(e.Secrets), SandboxCredentialsMax)
	}
	creds := make([]SandboxCredential, 0, len(e.Secrets))
	var brokered []AgentSecret
	names := map[string]bool{}
	for _, s := range e.Secrets {
		if s.Exposed {
			if len(s.Hosts)+len(s.Headers)+len(s.Query) > 0 {
				return fmt.Errorf("secrets.%s is exposed: the agent's code has the value, so hosts, headers and query cannot limit it; remove them", s.Env)
			}
			if prob := validateSandboxCredentialEnv("secrets."+s.Env, SandboxCredential{Env: s.Env}, names); prob != nil {
				return errors.New(prob.Detail)
			}
			continue
		}
		brokered = append(brokered, s)
		creds = append(creds, SandboxCredential{Env: s.Env, Hosts: s.Hosts, Secret: &s.From, Headers: s.Headers, Query: s.Query})
		for _, h := range s.Hosts {
			if !ValidSandboxEgressRule(SandboxCredentialHostRule(h)) {
				return fmt.Errorf("secrets.%s.hosts: %q is not a public domain name", s.Env, h)
			}
		}
	}
	if prob := ValidateSandboxCredentials(creds); prob != nil {
		detail := prob.Detail
		for i, s := range brokered {
			detail = strings.ReplaceAll(detail, fmt.Sprintf("credentials[%d]", i), "secrets."+s.Env)
		}
		return errors.New(detail)
	}
	for _, s := range brokered {
		if names[s.Env] {
			return fmt.Errorf("secrets.%s.env repeats another secret's", s.Env)
		}
	}
	if n := len(e.AllowRules()); n > SandboxEgressRulesMax {
		return fmt.Errorf("network.allow and the hosts of the secrets are %d names; at most %d are allowed", n, SandboxEgressRulesMax)
	}
	slices.Sort(e.Allow)
	e.Allow = slices.Compact(e.Allow)
	slices.SortFunc(e.Secrets, func(a, b AgentSecret) int { return strings.Compare(a.Env, b.Env) })
	return nil
}

// validAgentNetworkRule accepts a public domain name, alone or with a TCP
// port. An address or a range would open hosts the code does not name.
func validAgentNetworkRule(s string) error {
	r, err := ParseSandboxEgressRule(s)
	switch {
	case err != nil:
		return err
	case r.Domain == "" || r.String() != s:
		return errors.New("must be a lowercase public domain name, such as api.example.com")
	case slices.Contains(sandboxEgressWebPorts, r.Port):
		return errors.New("needs no port: a name alone opens ports 80 and 443")
	}
	return nil
}
