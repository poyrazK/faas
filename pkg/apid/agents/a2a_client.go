package agents

// ADR-20261218143724 slice 5c: the A2A client apid runs for outbound tasks,
// in the handoff delivery pass. It reads the outside agent's card, sends the
// task with JSON-RPC over the egress-guarded client, polls it until it
// ends and cancels it when the handoff is cancelled or expires. Traffic
// leaves from the control plane, not the agent egress gateway (amendment
// 13).
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

const (
	a2aClientTimeout   = 20 * time.Second
	a2aWellKnownCard   = "/.well-known/agent-card.json"
	a2aRemoteTaskIDMax = 400
)

// a2aOutboundStore is the store surface of outbound tasks.
type a2aOutboundStore interface {
	A2ARemoteForTask(ctx context.Context, remoteID string) (agentstore.A2ARemoteSecret, error)
	MarkA2ARemoteChanged(ctx context.Context, remoteID, digest string, now time.Time) error
	AcceptA2AOutbound(ctx context.Context, id, taskID, remoteState string, pollAt, now time.Time) (agentstore.Handoff, error)
	FinishA2AOutbound(ctx context.Context, senderAccount, id, state string, result []byte, taskID, remoteState string, now time.Time) (agentstore.Handoff, error)
	SetA2AOutboundPoll(ctx context.Context, id, remoteState string, pollAt time.Time) error
	AskA2AOutbound(ctx context.Context, r agentstore.Handoff, taskID, remoteState, key string, question []byte, pollAt, now time.Time) (agentstore.Handoff, error)
	ClaimA2AOutbound(ctx context.Context, now, leaseUntil time.Time, limit int32) ([]agentstore.Handoff, error)
	RetryHandoffDelivery(ctx context.Context, claimed agentstore.Handoff, retryAt time.Time) error
	ClaimA2AOutboundPolls(ctx context.Context, now, leaseUntil time.Time, limit int32) ([]agentstore.Handoff, error)
	RetryA2AOutboundPoll(ctx context.Context, claimed agentstore.Handoff, retryAt time.Time) error
}

var _ a2aOutboundStore = (*agentstore.Store)(nil)

func (h *Handler) a2aClient() *http.Client {
	if h.A2AClient != nil {
		return h.A2AClient
	}
	c := *webhookout.SharedHTTPClient()
	c.Timeout = a2aClientTimeout
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// a2aRemoteURL checks a card, endpoint or token URL: https (http only where
// loopback egress is allowed, for tests), a host, no credentials.
func a2aRemoteURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 2048 && u.Host != "" && u.User == nil && u.Fragment == "" &&
		(u.Scheme == "https" || u.Scheme == "http" && oci.EgressAllowLoopbackFromEnv())
}

// a2aCardURL is where the card is read: the URL as given, or the
// well-known path when it names only a host.
func a2aCardURL(raw string) string {
	u, err := url.Parse(raw)
	if err == nil && (u.Path == "" || u.Path == "/") && u.RawQuery == "" {
		u.Path = a2aWellKnownCard
		return u.String()
	}
	return raw
}

// a2aSchemeOffer is one security scheme of an outside card that Gregale
// can satisfy.
type a2aSchemeOffer struct {
	Scheme, Header, TokenURL, Scopes string
}

// a2aRemoteCardInfo is what an outside card says about calling it.
type a2aRemoteCardInfo struct {
	agentstore.A2ARemoteCard
	// Schemes are the card's supported security schemes; Unsupported names
	// the ones Gregale cannot send. Required is whether the card asks for
	// any credential at all.
	Schemes     []a2aSchemeOffer
	Unsupported []string
	Required    bool
	// Streaming is the card's capabilities.streaming (slice 5c-2).
	Streaming bool
}

