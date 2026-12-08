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
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ErrCredentialBrokerUnsupported refuses a session with credentials this
// node or its guest cannot broker; it never boots with a value inside.
var ErrCredentialBrokerUnsupported = errors.New("credential_broker_unsupported: this node cannot broker the session's credentials")

// sandboxCredentialsSealedMax bounds the sealed blob's plaintext: a CA and
// SandboxCredentialsMax values with their hosts.
const sandboxCredentialsSealedMax = 192 << 10

// sandboxEgressTrustTimeout bounds egress_trust.
const sandboxEgressTrustTimeout = 10 * time.Second

// sandboxCredentials is an opened credential set: what the proxy gets, and
// what the guest gets.
type sandboxCredentials struct {
	broker *agentproxy.BrokerSpec
	caPEM  string
	env    map[string]string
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
	if !m.agentEgressOn() || m.agentEgress.cfg.Proxy == nil || len(m.hostIdentities) == 0 {
		return nil, fmt.Errorf("%w: no agent egress proxy or fleet identity", ErrCredentialBrokerUnsupported)
	}
	namespace, plain, err := secretbox.OpenBytesMulti(m.hostIdentities, req.CredentialsSealed)
	if err != nil {
		return nil, fmt.Errorf("%w: open the credentials: %w", ErrCredentialBrokerUnsupported, err)
	}
	if namespace != api.SandboxCredentialsNamespace(req.CredentialsSet) || len(plain) == 0 || len(plain) > sandboxCredentialsSealedMax {
		return nil, fmt.Errorf("%w: the sealed credentials are not this session's", ErrCredentialBrokerUnsupported)
	}
	var sealed api.SandboxCredentialsSealed
	if err := json.Unmarshal(plain, &sealed); err != nil {
		return nil, fmt.Errorf("%w: decode the credentials: %w", ErrCredentialBrokerUnsupported, err)
	}
	spec := &agentproxy.BrokerSpec{CACertPEM: sealed.CACertPEM, CAKeyPEM: sealed.CAKeyPEM}
	env := make(map[string]string, len(sealed.Credentials))
	for _, c := range sealed.Credentials {
		if !api.ValidSandboxCredentialPlaceholder(c.Placeholder) || c.Env == "" {
			return nil, fmt.Errorf("%w: a credential has no placeholder or variable", ErrCredentialBrokerUnsupported)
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
		env[c.Env] = c.Placeholder
		spec.Credentials = append(spec.Credentials, agentproxy.BrokerCredential{Placeholder: c.Placeholder, Value: value,
			Hosts: c.Hosts, Headers: c.Headers, Query: c.Query})
	}
	// Check here what the proxy would refuse, so a bad blob fails before boot.
	if _, err := agentproxy.NewBroker(*spec, nil); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCredentialBrokerUnsupported, err)
	}
	return &sandboxCredentials{broker: spec, caPEM: sealed.CACertPEM, env: env}, nil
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
	if err := sandboxproto.Do(trustCtx, conn, sandboxproto.Request{Op: sandboxproto.OpEgressTrust, EgressCA: creds.caPEM, Env: creds.env},
		func(uint32, []byte) error { return nil }, &res); err != nil {
		return fmt.Errorf("%w: egress_trust: %w", ErrCredentialBrokerUnsupported, err)
	}
	return nil
}
