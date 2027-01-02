package fcvm

// Brokered credentials (ADR-20261208174206 §6): apid seals a session's
// credentials and broker CA to the fleet recipient, bound to the session
// that first held them. vmmd opens them here, registers the values and the
// CA key with the agent egress gateway's proxy, and gives the guest only
// the CA certificate and the placeholders (egress_trust).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ErrCredentialBrokerUnsupported refuses a session with credentials this
// node or its guest cannot broker; it never boots with a value inside.
var ErrCredentialBrokerUnsupported = errors.New("credential_broker_unsupported: this node cannot broker the session's credentials")

// sandboxCredentialsSealedMax is api.SandboxCredentialsSealedPlainMaxBytes.
var sandboxCredentialsSealedMax = api.SandboxCredentialsSealedPlainMaxBytes

// sandboxEgressTrustTimeout bounds egress_trust.
const sandboxEgressTrustTimeout = 10 * time.Second

// sandboxCredentials is an opened credential set: what the proxy gets, and
// what the guest gets.
type sandboxCredentials struct {
	broker *agentproxy.BrokerSpec
	caPEM  string
	env    map[string]string
	// dockerAuths are the registry logins guest-init writes for the
	// session's Docker Engine (ADR-20261207161113 §12).
	dockerAuths []sandboxproto.DockerAuth
	// exposed are the values an agent run's process gets; broker is nil when
	// the set holds nothing else (ADR-20261226200000 §6).
	exposed map[string]string
}