type a2aOutsideCard struct {
	Name                string `json:"name"`
	SupportedInterfaces []struct {
		URL             string `json:"url"`
		ProtocolBinding string `json:"protocolBinding"`
		ProtocolVersion string `json:"protocolVersion"`
	} `json:"supportedInterfaces"`
	Skills []struct {
		ID string `json:"id"`
	} `json:"skills"`
	SecuritySchemes map[string]struct {
		APIKey *struct {
			Location string `json:"location"`
			Name     string `json:"name"`
		} `json:"apiKeySecurityScheme"`
		HTTP *struct {
			Scheme string `json:"scheme"`
		} `json:"httpAuthSecurityScheme"`
		OAuth2 *struct {
			Flows struct {
				ClientCredentials *struct {
					TokenURL string            `json:"tokenUrl"`
					Scopes   map[string]string `json:"scopes"`
				} `json:"clientCredentials"`
			} `json:"flows"`
		} `json:"oauth2SecurityScheme"`
	} `json:"securitySchemes"`
	SecurityRequirements []json.RawMessage `json:"securityRequirements"`
	Capabilities         struct {
		Streaming bool `json:"streaming"`
	} `json:"capabilities"`
}

// fetchA2ACard reads and pins an outside agent's card. The digest is of
// its canonical JSON (keys sorted), so formatting changes do not count as
// a change.
func (h *Handler) fetchA2ACard(ctx context.Context, cardURL string) (a2aRemoteCardInfo, error) {
	var info a2aRemoteCardInfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a2aCardURL(cardURL), nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("A2A-Version", a2aVersion)
	resp, err := h.a2aClient().Do(req)
	if err != nil {
		return info, fmt.Errorf("read the agent card: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("read the agent card: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, api.AgentA2ACardMaxBytes+1))
	if err != nil {
		return info, fmt.Errorf("read the agent card: %w", err)
	}
	if len(raw) > api.AgentA2ACardMaxBytes {
		return info, fmt.Errorf("the agent card is larger than %d bytes", api.AgentA2ACardMaxBytes)
	}
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return info, errors.New("the agent card is not JSON")
	}
	if _, ok := generic.(map[string]any); !ok {
		return info, errors.New("the agent card is not a JSON object")
	}
	canonical, err := json.Marshal(generic)
	if err != nil {
		return info, err
	}
	sum := sha256.Sum256(canonical)
	info.JSON, info.Digest = canonical, hex.EncodeToString(sum[:])
	var card a2aOutsideCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return info, fmt.Errorf("the agent card does not follow A2A 1.0: %w", err)
	}
	for _, i := range card.SupportedInterfaces {
		if strings.EqualFold(i.ProtocolBinding, "JSONRPC") && (i.ProtocolVersion == "" || strings.HasPrefix(i.ProtocolVersion, "1.")) && a2aRemoteURL(i.URL) {
			info.EndpointURL = i.URL
			break
		}
	}
	if info.EndpointURL == "" {
		return info, errors.New("the agent card offers no A2A 1.0 JSON-RPC interface at an https URL")
	}
	for _, s := range card.Skills {
		if s.ID != "" && len(info.Skills) < 64 {
			info.Skills = append(info.Skills, s.ID)
		}
	}
	info.Required = len(card.SecurityRequirements) > 0
	info.Streaming = card.Capabilities.Streaming
	for name, s := range card.SecuritySchemes {
		switch {
		case s.APIKey != nil && strings.EqualFold(s.APIKey.Location, "header") && s.APIKey.Name != "":
			info.Schemes = append(info.Schemes, a2aSchemeOffer{Scheme: agentstore.A2AAuthAPIKey, Header: s.APIKey.Name})
		case s.HTTP != nil && strings.EqualFold(s.HTTP.Scheme, "bearer"):
			info.Schemes = append(info.Schemes, a2aSchemeOffer{Scheme: agentstore.A2AAuthBearer})
		case s.OAuth2 != nil && s.OAuth2.Flows.ClientCredentials != nil && a2aRemoteURL(s.OAuth2.Flows.ClientCredentials.TokenURL):
			cc := s.OAuth2.Flows.ClientCredentials
			scopes := make([]string, 0, len(cc.Scopes))
			for sc := range cc.Scopes {
				scopes = append(scopes, sc)
			}
			info.Schemes = append(info.Schemes, a2aSchemeOffer{Scheme: agentstore.A2AAuthClientCredentials, TokenURL: cc.TokenURL,
				Scopes: strings.Join(sortedStrings(scopes), " ")})
		default:
			info.Unsupported = append(info.Unsupported, name)
		}
	}
	return info, nil
}

func sortedStrings(v []string) []string {
	for i := 1; i < len(v); i++ {
		for j := i; j > 0 && v[j] < v[j-1]; j-- {
			v[j], v[j-1] = v[j-1], v[j]
		}
	}
	return v
}

