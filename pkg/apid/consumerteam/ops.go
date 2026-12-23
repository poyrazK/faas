package consumerteam

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// caller is the app, consumer and member a request resolved to.
type caller struct {
	app      state.App
	consumer state.APIConsumer
	member   state.APIConsumerMember
}

// writeTeam answers the team. Removed members are listed only when all is
// set; the page link only for owner and admins, and only when asked.
func (s *Service) writeTeam(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, all, withLink bool) {
	ctx := r.Context()
	members, err := st.ListAPIConsumerMembers(ctx, c.app.AccountID, c.consumer.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list the team"))
		return
	}
	now := s.now()
	out := api.ConsumerTeamResponse{Members: make([]api.ConsumerTeamMember, 0, len(members)), You: c.member.ID, YourRole: string(c.member.Role)}
	for _, m := range members {
		if holdsSeat(m, now) {
			out.SeatsUsed++
		}
		if all || m.Status != state.APIConsumerMemberRemoved {
			out.Members = append(out.Members, memberResponse(m))
		}
	}
	out.SeatsUsed = max(out.SeatsUsed, 1)
	out.Seats, err = s.planSeats(ctx, st, c)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the plan's seats"))
		return
	}
	if withLink && manages(c.member.Role) {
		out.PageURL, _, _ = s.link(c)
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func holdsSeat(m state.APIConsumerMember, now time.Time) bool {
	switch m.Status {
	case state.APIConsumerMemberActive:
		return true
	case state.APIConsumerMemberInvited:
		return m.InviteExpiresAt != nil && m.InviteExpiresAt.After(now)
	}
	return false
}

// planSeats is the seats of the consumer's current plan; the default plan
// has one.
func (s *Service) planSeats(ctx context.Context, st state.APIConsumerTeamStore, c caller) (int, error) {
	plans, ok := s.Host.Store().(state.APIConsumerPlanStore)
	if !ok {
		return 1, nil
	}
	policy, err := plans.GetAPIConsumerPlanPolicy(ctx, c.app.AccountID, c.app.ID, c.consumer.ID, s.now())
	if err != nil || policy.PlanID == "" {
		return 1, err
	}
	n, err := st.APIConsumerPlanMaxMembers(ctx, c.app.AccountID, policy.PlanID)
	if errors.Is(err, state.ErrNotFound) {
		return 1, nil
	}
	return n, err
}

// invite creates an invite and answers it with the join URL.
func (s *Service) invite(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, req api.InviteConsumerTeamMemberRequest) {
	if !manages(c.member.Role) {
		forbidden(w, "only the team's owner and admins invite members")
		return
	}
	ctx := r.Context()
	if !s.Host.Released(ctx, c.app.AccountID) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeConsumerTeamsNotReleased, "Teams not available",
			"this API does not take new team members right now"))
		return
	}
	role := req.Role
	if role == "" {
		role = api.ConsumerTeamRoleMember
	}
	if !api.ValidConsumerTeamInviteRole(role) {
		badRequest(w, "role must be admin or member")
		return
	}
	token, hash, err := newInviteToken()
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not create the invite"))
		return
	}
	m, err := st.InviteAPIConsumerMember(ctx, state.APIConsumerMemberInvite{AccountID: c.app.AccountID, ConsumerID: c.consumer.ID,
		Email: strings.TrimSpace(req.Email), Role: state.APIConsumerMemberRole(role), TokenHash: hash, InvitedBy: c.member.ID, Now: s.now()})
	if writeInviteError(w, err) {
		return
	}
	s.Host.Audit(ctx, "api_consumer.member_invited", c.app.AccountID, map[string]any{"app_id": c.app.ID, "consumer_id": c.consumer.ID,
		"member_id": m.ID, "role": role, "invited_by": c.member.ID})
	joinURL := s.joinURL(c.app.Slug, token)
	emailed := s.sendInvite(ctx, c, m, joinURL)
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.InviteConsumerTeamMemberResponse{Member: memberResponse(m), JoinURL: joinURL, Emailed: emailed})
}

// writeInviteError answers a failed invite; false when err is nil.
func writeInviteError(w http.ResponseWriter, err error) bool {
	var capErr *state.APIConsumerTeamCapError
	var rateErr *state.APIConsumerTeamInviteRateError
	switch {
	case err == nil:
		return false
	case errors.As(err, &capErr):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConsumerTeamMemberCap, "Team is full",
			"every seat on this plan is taken by a member or a pending invite; remove one or move to a plan with more seats").
			WithLimit(int64(capErr.Limit), int64(capErr.Observed)))
	case errors.As(err, &rateErr):
		w.Header().Set("Retry-After", "3600")
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeConsumerTeamInviteRateLimited, "Too many invites",
			"a team sends at most 20 invites an hour").WithLimit(int64(rateErr.Limit), int64(rateErr.Observed)))
	case errors.Is(err, state.ErrInvalidArgument):
		badRequest(w, "send one email address")
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Already on the team",
			"this address is already a member or has a pending invite"))
	case errors.Is(err, state.ErrNotFound):
		memberNotFound(w)
	default:
		api.WriteProblem(w, api.ErrInternal("could not create the invite"))
	}
	return true
}

// target loads a member of the caller's team. On false it has written the
// problem.
func target(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, memberID string) (state.APIConsumerMember, bool) {
	m, err := st.GetAPIConsumerMember(r.Context(), c.app.AccountID, memberID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && m.ConsumerID != c.consumer.ID) {
		memberNotFound(w)
		return state.APIConsumerMember{}, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the member"))
		return state.APIConsumerMember{}, false
	}
	return m, true
}

