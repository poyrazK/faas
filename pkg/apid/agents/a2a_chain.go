package agents

// ADR-20261218143724 slice 5d: the mission chain extension. When a Gregale
// agent sends a task to another Gregale agent over A2A, apid signs the
// chain above the receiving thread (its depth and keyed hashes of the apps
// above it) into the message's metadata. The receiving apid verifies it,
// starts the receiving thread at that depth and refuses loops back. Only
// apid can sign one; a caller that leaves it out starts at depth 1, as an
// outside caller does. It is sent only to Gregale's own A2A URLs.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A2AChainExtension is the extension URI, in the card's
// capabilities.extensions and as the message metadata key.
const A2AChainExtension = "https://gregale.dev/a2a/extensions/mission-chain/v1"

const a2aChainPrefix = "agch1"

type a2aChainClaims struct {
	Aud       string    `json:"aud"`
	Depth     int       `json:"depth"`
	Ancestors []string  `json:"anc"`
	Revisits  bool      `json:"rev,omitempty"`
	Ref       string    `json:"ref,omitempty"`
	Exp       time.Time `json:"exp"`
}

func (s *CallbackSigner) domainMAC(domain, data string) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(domain + "\x00" + data))
	return m.Sum(nil)
}

// A2AChainHash is an app's ancestor form: a version 8 UUID from a keyed
// hash, so a receiving account cannot read the caller's app IDs but every
// apid recognizes its own apps.
func (s *CallbackSigner) A2AChainHash(appID string) string {
	b := s.domainMAC("gregale a2a chain ancestor v1", appID)[:16]
	b[6] = b[6]&0x0f | 0x80
	b[8] = b[8]&0x3f | 0x80
	return uuid.UUID(b).String()
}

// a2aMissionRef is the opaque reference to the caller's mission the
// receiving timeline keeps.
func (s *CallbackSigner) a2aMissionRef(missionID string) string {
	if missionID == "" {
		return ""
	}
	return hex.EncodeToString(s.domainMAC("gregale a2a mission ref v1", missionID)[:16])
}

func (s *CallbackSigner) signA2AChain(c a2aChainClaims) (string, error) {
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := tokenEncoding.EncodeToString(body)
	return a2aChainPrefix + "." + payload + "." + tokenEncoding.EncodeToString(s.domainMAC(a2aChainPrefix, payload)), nil
}

// verifyA2AChain returns the chain a token carries for app, or nil when it
// is missing, forged, expired, for another agent or malformed.
func (s *CallbackSigner) verifyA2AChain(token, app string, now time.Time) *agentstore.A2AChain {
	prefix, rest, ok := strings.Cut(token, ".")
	payload, sig, ok2 := strings.Cut(rest, ".")
	if !ok || !ok2 || prefix != a2aChainPrefix || len(token) > 2048 {
		return nil
	}
	mac, err := tokenEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(mac, s.domainMAC(a2aChainPrefix, payload)) {
		return nil
	}
	body, err := tokenEncoding.DecodeString(payload)
	var c a2aChainClaims
	if err != nil || json.Unmarshal(body, &c) != nil || c.Aud != app || !now.Before(c.Exp) {
		return nil
	}
	out := agentstore.A2AChain{Depth: c.Depth, Ancestors: c.Ancestors, Revisits: c.Revisits, Ref: c.Ref}
	if !agentstore.ValidA2AChain(out) {
		return nil
	}
	return &out
}

// a2aInboundChain reads a message's chain extension.
func (h *Handler) a2aInboundChain(m a2aMessage, app string) *agentstore.A2AChain {
	raw, ok := m.Metadata[A2AChainExtension]
	if !ok || h.Callbacks == nil {
		return nil
	}
	var token string
	if json.Unmarshal(raw, &token) != nil {
		return nil
	}
	return h.Callbacks.verifyA2AChain(token, app, h.now())
}

// gregaleA2AApp is the app a remote's endpoint names when the endpoint is
// Gregale's own A2A URL, else "".
func (h *Handler) gregaleA2AApp(endpoint string) string {
	if h.CallbackBaseURL == "" {
		return ""
	}
	rest, ok := strings.CutPrefix(endpoint, strings.TrimSuffix(h.CallbackBaseURL, "/")+"/v1/a2a/agents/")
	if !ok {
		return ""
	}
	app, _, _ := strings.Cut(rest, "/")
	if app, err := url.PathUnescape(app); err == nil {
		return app
	}
	return ""
}

type a2aChainStore interface {
	A2AChainFor(ctx context.Context, taskID string) (agentstore.A2AChainOut, error)
}

// a2aOutboundChain signs the chain above an outbound task into its
// message, when the remote is a Gregale agent.
func (h *Handler) a2aOutboundChain(ctx context.Context, r agentstore.Handoff, endpoint string, p *a2aSendParams) error {
	app := h.gregaleA2AApp(endpoint)
	s, ok := h.Store.(a2aChainStore)
	if app == "" || !ok || h.Callbacks == nil {
		return nil
	}
	c, err := s.A2AChainFor(ctx, r.ID)
	if err != nil {
		return err
	}
	token, err := h.Callbacks.signA2AChain(a2aChainClaims{Aud: app, Depth: c.Depth, Ancestors: c.Ancestors, Revisits: c.Revisits,
		Ref: h.Callbacks.a2aMissionRef(c.Mission), Exp: h.now().Add(api.AgentA2AChainTokenSeconds * time.Second)})
	if err != nil {
		return err
	}
	raw, err := json.Marshal(token)
	if err != nil {
		return err
	}
	if p.Message.Metadata == nil {
		p.Message.Metadata = map[string]json.RawMessage{}
	}
	p.Message.Metadata[A2AChainExtension] = raw
	return nil
}

// A2AMissionsFunc decides the agent_missions flag for the account that owns
// an A2A agent (slice 5d).
type A2AMissionsFunc func(ctx context.Context, app string) bool