// a2aTokenCache holds OAuth client-credentials tokens per allowance and
// credential, in memory; a restart fetches new ones.
type a2aTokenCache struct {
	mu     sync.Mutex
	tokens map[string]a2aCachedToken
}

// a2aCredential fills the credential of a remote that names a secret
// group value: secretd opens it for this one call (amendment 14). A value
// secretd refuses ends the task; secretd being away is retried.
func (h *Handler) a2aCredential(ctx context.Context, r agentstore.A2ARemoteSecret) (agentstore.A2ARemoteSecret, error) {
	if r.SecretGroup == "" {
		r.Secret = bytes.Clone(r.Secret)
		return r, nil
	}
	if h.OpenA2ACredential == nil {
		return r, &a2aRemoteRefusal{reason: "secret group credentials for outside agents are not on for this control plane", auth: true}
	}
	value, err := h.OpenA2ACredential(ctx, r.SecretAccount, r.SecretGroup, r.SecretKey, r.ID)
	var refused *A2ACredentialRefused
	if errors.As(err, &refused) {
		return r, &a2aRemoteRefusal{reason: fmt.Sprintf("the credential secret %s/%s cannot be sent: %s", r.SecretGroup, r.SecretKey, refused.Reason), auth: true}
	}
	if err != nil {
		return r, err
	}
	r.Secret = value
	return r, nil
}

type a2aCachedToken struct {
	token   string
	expires time.Time
}