// update changes a member below owner.
func (s *Service) update(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, memberID string,
	req api.UpdateConsumerTeamMemberRequest) {
	if !manages(c.member.Role) {
		forbidden(w, "only the team's owner and admins change members")
		return
	}
	m, ok := target(w, r, st, c, memberID)
	if !ok {
		return
	}
	if m.Role == state.APIConsumerMemberOwner {
		forbidden(w, "the owner's role changes only by transferring ownership")
		return
	}
	u := state.APIConsumerMemberUpdate{MonthlyUnitCap: req.MonthlyUnitCap}
	if req.Role != nil {
		if !api.ValidConsumerTeamInviteRole(*req.Role) {
			badRequest(w, "role must be admin or member")
			return
		}
		role := state.APIConsumerMemberRole(*req.Role)
		u.Role = &role
	}
	if req.MonthlyUnitCap != nil && *req.MonthlyUnitCap < 0 {
		badRequest(w, "monthly_unit_cap must be 0 (none) or more")
		return
	}
	got, err := st.UpdateAPIConsumerMember(r.Context(), c.app.AccountID, m.ID, u)
	switch {
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Member removed", "a removed member cannot be changed"))
		return
	case errors.Is(err, state.ErrInvalidArgument):
		badRequest(w, "this change is not allowed")
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("could not change the member"))
		return
	}
	s.Host.Audit(r.Context(), "api_consumer.member_updated", c.app.AccountID, map[string]any{"app_id": c.app.ID,
		"consumer_id": c.consumer.ID, "member_id": got.ID, "role": string(got.Role), "monthly_unit_cap": got.MonthlyUnitCap, "by": c.member.ID})
	httpkit.WriteJSON(w, http.StatusOK, memberResponse(got))
}

// remove removes a member, or cancels an invite, and revokes their keys.
// Owner and admins remove anyone but the owner; a member may leave.
func (s *Service) remove(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, memberID string) {
	m, ok := target(w, r, st, c, memberID)
	if !ok {
		return
	}
	if m.ID != c.member.ID && !manages(c.member.Role) {
		forbidden(w, "only the team's owner and admins remove other members")
		return
	}
	if m.Role == state.APIConsumerMemberOwner {
		forbidden(w, "transfer ownership to another member before the owner leaves")
		return
	}
	got, revoked, err := st.RemoveAPIConsumerMember(r.Context(), c.app.AccountID, m.ID, s.now())
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not remove the member"))
		return
	}
	s.Host.Audit(r.Context(), "api_consumer.member_removed", c.app.AccountID, map[string]any{"app_id": c.app.ID,
		"consumer_id": c.consumer.ID, "member_id": got.ID, "keys_revoked": revoked, "by": c.member.ID})
	s.Host.RelayWebhook(r.Context(), state.AppWebhookEventConsumerMemberRemoved, got.ID)
	httpkit.WriteJSON(w, http.StatusOK, api.RemoveConsumerTeamMemberResponse{Member: memberResponse(got), KeysRevoked: revoked})
}

// transfer hands ownership to an active member. Owner only.
func (s *Service) transfer(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, memberID string) {
	if c.member.Role != state.APIConsumerMemberOwner {
		forbidden(w, "only the owner transfers ownership")
		return
	}
	m, ok := target(w, r, st, c, memberID)
	if !ok {
		return
	}
	err := st.TransferAPIConsumerOwnership(r.Context(), c.app.AccountID, c.consumer.ID, m.ID)
	switch {
	case errors.Is(err, state.ErrConflict), errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cannot transfer",
			"ownership moves only to another active member"))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("could not transfer ownership"))
		return
	}
	s.Host.Audit(r.Context(), "api_consumer.ownership_transferred", c.app.AccountID, map[string]any{"app_id": c.app.ID,
		"consumer_id": c.consumer.ID, "from": c.member.ID, "to": m.ID})
	w.WriteHeader(http.StatusNoContent)
}

// usage sums member usage over the last months whole UTC months. Owner and
// admins see every member; a member sees only their own row.
func (s *Service) usage(w http.ResponseWriter, r *http.Request, st state.APIConsumerTeamStore, c caller, months int) {
	ctx := r.Context()
	now := s.now()
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1-months, 0)
	days, err := st.ListAPIConsumerMemberUsage(ctx, c.app.AccountID, c.consumer.ID, from, to)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the team's usage"))
		return
	}
	members, err := st.ListAPIConsumerMembers(ctx, c.app.AccountID, c.consumer.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not list the team"))
		return
	}
	rows := map[string]*api.ConsumerTeamUsageMember{}
	order := []string{}
	for _, m := range members {
		if !manages(c.member.Role) && m.ID != c.member.ID {
			continue
		}
		rows[m.ID] = &api.ConsumerTeamUsageMember{MemberID: m.ID, Email: m.Email, Role: string(m.Role)}
		order = append(order, m.ID)
	}
	for _, d := range days {
		if row, ok := rows[d.MemberID]; ok {
			row.Requests += d.Requests
			row.Errors += d.Errors
			row.BillableUnits += d.BillableUnits
		}
	}
	out := api.ConsumerTeamUsageResponse{From: from, To: to, Members: make([]api.ConsumerTeamUsageMember, 0, len(order))}
	for _, id := range order {
		out.Members = append(out.Members, *rows[id])
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) joinURL(slug, token string) string {
	return s.Host.PublicOrigin() + "/v1/consumer-signup/" + url.PathEscape(slug) + "/join?token=" + url.QueryEscape(token)
}
