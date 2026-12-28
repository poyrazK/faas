package agents

// ADR-20261218143724 slice 5c: a calling organization's allowances for
// outside A2A agents, managed by its owners and admins under
// /v1/orgs/{slug}/agent-remotes.
import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type a2aRemoteStore interface {
	CreateA2ARemote(ctx context.Context, in agentstore.A2ARemoteIn) (agentstore.A2ARemote, error)
	A2ARemotes(ctx context.Context, orgID string) ([]agentstore.A2ARemote, error)
	OrgA2ARemote(ctx context.Context, orgID, id string) (agentstore.A2ARemote, error)
	UpdateA2ARemote(ctx context.Context, orgID, id string, u agentstore.A2ARemoteUpdate) (agentstore.A2ARemote, error)
	RevokeA2ARemote(ctx context.Context, orgID, id string, now time.Time) (agentstore.A2ARemote, error)
}

var _ a2aRemoteStore = (*agentstore.Store)(nil)

func (h *Handler) a2aRemotes(w http.ResponseWriter) (a2aRemoteStore, bool) {
	store, ok := h.Store.(a2aRemoteStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("outside agents are unavailable"))
	}
	return store, ok
}

func remoteAPI(r agentstore.A2ARemote) api.AgentA2ARemote { return api.AgentA2ARemote(r) }

const a2aCardTimeout = 15 * time.Second

// a2aHeaderName is an HTTP header field name an API key may go in; never
// one the client sets itself.
func a2aHeaderName(v string) bool {
	if v == "" || len(v) > 128 {
		return false
	}
	for _, c := range v {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	switch strings.ToLower(v) {
	case "host", "content-type", "content-length", "a2a-version", "accept", "connection", "transfer-encoding":
		return false
	}
	return true
}

// resolveA2AAuth fills the credential from what the card offers and checks
// it. A card that requires a credential Gregale cannot send is refused
// (§5.2); so is a scheme the card does not offer.
func resolveA2AAuth(card a2aRemoteCardInfo, in api.AgentA2ARemoteAuth) (agentstore.A2ARemoteAuth, string) {
	scheme := in.AuthScheme
	if scheme == "" {
		switch {
		case !card.Required && in.Credential == "" && in.CredentialSecret == nil:
			scheme = agentstore.A2AAuthNone
		case len(card.Schemes) == 1:
			scheme = card.Schemes[0].Scheme
		case len(card.Schemes) == 0 && card.Required:
			return agentstore.A2ARemoteAuth{}, fmt.Sprintf("the agent's card asks for auth schemes Gregale cannot send (%s); Gregale sends an API key in a header, a bearer token or OAuth client credentials",
				strings.Join(card.Unsupported, ", "))
		default:
			return agentstore.A2ARemoteAuth{}, "the agent's card offers more than one auth scheme; name one with auth_scheme"
		}
	}
	out := agentstore.A2ARemoteAuth{Scheme: scheme, Secret: []byte(in.Credential)}
	var offer *a2aSchemeOffer
	for i := range card.Schemes {
		if card.Schemes[i].Scheme == scheme && offer == nil {
			offer = &card.Schemes[i]
		}
	}
	if scheme != agentstore.A2AAuthNone && len(card.Schemes) > 0 && offer == nil {
		return out, fmt.Sprintf("the agent's card does not offer %s", scheme)
	}
	if offer == nil {
		offer = &a2aSchemeOffer{}
	}
	switch scheme {
	case agentstore.A2AAuthNone:
		if in.Credential != "" || in.CredentialSecret != nil {
			return out, "auth_scheme none takes no credential"
		}
		out.Secret = nil
		return out, ""
	case agentstore.A2AAuthAPIKey:
		out.Header = in.AuthHeader
		if out.Header == "" {
			out.Header = offer.Header
		}
		if !a2aHeaderName(out.Header) {
			return out, "api_key needs auth_header, a header name the card does not give"
		}
	case agentstore.A2AAuthBearer:
	case agentstore.A2AAuthClientCredentials:
		out.TokenURL, out.Scopes, out.ClientID = in.TokenURL, in.Scopes, in.ClientID
		if out.TokenURL == "" {
			out.TokenURL = offer.TokenURL
		}
		if out.Scopes == "" {
			out.Scopes = offer.Scopes
		}
		if !a2aRemoteURL(out.TokenURL) || out.ClientID == "" || len(out.ClientID) > 512 || len(out.Scopes) > 1024 {
			return out, "oauth_client_credentials needs client_id and an https token_url, from the card or given"
		}
	default:
		return out, "auth_scheme must be none, api_key, bearer or oauth_client_credentials"
	}
	if ref := in.CredentialSecret; ref != nil {
		if in.Credential != "" {
			return out, "give credential or credential_secret, not both"
		}
		if !api.ValidAppSlug(ref.Group) || api.ValidateEnvKey(ref.Key) != nil {
			return out, "credential_secret needs {\"group\": <secret group name>, \"key\": <its key>}"
		}
		out.Secret, out.SecretGroup, out.SecretKey = nil, ref.Group, ref.Key
		return out, ""
	}
	if !api.ValidA2ACredentialValue(in.Credential) {
		return out, fmt.Sprintf("%s needs credential (printable ASCII, at most %d bytes) or credential_secret", scheme, api.AgentA2ACredentialMaxBytes)
	}
	return out, ""
}

// a2aSecretOwner fills the owner of a named secret group value: the caller
// must be allowed to manage the organization's secret groups.
func (h *Handler) a2aSecretOwner(w http.ResponseWriter, r *http.Request, orgID string, auth *agentstore.A2ARemoteAuth) bool {
	if auth.SecretGroup == "" {
		return true
	}
	if h.A2ASecretOwner == nil {
		api.WriteProblem(w, api.ErrValidation("secret group credentials for outside agents are not on for this control plane; pass credential"))
		return false
	}
	owner, ok := h.A2ASecretOwner(w, r, orgID)
	auth.SecretAccount = owner
	return ok
}

func (h *Handler) readA2ACard(ctx context.Context, w http.ResponseWriter, cardURL string) (a2aRemoteCardInfo, bool) {
	ctx, cancel := context.WithTimeout(ctx, a2aCardTimeout)
	defer cancel()
	card, err := h.fetchA2ACard(ctx, cardURL)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Agent card unusable", err.Error()))
		return card, false
	}
	return card, true
}