func (h *Handler) a2aAuthorize(ctx context.Context, req *http.Request, r agentstore.A2ARemoteSecret) error {
	switch r.AuthScheme {
	case agentstore.A2AAuthAPIKey:
		req.Header.Set(r.AuthHeader, string(r.Secret))
	case agentstore.A2AAuthBearer:
		req.Header.Set("Authorization", "Bearer "+string(r.Secret))
	case agentstore.A2AAuthClientCredentials:
		token, err := h.a2aClientToken(ctx, r)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return nil
}

func a2aTokenKey(r agentstore.A2ARemoteSecret) string {
	sum := sha256.Sum256(append([]byte(r.ID+"\n"+r.TokenURL+"\n"+r.ClientID+"\n"+r.Scopes+"\n"), r.Secret...))
	return hex.EncodeToString(sum[:])
}

// dropA2AToken forgets a cached token the outside agent refused.
func (h *Handler) dropA2AToken(token string) {
	h.a2aTokens.mu.Lock()
	defer h.a2aTokens.mu.Unlock()
	for key, t := range h.a2aTokens.tokens {
		if t.token == token {
			delete(h.a2aTokens.tokens, key)
		}
	}
}

// a2aClientToken gets a client-credentials token from the allowance's
// token endpoint (client_secret_basic), cached until a minute before it
// expires.
func (h *Handler) a2aClientToken(ctx context.Context, r agentstore.A2ARemoteSecret) (string, error) {
	key := a2aTokenKey(r)
	now := h.now()
	h.a2aTokens.mu.Lock()
	if t, ok := h.a2aTokens.tokens[key]; ok && now.Before(t.expires) {
		h.a2aTokens.mu.Unlock()
		return t.token, nil
	}
	h.a2aTokens.mu.Unlock()
	form := url.Values{"grant_type": {"client_credentials"}}
	if r.Scopes != "" {
		form.Set("scope", r.Scopes)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(r.ClientID), url.QueryEscape(string(r.Secret)))
	resp, err := h.a2aClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("token endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	// Only a 4xx refuses the credentials. An overloaded or broken token
	// endpoint is retried like the agent itself.
	switch {
	case resp.StatusCode == http.StatusOK:
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
			return "", fmt.Errorf("the outside agent's token endpoint answered no token: %w", err)
		}
		if out.AccessToken == "" {
			return "", errors.New("the outside agent's token endpoint answered no token")
		}
	case resp.StatusCode < 400 || resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout:
		return "", fmt.Errorf("the outside agent's token endpoint answered HTTP %d", resp.StatusCode)
	default:
		return "", &a2aRemoteRefusal{reason: fmt.Sprintf("the outside agent's token endpoint refused the client credentials (HTTP %d)", resp.StatusCode), auth: true}
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 || ttl > time.Hour {
		ttl = time.Hour
	}
	h.a2aTokens.mu.Lock()
	if h.a2aTokens.tokens == nil {
		h.a2aTokens.tokens = map[string]a2aCachedToken{}
	}
	if len(h.a2aTokens.tokens) > 4096 {
		clear(h.a2aTokens.tokens)
	}
	h.a2aTokens.tokens[key] = a2aCachedToken{token: out.AccessToken, expires: now.Add(ttl - time.Minute)}
	h.a2aTokens.mu.Unlock()
	return out.AccessToken, nil
}

// a2aRemoteRefusal is a refusal of one call by the outside agent: a
// JSON-RPC error, an HTTP 4xx, or a credential it does not take. It ends a
// task that is being offered; a task the agent already took ends only when
// that agent says it is gone. Anything else is retried until the handoff's
// deadline.
type a2aRemoteRefusal struct {
	reason string
	code   int
	// auth marks a refused credential, which a person can put right.
	auth bool
}

func (e *a2aRemoteRefusal) Error() string { return e.reason }

const (
	a2aCodeInternal     = -32603
	a2aCodeTaskNotFound = -32001
)

// a2aTaskGone reports whether a failed status check means the outside agent
// no longer has the task.
func a2aTaskGone(err error) (string, bool) {
	var refusal *a2aRemoteRefusal
	if errors.As(err, &refusal) && refusal.code == a2aCodeTaskNotFound {
		return refusal.reason, true
	}
	return "", false
}

// a2aRequest builds one authorized JSON-RPC request to the outside agent.
func (h *Handler) a2aRequest(ctx context.Context, r agentstore.A2ARemoteSecret, method string, params any, accept string) (*http.Request, error) {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.EndpointURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", accept)
	req.Header.Set("A2A-Version", a2aVersion)
	if r, err = h.a2aCredential(ctx, r); err != nil {
		return nil, err
	}
	defer clear(r.Secret)
	if err := h.a2aAuthorize(ctx, req, r); err != nil {
		return nil, err
	}
	return req, nil
}

// a2aDo sends one JSON-RPC request. A 401 to an OAuth token gets one
// more try with a new token: the old one may have been revoked, or have
// lived shorter than its issuer said.
func (h *Handler) a2aDo(ctx context.Context, r agentstore.A2ARemoteSecret, method string, params any) (*http.Response, error) {
	for again := true; ; again = false {
		req, err := h.a2aRequest(ctx, r, method, params, "application/json")
		if err != nil {
			return nil, err
		}
		resp, err := h.a2aClient().Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusUnauthorized || r.AuthScheme != agentstore.A2AAuthClientCredentials {
			return resp, nil
		}
		h.dropA2AToken(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "))
		if !again {
			return resp, nil
		}
		_ = resp.Body.Close()
	}
}

// a2aCall makes one JSON-RPC call to the outside agent.
func (h *Handler) a2aCall(ctx context.Context, r agentstore.A2ARemoteSecret, method string, params any, out any) error {
	resp, err := h.a2aDo(ctx, r, method, params)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode >= 500:
		return fmt.Errorf("the outside agent answered HTTP %d", resp.StatusCode)
	case resp.StatusCode >= 300:
		return &a2aRemoteRefusal{reason: fmt.Sprintf("the outside agent refused the call (HTTP %d)", resp.StatusCode),
			auth: resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden}
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, api.AgentA2AResponseMaxBytes)).Decode(&envelope); err != nil {
		return fmt.Errorf("the outside agent's answer is not JSON-RPC: %w", err)
	}
	if envelope.Error != nil && envelope.Error.Code == a2aCodeInternal {
		return fmt.Errorf("the outside agent answered an internal error: %s", truncateUTF8(envelope.Error.Message, 300))
	}
	if envelope.Error != nil {
		return &a2aRemoteRefusal{reason: fmt.Sprintf("the outside agent answered error %d: %s", envelope.Error.Code, truncateUTF8(envelope.Error.Message, 300)),
			code: envelope.Error.Code}
	}
	if len(envelope.Result) == 0 {
		return errors.New("the outside agent's answer has no result")
	}
	return json.Unmarshal(envelope.Result, out)
}

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8Start(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// a2aRemoteAnswer is a SendMessage result: a task, or a direct message.
type a2aRemoteAnswer struct {
	Task    *a2aTask    `json:"task"`
	Message *a2aMessage `json:"message"`
}

// a2aOutboundMessage is the task as the outside agent receives it: the
// handoff's task text and its context as a data part. messageId is the
// handoff id, so a resent message is the same message.
func a2aOutboundMessage(r agentstore.Handoff) (a2aSendParams, []string, error) {
	var t handoffTask
	if err := json.Unmarshal(r.Request, &t); err != nil {
		return a2aSendParams{}, nil, err
	}
	m := a2aMessage{MessageID: r.ID, Role: "ROLE_USER", Parts: []a2aPart{textPart(t.Task)}}
	if len(t.Context) > 0 {
		data, err := json.Marshal(t.Context)
		if err != nil {
			return a2aSendParams{}, nil, err
		}
		m.Parts = append(m.Parts, a2aPart{Data: data})
	}
	p := a2aSendParams{Message: m}
	if t.Skill != "" {
		skill, _ := json.Marshal(t.Skill)
		p.Metadata = map[string]json.RawMessage{"skill": skill}
	}
	return p, t.SendFiles, nil
}

// a2aCompletedResult stores the files a completed outside task returned and
// builds the handoff's result.
func (h *Handler) a2aCompletedResult(ctx context.Context, r agentstore.Handoff, message []a2aPart, artifacts []a2aArtifact) ([]byte, error) {
	parts := append([]a2aPart{}, message...)
	for _, a := range artifacts {
		parts = append(parts, a.Parts...)
	}
	files, skipped, err := h.storeA2AReturnedFiles(ctx, r, parts)
	if err != nil {
		return nil, err
	}
	return a2aOutboundResult(parts, files, skipped)
}

func (h *Handler) a2aPollAt(r agentstore.Handoff, now time.Time) time.Time {
	if now.Sub(r.CreatedAt) < api.AgentA2AOutboundPollFastWindowSeconds*time.Second {
		return now.Add(api.AgentA2AOutboundPollFastSeconds * time.Second)
	}
	return now.Add(api.AgentA2AOutboundPollSlowSeconds * time.Second)
}

// deliverA2AOutbound sends a pending outbound task, or tells the sending
// thread of a transition and cancels the outside task when the handoff
// ended on this side.
func (h *Handler) deliverA2AOutbound(ctx context.Context, r agentstore.Handoff) error {
	store, ok := h.Store.(a2aOutboundStore)
	if !ok {
		return errors.New("outbound a2a unavailable")
	}
	if (r.State == agentstore.HandoffCancelled || r.State == agentstore.HandoffExpired) && r.Recipient.CallID != "" && !a2aRemoteEnded(r.RemoteState) {
		h.cancelA2AOutbound(ctx, store, r)
	}
	// A revoked or paused sending thread sends nothing outside.
	sender, err := h.liveHandoffParty(ctx, r.Sender)
	if err != nil {
		return err
	}
	if r.State == agentstore.HandoffPending {
		return h.sendA2AOutbound(ctx, store, r)
	}
	if r.State == agentstore.HandoffAccepted && r.Answered > r.AnswersDelivered {
		return h.sendA2AOutboundAnswer(ctx, store, r)
	}
	body, err := handoffBody(r, "")
	if err != nil {
		return err
	}
	if r.State == agentstore.HandoffAccepted && r.InputTurns > r.Answered {
		// The outside agent's question: one event per turn.
		if problem := h.admit(ctx, sender); problem != nil {
			return errors.New(problem.Title)
		}
		if problem := h.publishSubscriptionEvent(ctx, sender, "handoff-"+r.ID, r.Sender.CallID, fmt.Sprintf("question-%d", r.InputTurns), body); problem != nil {
			return errors.New(problem.Title)
		}
		return nil
	}
	return h.notifyHandoff(ctx, sender, r, r.Sender.CallID, body)
}

// sendA2AOutboundAnswer sends the sending thread's answer into the outside
// task (slice 5c-2). messageId names the handoff and turn, so a resend is
// the same message.
func (h *Handler) sendA2AOutboundAnswer(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff) error {
	inputs, ok := h.Store.(a2aInputStore)
	if !ok {
		return errors.New("a2a input unavailable")
	}
	remote, err := store.A2ARemoteForTask(ctx, r.Remote)
	if err != nil {
		return err
	}
	if !remote.RevokedAt.IsZero() && remote.RevokedAt.Year() > 1 {
		return nil // the next read cancels it
	}
	var answer handoffTask
	if err := json.Unmarshal(r.Answer, &answer); err != nil {
		return err
	}
	m := a2aMessage{MessageID: fmt.Sprintf("%s-answer-%d", r.ID, r.Answered), TaskID: r.Recipient.CallID, Role: "ROLE_USER",
		Parts: []a2aPart{textPart(answer.Task)}}
	if len(answer.Context) > 0 {
		data, err := json.Marshal(answer.Context)
		if err != nil {
			return err
		}
		m.Parts = append(m.Parts, a2aPart{Data: data})
	}
	var out a2aRemoteAnswer
	err = h.a2aCall(ctx, remote, "SendMessage", map[string]any{"message": m, "configuration": map[string]any{"returnImmediately": true}}, &out)
	// A refused credential does not end a task the agent already took: the
	// answer is sent again until the credential works or the deadline.
	var refusal *a2aRemoteRefusal
	if errors.As(err, &refusal) && !refusal.auth {
		return h.declineA2AOutbound(ctx, store, r, r.Recipient.CallID, r.RemoteState, refusal.reason)
	}
	if err != nil {
		return err
	}
	if err := inputs.MarkA2AAnswerDelivered(ctx, r.ID, r.Answered); err != nil {
		return err
	}
	r.AnswersDelivered = r.Answered
	if out.Task != nil && out.Task.ID == r.Recipient.CallID {
		if err := h.applyA2ARemoteTask(ctx, store, r, *out.Task); err != nil {
			return err
		}
		if !a2aRemoteEnded(out.Task.Status.State) {
			h.followA2AStream(ctx, remote, r)
		}
		return nil
	}
	return store.SetA2AOutboundPoll(ctx, r.ID, r.RemoteState, h.now().Add(api.AgentA2AOutboundPollFastSeconds*time.Second))
}

func a2aRemoteEnded(state string) bool {
	switch state {
	case "TASK_STATE_COMPLETED", "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED":
		return true
	}
	return false
}

// sendA2AOutbound checks the pinned card, then sends the task. A changed
// card or a refusal ends the handoff as declined; a transient failure
// leaves it for the next pass.
func (h *Handler) sendA2AOutbound(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff) error {
	now := h.now()
	remote, err := store.A2ARemoteForTask(ctx, r.Remote)
	if err != nil {
		return err
	}
	if !remote.RevokedAt.IsZero() && remote.RevokedAt.Year() > 1 {
		return nil // the next read cancels it
	}
	card, err := h.fetchA2ACard(ctx, remote.CardURL)
	if err != nil {
		return err
	}
	if card.Digest != remote.CardDigest {
		if err := store.MarkA2ARemoteChanged(ctx, remote.ID, card.Digest, now); err != nil {
			return err
		}
		return h.declineA2AOutbound(ctx, store, r, "", "", agentstore.ErrA2ARemoteChanged.Error())
	}
	params, files, err := a2aOutboundMessage(r)
	if err != nil {
		return err
	}
	fileParts, err := h.a2aOutboundFileParts(ctx, r, files)
	var refused *a2aRemoteRefusal
	if errors.As(err, &refused) {
		return h.declineA2AOutbound(ctx, store, r, "", "", refused.reason)
	}
	if err != nil {
		return err
	}
	params.Message.Parts = append(params.Message.Parts, fileParts...)
	if err := h.a2aOutboundChain(ctx, r, remote.EndpointURL, &params); err != nil {
		return err
	}
	var answer a2aRemoteAnswer
	err = h.a2aCall(ctx, remote, "SendMessage", map[string]any{"message": params.Message, "metadata": params.Metadata,
		"configuration": map[string]any{"returnImmediately": true}}, &answer)
	var refusal *a2aRemoteRefusal
	if errors.As(err, &refusal) {
		return h.declineA2AOutbound(ctx, store, r, "", "", refusal.reason)
	}
	if err != nil {
		return err
	}
	switch {
	case answer.Task != nil && answer.Task.ID != "" && len(answer.Task.ID) <= a2aRemoteTaskIDMax:
		if err := h.applyA2ARemoteTask(ctx, store, r, *answer.Task); err != nil {
			return err
		}
		if !a2aRemoteEnded(answer.Task.Status.State) {
			r.Recipient.CallID = answer.Task.ID
			h.followA2AStream(ctx, remote, r)
		}
		return nil
	case answer.Message != nil:
		// A direct answer: the work is done in one message.
		result, err := h.a2aCompletedResult(ctx, r, answer.Message.Parts, nil)
		if err != nil {
			return err
		}
		_, err = store.FinishA2AOutbound(ctx, r.Sender.AccountID, r.ID, agentstore.HandoffCompleted, result, "message:"+r.ID, "TASK_STATE_COMPLETED", now)
		return a2aStale(err)
	}
	return h.declineA2AOutbound(ctx, store, r, "", "", "the outside agent answered neither a task nor a message")
}

// a2aStale treats a transition another apid or the sender already made as
// done.
func a2aStale(err error) error {
	if errors.Is(err, agentstore.ErrHandoffConflict) {
		return nil
	}
	return err
}

func (h *Handler) declineA2AOutbound(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff, taskID, remoteState, reason string) error {
	body, err := handoffContent(handoffOutcome{Reason: truncateUTF8(reason, api.AgentHandoffDeclineReasonBytes-3)})
	if err != nil {
		return err
	}
	_, err = store.FinishA2AOutbound(ctx, r.Sender.AccountID, r.ID, agentstore.HandoffDeclined, body, taskID, remoteState, h.now())
	return a2aStale(err)
}

// applyA2ARemoteTask maps the outside task's state onto the handoff.
func (h *Handler) applyA2ARemoteTask(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff, t a2aTask) error {
	now := h.now()
	state := t.Status.State
	switch state {
	case "TASK_STATE_COMPLETED":
		var parts []a2aPart
		if t.Status.Message != nil {
			parts = t.Status.Message.Parts
		}
		result, err := h.a2aCompletedResult(ctx, r, parts, t.Artifacts)
		if err != nil {
			return err
		}
		_, err = store.FinishA2AOutbound(ctx, r.Sender.AccountID, r.ID, agentstore.HandoffCompleted, result, t.ID, state, now)
		return a2aStale(err)
	case "TASK_STATE_FAILED", "TASK_STATE_REJECTED", "TASK_STATE_CANCELED":
		reason := "the outside agent ended the task: " + strings.ToLower(strings.TrimPrefix(state, "TASK_STATE_"))
		if t.Status.Message != nil {
			if text := a2aText(t.Status.Message.Parts); text != "" {
				reason += ": " + text
			}
		}
		final := agentstore.HandoffDeclined
		if state == "TASK_STATE_CANCELED" {
			final = agentstore.HandoffCancelled
		}
		if final == agentstore.HandoffCancelled {
			_, err := store.FinishA2AOutbound(ctx, r.Sender.AccountID, r.ID, final, nil, t.ID, state, now)
			return a2aStale(err)
		}
		return h.declineA2AOutbound(ctx, store, r, t.ID, state, reason)
	case "TASK_STATE_INPUT_REQUIRED":
		return h.askA2AOutbound(ctx, store, r, t)
	case "TASK_STATE_AUTH_REQUIRED":
		// Gregale cannot complete an outside agent's sign-in flow.
		r.Recipient.CallID, r.RemoteState = t.ID, state
		h.cancelA2AOutbound(ctx, store, r)
		return h.declineA2AOutbound(ctx, store, r, t.ID, state, "the outside agent asked for authentication Gregale cannot give it; the task was cancelled")
	}
	if r.State == agentstore.HandoffPending {
		_, err := store.AcceptA2AOutbound(ctx, r.ID, t.ID, state, h.a2aPollAt(r, now), now)
		return h.cancelUnacceptedA2A(ctx, store, r, t.ID, err)
	}
	return store.SetA2AOutboundPoll(ctx, r.ID, state, h.a2aPollAt(r, now))
}

// askA2AOutbound turns the outside agent's input-required state into a
// question to the sending thread (slice 5c-2). A question already asked, or
// already answered while the outside agent catches up, only keeps polling.
func (h *Handler) askA2AOutbound(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff, t a2aTask) error {
	now := h.now()
	state, pollAt := t.Status.State, h.a2aPollAt(r, now)
	var parts []a2aPart
	var messageID string
	if t.Status.Message != nil {
		parts, messageID = t.Status.Message.Parts, t.Status.Message.MessageID
	}
	question := truncateUTF8(a2aText(parts), api.AgentA2AQuestionMaxBytes-3)
	if question == "" {
		question = "(the outside agent asked for more input without a question)"
	}
	key := messageID
	// Without a message ID the key is the text, and the same text may be a
	// new question: it is once the task left input-required after the last
	// answer.
	asked := true
	if key == "" || len(key) > 400 {
		asked = r.RemoteState == state
		sum := sha256.Sum256([]byte(question))
		key = "sha256:" + hex.EncodeToString(sum[:])
	}
	waiting := r.State == agentstore.HandoffAccepted && (r.InputTurns > r.Answered || r.Answered > r.AnswersDelivered || asked && key == r.QuestionKey)
	switch {
	case waiting:
		return store.SetA2AOutboundPoll(ctx, r.ID, state, pollAt)
	case r.InputTurns >= api.AgentA2AInputTurns:
		r.Recipient.CallID, r.RemoteState = t.ID, state
		h.cancelA2AOutbound(ctx, store, r)
		return h.declineA2AOutbound(ctx, store, r, t.ID, state,
			fmt.Sprintf("the outside agent asked more than %d questions; the task was cancelled", api.AgentA2AInputTurns))
	}
	_, err := store.AskA2AOutbound(ctx, r, t.ID, state, key, []byte(question), pollAt, now)
	if r.State == agentstore.HandoffPending {
		return h.cancelUnacceptedA2A(ctx, store, r, t.ID, err)
	}
	return a2aStale(err)
}

// cancelUnacceptedA2A handles the answer to a send whose handoff ended while
// the send was on its way: nothing here knows the outside task's ID yet, so
// it is cancelled now. A task another apid recorded is left alone.
func (h *Handler) cancelUnacceptedA2A(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff, taskID string, err error) error {
	if !errors.Is(err, agentstore.ErrHandoffConflict) {
		return err
	}
	cur, err := h.handoffStore().Handoff(ctx, r.Sender.EventOwner, r.ID, h.now())
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return err
	}
	if err == nil && cur.Recipient.CallID == taskID {
		return nil
	}
	r.Recipient.CallID = taskID
	h.cancelA2AOutbound(ctx, store, r)
	return nil
}

// cancelA2AOutbound asks the outside agent to cancel, once. Its answer does
// not change the handoff, which already ended here.
func (h *Handler) cancelA2AOutbound(ctx context.Context, store a2aOutboundStore, r agentstore.Handoff) {
	remote, err := store.A2ARemoteForTask(ctx, r.Remote)
	if err == nil {
		var t a2aTask
		err = h.a2aCall(ctx, remote, "CancelTask", map[string]any{"id": r.Recipient.CallID}, &t)
	}
	if err != nil {
		h.warn("cancel outside a2a task", "handoff", r.ID, "err", err)
	}
}

func a2aText(parts []a2aPart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.Text != nil && *p.Text != "" {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(*p.Text)
		}
	}
	return b.String()
}

