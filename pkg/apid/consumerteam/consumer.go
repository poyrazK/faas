package consumerteam

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="consumer-team"`)
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Unauthorized",
		"send a valid consumer key for this API as a Bearer token"))
}

// authenticate resolves the request's consumer key to its consumer and
// member: a key without a member belongs to the owner, whose row is created
// the first time it is needed. Every key failure is the same 401.
func (s *Service) authenticate(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore) (caller, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || !api.ValidConsumerKeyFormat(token) {
		unauthorized(w)
		return caller{}, false
	}
	prefix, _, _ := strings.Cut(strings.TrimPrefix(token, api.ConsumerKeyPrefix), "_")
	if !s.allow("key:" + prefix) {
		rateLimited(w)
		return caller{}, false
	}
	ctx := r.Context()
	app, err := s.Host.Store().AppBySlug(ctx, r.PathValue("slug"))
	if err != nil {
		unauthorized(w)
		return caller{}, false
	}
	key, err := s.Host.Store().ConsumerKeyByAppAndPrefix(ctx, app.AccountID, app.ID, prefix)
	if err != nil || !state.CredentialMatches(state.CredentialColumnConsumerKey, api.HashConsumerKey(token), key.Hash) || key.RevokedAt != nil ||
		(key.ExpiresAt != nil && !key.ExpiresAt.After(s.now())) || key.ConsumerID == "" {
		unauthorized(w)
		return caller{}, false
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, app.AccountID, key.ConsumerID)
	if err != nil || consumer.AppID != app.ID || !consumer.Active() {
		unauthorized(w)
		return caller{}, false
	}
	member, ok := s.keyMember(w, r, st, app, consumer, key.ID)
	if !ok {
		return caller{}, false
	}
	return caller{app: app, consumer: consumer, member: member}, true
}

// keyMember is the member a key belongs to. On false it has written the
// problem.
func (s *Service) keyMember(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, app state.App,
	consumer state.APIConsumer, keyID string) (state.APIConsumerMember, bool) {
	ctx := r.Context()
	memberID, err := st.ConsumerKeyMemberID(ctx, app.AccountID, keyID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the key's member"))
		return state.APIConsumerMember{}, false
	}
	if memberID == "" {
		m, err := st.EnsureAPIConsumerOwner(ctx, app.AccountID, consumer.ID, "")
		if err != nil {
			api.WriteProblem(w, api.ErrInternal("could not read the team's owner"))
			return state.APIConsumerMember{}, false
		}
		return m, true
	}
	m, err := st.GetAPIConsumerMember(ctx, app.AccountID, memberID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (m.ConsumerID != consumer.ID || m.Status != state.APIConsumerMemberActive)) {
		unauthorized(w)
		return state.APIConsumerMember{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the key's member"))
		return state.APIConsumerMember{}, false
	}
	return m, true
}

// keyCaller resolves the store and the key's caller. On false it has
// written the problem.
func (s *Service) keyCaller(w http.ResponseWriter, r *http.Request) (state.APIConsumerTeamStore, caller, bool) {
	st, ok := s.store(w)
	if !ok {
		return nil, caller{}, false
	}
	c, ok := s.authenticate(w, r, st)
	return st, c, ok
}

// Members answers GET /v1/consumer-team/{slug}/members[?all=true].
func (s *Service) Members(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	s.writeTeam(w, r, st, c, r.URL.Query().Get("all") == "true", true)
}

// Invite answers POST /v1/consumer-team/{slug}/members.
func (s *Service) Invite(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	var req api.InviteConsumerTeamMemberRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		badRequest(w, `send {"email": "…", "role": "member"}`)
		return
	}
	s.invite(w, r, st, c, req)
}

// Update answers PATCH /v1/consumer-team/{slug}/members/{member_id}.
func (s *Service) Update(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	var req api.UpdateConsumerTeamMemberRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		badRequest(w, `send {"role": "admin"} or {"monthly_unit_cap": 1000}`)
		return
	}
	s.update(w, r, st, c, r.PathValue("member_id"), req)
}

// Remove answers DELETE /v1/consumer-team/{slug}/members/{member_id}.
func (s *Service) Remove(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	s.remove(w, r, st, c, r.PathValue("member_id"))
}

// Transfer answers POST /v1/consumer-team/{slug}/transfer.
func (s *Service) Transfer(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	var req api.TransferConsumerTeamRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil || req.MemberID == "" {
		badRequest(w, `send {"member_id": "…"}`)
		return
	}
	s.transfer(w, r, st, c, req.MemberID)
}

// Usage answers GET /v1/consumer-team/{slug}/usage?months=N.
func (s *Service) Usage(w http.ResponseWriter, r *http.Request) {
	months, ok := parseMonths(w, r)
	if !ok {
		return
	}
	st, c, ok := s.keyCaller(w, r)
	if !ok {
		return
	}
	s.usage(w, r, st, c, months)
}

// parseMonths reads ?months=, 1 by default. On false it has written the
// problem.
func parseMonths(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("months")
	if raw == "" {
		return 1, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > api.ConsumerTeamUsageMonthsMax {
		badRequest(w, "months must be 1 to 12")
		return 0, false
	}
	return n, true
}