func validEstimate(w http.ResponseWriter, cents *int64) bool {
	if cents != nil && (*cents < 0 || *cents > api.AgentA2AEstimateMaxCents) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("estimate_cents must be 0 to %d (got %d)", api.AgentA2AEstimateMaxCents, *cents)))
		return false
	}
	return true
}

// CreateA2ARemote handles POST /v1/orgs/{slug}/agent-remotes.
func (h *Handler) CreateA2ARemote(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.a2aRemotes(w)
	if !ok {
		return
	}
	var req api.CreateAgentA2ARemoteRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || !api.ValidAppSlug(req.Name) || !a2aRemoteURL(req.CardURL) || req.EstimateCents == nil {
		api.WriteProblem(w, api.ErrValidation("expected {\"name\": <slug>, \"card_url\": <https URL>, \"estimate_cents\": <cents per task, may be 0>} and the credential fields"))
		return
	}
	if req.Approval == "" {
		req.Approval = agentstore.ApprovalFirst
	}
	if !slices.Contains(api.AgentListingApprovals, req.Approval) {
		api.WriteProblem(w, api.ErrValidation("approval must be first, always or never"))
		return
	}
	if !validEstimate(w, req.EstimateCents) {
		return
	}
	card, ok := h.readA2ACard(r.Context(), w, req.CardURL)
	if !ok {
		return
	}
	auth, bad := resolveA2AAuth(card, req.AgentA2ARemoteAuth)
	if bad != "" {
		api.WriteProblem(w, api.ErrValidation(bad))
		return
	}
	if !h.a2aSecretOwner(w, r, orgID, &auth) {
		return
	}
	rem, err := store.CreateA2ARemote(r.Context(), agentstore.A2ARemoteIn{AccountID: acct.ID, OrgID: orgID, Name: req.Name, CardURL: req.CardURL,
		Approval: req.Approval, CreatedBy: acct.ID, Card: card.A2ARemoteCard, EstimateCents: *req.EstimateCents, Auth: auth})
	var limit *agentstore.LimitError
	switch {
	case errors.Is(err, agentstore.ErrA2ARemoteExists):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Already allowed", err.Error()))
		return
	case errors.As(err, &limit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many outside agents", err.Error()))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "agent_remote.create", err))
		return
	}
	h.audit(r, "agent_remote.created", acct.ID, map[string]any{"remote_id": rem.ID, "org_id": orgID, "name": rem.Name, "card_url": rem.CardURL,
		"card_digest": rem.CardDigest, "approval": rem.Approval, "estimate_cents": rem.EstimateCents, "auth_scheme": rem.AuthScheme})
	httpkit.WriteJSON(w, http.StatusCreated, remoteAPI(rem))
}

// ListA2ARemotes handles GET /v1/orgs/{slug}/agent-remotes.
func (h *Handler) ListA2ARemotes(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.a2aRemotes(w)
	if !ok {
		return
	}
	rows, err := store.A2ARemotes(r.Context(), orgID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_remote.list", err))
		return
	}
	out := api.AgentA2ARemoteList{Items: make([]api.AgentA2ARemote, 0, len(rows))}
	for _, rem := range rows {
		out.Items = append(out.Items, remoteAPI(rem))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// UpdateA2ARemote handles POST /v1/orgs/{slug}/agent-remotes/{id}/update.
func (h *Handler) UpdateA2ARemote(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.a2aRemotes(w)
	if !ok {
		return
	}
	var req api.UpdateAgentA2ARemoteRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.Approval == nil && req.EstimateCents == nil && !req.AcceptCard && req.Auth == nil {
		api.WriteProblem(w, api.ErrValidation("expected approval, estimate_cents, accept_card or auth"))
		return
	}
	if req.Approval != nil && !slices.Contains(api.AgentListingApprovals, *req.Approval) {
		api.WriteProblem(w, api.ErrValidation("approval must be first, always or never"))
		return
	}
	if !validEstimate(w, req.EstimateCents) {
		return
	}
	cur, err := store.OrgA2ARemote(r.Context(), orgID, r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_remote.update", err))
		return
	}
	u, ok := h.remoteUpdate(w, r, orgID, cur, req)
	if !ok {
		return
	}
	rem, err := store.UpdateA2ARemote(r.Context(), orgID, cur.ID, u)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_remote.update", err))
		return
	}
	h.audit(r, "agent_remote.updated", acct.ID, map[string]any{"remote_id": rem.ID, "org_id": orgID, "approval": rem.Approval,
		"estimate_cents": rem.EstimateCents, "card_digest": rem.CardDigest, "accept_card": req.AcceptCard, "auth_changed": req.Auth != nil})
	httpkit.WriteJSON(w, http.StatusOK, remoteAPI(rem))
}

// remoteUpdate reads the outside agent's current card when the update
// pins it again or replaces the credential. Pinning a new card of a remote
// that sends a secret group value may move where the value goes, so it
// needs the same right as naming the value.
func (h *Handler) remoteUpdate(w http.ResponseWriter, r *http.Request, orgID string, cur agentstore.A2ARemote, req api.UpdateAgentA2ARemoteRequest) (agentstore.A2ARemoteUpdate, bool) {
	u := agentstore.A2ARemoteUpdate{Approval: req.Approval, EstimateCents: req.EstimateCents}
	if !req.AcceptCard && req.Auth == nil {
		return u, true
	}
	if req.AcceptCard && cur.SecretGroup != "" && req.Auth == nil {
		check := agentstore.A2ARemoteAuth{SecretGroup: cur.SecretGroup}
		if !h.a2aSecretOwner(w, r, orgID, &check) {
			return u, false
		}
	}
	card, ok := h.readA2ACard(r.Context(), w, cur.CardURL)
	if !ok {
		return u, false
	}
	if req.AcceptCard {
		u.Card = &card.A2ARemoteCard
	}
	if req.Auth != nil {
		auth, bad := resolveA2AAuth(card, *req.Auth)
		if bad != "" {
			api.WriteProblem(w, api.ErrValidation(bad))
			return u, false
		}
		if !h.a2aSecretOwner(w, r, orgID, &auth) {
			return u, false
		}
		u.Auth = &auth
	}
	return u, true
}

// RevokeA2ARemote handles POST /v1/orgs/{slug}/agent-remotes/{id}/revoke.
func (h *Handler) RevokeA2ARemote(w http.ResponseWriter, r *http.Request, acct state.Account, orgID string) {
	store, ok := h.a2aRemotes(w)
	if !ok {
		return
	}
	rem, err := store.RevokeA2ARemote(r.Context(), orgID, r.PathValue("id"), h.now())
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "agent_remote.revoke", err))
		return
	}
	h.audit(r, "agent_remote.revoked", acct.ID, map[string]any{"remote_id": rem.ID, "org_id": orgID})
	httpkit.WriteJSON(w, http.StatusOK, remoteAPI(rem))
}