// a2aOutboundResult turns the outside agent's output into the result the
// sending thread reads: the text of its message and artifacts, and the
// first data part, cut to fit a handoff result. File and URL parts are not
// fetched (5c-2); they are counted.
func a2aOutboundResult(parts []a2aPart, stored map[string]string, files int) ([]byte, error) {
	text := a2aText(parts)
	var data json.RawMessage
	for _, p := range parts {
		if len(p.Data) > 0 && data == nil {
			data = p.Data
		}
	}
	for {
		out := map[string]any{}
		if text != "" {
			out["text"] = text
		}
		if data != nil {
			out["data"] = data
		}
		if files > 0 {
			out["files_not_fetched"] = files
		}
		if len(out) == 0 && len(stored) == 0 {
			out["text"] = "(the outside agent returned no text or data)"
		}
		outcome, err := json.Marshal(out)
		if err != nil {
			return nil, err
		}
		body, err := handoffContent(handoffOutcome{Result: outcome, Files: stored})
		if err == nil && len(body) <= 1280 {
			return body, nil
		}
		switch {
		case data != nil:
			data, text = nil, text+"\n(data part dropped: too large)"
		case len(text) > 64:
			text = truncateUTF8(text, len(text)*3/4)
		default:
			return nil, errors.New("outside agent result does not fit")
		}
	}
}