// openSandboxCredentials opens req's sealed credentials; a session without
// any answers nil.
func (m *Manager) openSandboxCredentials(req SandboxWakeRequest) (*sandboxCredentials, error) {
	if len(req.CredentialsSealed) == 0 {
		if req.CredentialsSet != "" {
			return nil, fmt.Errorf("%w: the session's credentials are missing", ErrCredentialBrokerUnsupported)
		}
		return nil, nil
	}
	if req.CredentialsSet == "" {
		return nil, errors.New("fcvm: sealed credentials need their credential set")
	}
	if req.Network != api.SandboxNetworkWeb && req.Network != api.SandboxNetworkRegistries {
		return nil, errors.New("fcvm: only a web or registries session brokers credentials")
	}
	namespace, plain, err := m.openSandboxCredentialsBlob(req)
	if err != nil {
		return nil, err
	}
	var sealed api.SandboxCredentialsSealed
	if err := json.Unmarshal(plain, &sealed); err != nil {
		return nil, fmt.Errorf("%w: decode the credentials: %w", ErrCredentialBrokerUnsupported, err)
	}
	exposed, err := exposedAgentSecrets(req, sealed)
	if err != nil {
		return nil, err
	}
	if len(sealed.Credentials) == 0 {
		if len(exposed) > 0 {
			return &sandboxCredentials{exposed: exposed}, nil
		}
		// Only typed credentials (ADR-20261124075005 amendment 27 §2): no
		// broker, no CA, nothing for the guest until a type_secret action.
		if len(sealed.Typed) == 0 {
			return nil, fmt.Errorf("%w: the sealed credentials hold none", ErrCredentialBrokerUnsupported)
		}
		return nil, nil
	}
	if !m.agentEgressOn() || m.agentEgress.cfg.Proxy == nil {
		return nil, fmt.Errorf("%w: no agent egress proxy", ErrCredentialBrokerUnsupported)
	}
	spec := &agentproxy.BrokerSpec{CACertPEM: sealed.CACertPEM, CAKeyPEM: sealed.CAKeyPEM}
	env := make(map[string]string, len(sealed.Credentials))
	var dockerAuths []sandboxproto.DockerAuth
	if p := sealed.Packages; p != nil {
		spec.Packages = &packagefirewall.Policy{Malware: packagefirewall.Mode(p.Malware), MinAgeDays: p.MinAgeDays,
			AgeExempt: p.AgeExempt, Deny: p.Deny}
	}
	for i, c := range sealed.Credentials {
		if c.Requires != "" {
			// Markers come first. The proxy must know the rules too
			// (ADR-20261224200000 §7, ADR-20270101150000 §5); NewBroker below
			// refuses a repeated one, and package rules without theirs.
			if i != len(spec.Credentials) || i > 0 && spec.Credentials[i-1].Requires == "" ||
				c.Requires != api.SandboxRequestRulesFeature && c.Requires != api.SandboxPackageRulesFeature {
				return nil, fmt.Errorf("%w: the credentials need %q", ErrCredentialBrokerUnsupported, c.Requires)
			}
			spec.Credentials = append(spec.Credentials, agentproxy.BrokerCredential{Requires: c.Requires})
			continue
		}
		// An npm token, a forward and rules leave nothing in the guest.
		hidden := c.Use == api.SandboxCredentialUseNPM || c.Use == api.SandboxCredentialUseForward || c.Use == api.SandboxCredentialUseRules
		// A registry credential has no variable: its placeholder goes into
		// the Docker config instead.
		registry := c.DockerRegistry != ""
		if !api.ValidSandboxCredentialPlaceholder(c.Placeholder) || !hidden && registry == (c.Env != "") || hidden && (registry || c.Env != "") || registry && c.DockerUsername == "" {
			return nil, fmt.Errorf("%w: a credential has no placeholder, or not exactly one of a variable and a registry login", ErrCredentialBrokerUnsupported)
		}
		value := c.Value
		if len(c.ValueSealed) > 0 {
			// A secret group value secretd sealed on its own
			// (ADR-20261208174206 §4), to the same namespace.
			ns, v, err := secretbox.OpenBytesMulti(m.hostIdentities, c.ValueSealed)
			if err != nil || ns != namespace || len(v) == 0 {
				return nil, fmt.Errorf("%w: a secret group credential is not this session's", ErrCredentialBrokerUnsupported)
			}
			value = string(v)
		}
		if registry {
			dockerAuths = append(dockerAuths, sandboxproto.DockerAuth{Registry: c.DockerRegistry, Username: c.DockerUsername,
				Placeholder: c.Placeholder, Hosts: c.Hosts})
		} else if !hidden {
			env[c.Env] = c.Placeholder
		}
		maps.Copy(env, c.Vars)
		name := c.Env
		if name == "" {
			name = c.Use + c.DockerRegistry
		}
		spec.Credentials = append(spec.Credentials, agentproxy.BrokerCredential{Placeholder: c.Placeholder, Value: value,
			Hosts: c.Hosts, Headers: c.Headers, Query: c.Query, Name: name, Use: c.Use, Allow: c.Allow, URL: c.URL})
	}
	// Check here what the proxy would refuse, so a bad blob fails before boot.
	if _, err := agentproxy.NewBroker(*spec, nil); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentialBrokerUnsupported, err)
	}
	return &sandboxCredentials{broker: spec, caPEM: sealed.CACertPEM, env: env, dockerAuths: dockerAuths, exposed: exposed}, nil
}

// exposedAgentSecrets are the values sealed for an agent run's own process. A
// sandbox session never gets one.
func exposedAgentSecrets(req SandboxWakeRequest, sealed api.SandboxCredentialsSealed) (map[string]string, error) {
	if len(sealed.Exposed) == 0 {
		return nil, nil
	}
	if !req.agentRun {
		return nil, fmt.Errorf("%w: only an agent run takes exposed values", ErrCredentialBrokerUnsupported)
	}
	out := make(map[string]string, len(sealed.Exposed))
	for _, e := range sealed.Exposed {
		if e.Env == "" || !api.ValidAgentExposedValue(e.Value) {
			return nil, fmt.Errorf("%w: an exposed value cannot be used", ErrCredentialBrokerUnsupported)
		}
		out[e.Env] = e.Value
	}
	return out, nil
}

