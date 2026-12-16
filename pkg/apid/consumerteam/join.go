package consumerteam

import (
	_ "embed"
	"errors"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Joining (ADR-20261209184216 §4). The invite's token is the credential: it
// was shown once to whoever invited, and the store keeps only its hash. On a
// key app the join accepts the invite and shows the new member's first key
// once; on an OAuth app the invitee connects the server in their MCP client,
// and apid matches the invite to their verified email there.

func inviteInvalid(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeConsumerTeamInviteInvalid, "Invite invalid",
		"this invite is invalid, expired or already used; ask the team for a new one"))
}

//go:embed join.html
var joinHTML []byte

//go:embed join.js
var joinJS []byte

// JoinPage serves GET /v1/consumer-signup/{slug}/join. The page reads the
// token from its own URL and posts it; the HTML names no team.
func (s *Service) JoinPage(w http.ResponseWriter, _ *http.Request) {
	writePage(w, joinHTML)
}

// JoinScript serves the join page's script.
func (s *Service) JoinScript(w http.ResponseWriter, _ *http.Request) {
	writeScript(w, joinJS)
}

func writePage(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	_, _ = w.Write(body)
}

func writeScript(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
}

// Join answers POST /v1/consumer-signup/{slug}/join with {"token": …}.
func (s *Service) Join(w http.ResponseWriter, r *http.Request) {
	if !s.allow("ip:" + s.Host.ClientIP(r)) {
		rateLimited(w)
		return
	}
	var req api.JoinConsumerTeamRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil || !strings.HasPrefix(req.Token, inviteTokenPrefix) {
		inviteInvalid(w)
		return
	}
	st, ok := s.store(w)
	if !ok {
		return
	}
	ctx := r.Context()
	hash := hashInviteToken(req.Token)
	app, err := s.Host.Store().AppBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		inviteInvalid(w)
		return
	}
	invite, err := st.APIConsumerInviteByToken(ctx, hash, s.now())
	if err != nil || invite.AppID != app.ID {
		inviteInvalid(w)
		return
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, app.AccountID, invite.ConsumerID)
	if err != nil || consumer.AppID != app.ID || !consumer.Active() {
		inviteInvalid(w)
		return
	}
	settings, oauth := s.signupSettings(r, app)
	if oauth {
		httpkit.WriteJSON(w, http.StatusOK, api.JoinConsumerTeamResponse{Member: memberResponse(invite), OAuth: true})
		return
	}
	scopes := settings.KeyScopes
	if len(scopes) == 0 {
		scopes = s.ownerKeyScopes(r, st, app, consumer)
	}
	if len(scopes) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "No key to issue",
			"this API has no key scopes to give a new member; ask the team's owner to contact the API's owner"))
		return
	}
	s.joinWithKey(w, r, st, app, consumer, invite, hash, scopes)
}

// ownerKeyScopes is what a member's key gets on an API without self-serve
// sign-up: the scopes of the owner's live keys, never admin or billing.
func (s *Service) ownerKeyScopes(r *http.Request, st state.APIConsumerTeamStore, app state.App, consumer state.APIConsumer) []string {
	ctx := r.Context()
	keys, err := s.Host.Store().ListConsumerKeysForApp(ctx, app.AccountID, app.ID)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		if k.ConsumerID != consumer.ID || k.RevokedAt != nil || (k.ExpiresAt != nil && !k.ExpiresAt.After(s.now())) {
			continue
		}
		if m, err := st.ConsumerKeyMemberID(ctx, app.AccountID, k.ID); err != nil || m != "" {
			continue
		}
		for _, scope := range k.Scopes {
			if scope != "admin" && scope != "billing" && !seen[scope] {
				seen[scope] = true
				out = append(out, scope)
			}
		}
	}
	return out
}

// signupSettings returns the app's sign-up settings and whether its
// consumers sign in with OAuth. An app without self-serve sign-up issues
// keys with the default scopes.
func (s *Service) signupSettings(r *http.Request, app state.App) (state.APIConsumerSignupSettings, bool) {
	signups, ok := s.Host.Store().(state.APIConsumerSignupStore)
	if !ok {
		return state.APIConsumerSignupSettings{}, false
	}
	settings, err := signups.GetAPIConsumerSignupSettings(r.Context(), app.AccountID, app.ID)
	if err != nil {
		return state.APIConsumerSignupSettings{}, false
	}
	return settings, settings.OAuthConsumers
}

// joinWithKey issues the member's key, accepts the invite and ties the key
// to the member. The key is issued first and revoked if either later step
// fails, so a member never ends up holding a key that acts as the owner.
func (s *Service) joinWithKey(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, app state.App,
	consumer state.APIConsumer, invite state.APIConsumerMember, hash []byte, scopes []string) {
	ctx := r.Context()
	key, plaintext, problem := s.Host.IssueConsumerKey(ctx, consumer, "team-"+invite.ID[:8], scopes)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	revoke := func() { _, _ = s.Host.Store().RevokeConsumerKey(ctx, app.AccountID, key.ID) }
	member, err := st.AcceptAPIConsumerInvite(ctx, hash, "", s.now())
	if err != nil || member.ID != invite.ID {
		revoke()
		if err == nil || errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrConflict) {
			inviteInvalid(w)
			return
		}
		api.WriteProblem(w, api.ErrInternal("could not accept the invite"))
		return
	}
	if err := st.SetConsumerKeyMember(ctx, app.AccountID, key.ID, member.ID); err != nil {
		revoke()
		// Free the seat and the address so a new invite works.
		_, _, _ = st.RemoveAPIConsumerMember(ctx, app.AccountID, member.ID, s.now())
		api.WriteProblem(w, api.ErrInternal("could not issue your key; ask the team to invite you again"))
		return
	}
	s.Host.Audit(ctx, "api_consumer.member_joined", app.AccountID, map[string]any{"app_id": app.ID, "consumer_id": consumer.ID,
		"member_id": member.ID, "key_id": key.ID})
	s.Host.RelayWebhook(ctx, state.AppWebhookEventConsumerMemberJoined, member.ID)
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.JoinConsumerTeamResponse{Member: memberResponse(member), Key: plaintext, KeyID: key.ID})
}