// installSandboxEgressTrust gives the guest the CA and the placeholders. A
// guest-init from before egress_trust refuses it, and the session must not
// run without it.
func installSandboxEgressTrust(ctx context.Context, dialer SandboxDialer, instance string, creds *sandboxCredentials) error {
	trustCtx, cancel := context.WithTimeout(ctx, sandboxEgressTrustTimeout)
	defer cancel()
	conn, err := dialer.DialSandbox(trustCtx, instance)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCredentialBrokerUnsupported, err)
	}
	defer func() { _ = conn.Close() }()
	var res sandboxproto.EgressTrustResult
	if err := sandboxproto.Do(trustCtx, conn, sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: creds.caPEM, Env: creds.env,
		DockerAuths: creds.dockerAuths},
		func(uint32, []byte) error { return nil }, &res); err != nil {
		return fmt.Errorf("%w: egress_trust: %w", ErrCredentialBrokerUnsupported, err)
	}
	return nil
}

// openSandboxCredentialsBlob opens req's sealed credentials and checks they
// are its credential set's.
func (m *Manager) openSandboxCredentialsBlob(req SandboxWakeRequest) (string, []byte, error) {
	if len(m.hostIdentities) == 0 {
		return "", nil, fmt.Errorf("%w: no fleet identity", ErrCredentialBrokerUnsupported)
	}
	namespace, plain, err := secretbox.OpenBytesMulti(m.hostIdentities, req.CredentialsSealed)
	if err != nil {
		return "", nil, fmt.Errorf("%w: open the credentials: %w", ErrCredentialBrokerUnsupported, err)
	}
	if namespace != api.SandboxCredentialsNamespace(req.CredentialsSet) || len(plain) == 0 || len(plain) > sandboxCredentialsSealedMax {
		clear(plain)
		return "", nil, fmt.Errorf("%w: the sealed credentials are not this session's", ErrCredentialBrokerUnsupported)
	}
	return namespace, plain, nil
}

// ErrTypedCredentialUnknown is a type_secret action naming no typed
// credential of its session.
var ErrTypedCredentialUnknown = errors.New("the session has no typed credential of that name")

// SandboxTypedCredential opens the session's typed credential name
// (ADR-20261124075005 amendment 27 §2) for one type_secret action: its
// value, or a TOTP seed's code at now, and the sites it may be typed into.
// Nothing of it is kept.
func (m *Manager) SandboxTypedCredential(req SandboxWakeRequest, name string, now time.Time) (value string, sites []string, code bool, err error) {
	if len(req.CredentialsSealed) == 0 || req.CredentialsSet == "" {
		return "", nil, false, ErrTypedCredentialUnknown
	}
	namespace, plain, err := m.openSandboxCredentialsBlob(req)
	if err != nil {
		return "", nil, false, err
	}
	defer clear(plain)
	var sealed api.SandboxCredentialsSealed
	if err := json.Unmarshal(plain, &sealed); err != nil {
		return "", nil, false, fmt.Errorf("%w: decode the credentials: %w", ErrCredentialBrokerUnsupported, err)
	}
	for _, c := range sealed.Typed {
		if c.Name != name {
			continue
		}
		value = c.Value
		if len(c.ValueSealed) > 0 {
			ns, v, err := secretbox.OpenBytesMulti(m.hostIdentities, c.ValueSealed)
			if err != nil || ns != namespace || len(v) == 0 {
				return "", nil, false, fmt.Errorf("%w: a secret group credential is not this session's", ErrCredentialBrokerUnsupported)
			}
			value = string(v)
			clear(v)
		}
		if c.TOTP {
			code, ok := api.SandboxTOTPCode(value, now)
			if !ok {
				return "", nil, false, fmt.Errorf("typed credential %s is not a TOTP seed", name)
			}
			value = code
		}
		if !api.ValidSandboxTypedCredentialValue(value) || len(c.Hosts) == 0 {
			return "", nil, false, fmt.Errorf("typed credential %s cannot be typed: its value is not printable ASCII", name)
		}
		return value, c.Hosts, c.TOTP, nil
	}
	return "", nil, false, ErrTypedCredentialUnknown
}
