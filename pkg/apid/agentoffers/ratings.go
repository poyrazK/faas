package agentoffers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Customer ratings (ADR-20261228160000): a customer says whether a run was
// good. The seller sees every rating and can remove none, and its public page
// may show what the customers it charged think.

// RatingStore holds the ratings.
type RatingStore interface {
	RateRun(ctx context.Context, accountID, tenantID, runID string, in agentstore.Rating) (agentstore.Rating, error)
	RunRating(ctx context.Context, accountID, tenantID, runID string) (*agentstore.Rating, error)
	RemoveRating(ctx context.Context, accountID, tenantID, runID string) error
	RatingSummaries(ctx context.Context, accountID, agent string) (map[string]agentstore.RatingSummary, error)
	AgentRatings(ctx context.Context, accountID, agent string, limit int) ([]agentstore.AgentRating, error)
}

const ratingListMax = 100

// rated resolves the customer and the run it rates; on false it has written
// the problem.
func (s *Service) rated(w http.ResponseWriter, r *http.Request, acct state.Account) (customer, agentstore.CustomerRun, bool) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return c, agentstore.CustomerRun{}, false
	}
	if !s.Host.RatingsOn(acct) {
		httpkit.NoSuchRoute(w)
		return c, agentstore.CustomerRun{}, false
	}
	run, ok := c.run(r.Context())
	return c, run, ok
}

// PutSelfRating handles PUT /v1/platform-tenant-self/agent-runs/{id}/rating.
func (s *Service) PutSelfRating(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, run, ok := s.rated(w, r, acct)
	if !ok {
		return
	}
	var body api.CustomerAgentRatingRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	comment := strings.TrimSpace(body.Comment)
	if body.Positive == nil {
		api.WriteProblem(w, api.ErrValidation("positive must be true or false"))
		return
	}
	if len(comment) > api.AgentRunScoreCommentMaxBytes || !utf8.ValidString(comment) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("comment must be text of at most %d bytes", api.AgentRunScoreCommentMaxBytes)).
			WithLimit(api.AgentRunScoreCommentMaxBytes, int64(len(comment))))
		return
	}
	// Redacted like a run's recorded content, which can lengthen it; the table
	// takes twice the limit.
	rating, err := c.store.RateRun(r.Context(), acct.ID, c.tenantID, run.ID, agentstore.Rating{Positive: *body.Positive,
		Comment: safetext.Truncate(agentcontent.Clean(comment), 2*api.AgentRunScoreCommentMaxBytes)})
	if errors.Is(err, agentstore.ErrRunNotFinished) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Run not finished", "a run can be rated once it has finished"))
		return
	}
	if err != nil {
		c.fail(r.Context(), "customer_agent_rating.put", err)
		return
	}
	c.write(http.StatusOK, ratingJSON(&rating))
}

// DeleteSelfRating handles
// DELETE /v1/platform-tenant-self/agent-runs/{id}/rating.
func (s *Service) DeleteSelfRating(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, run, ok := s.rated(w, r, acct)
	if !ok {
		return
	}
	if err := c.store.RemoveRating(r.Context(), acct.ID, c.tenantID, run.ID); err != nil {
		c.fail(r.Context(), "customer_agent_rating.delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func ratingJSON(r *agentstore.Rating) *api.CustomerAgentRating {
	if r == nil {
		return nil
	}
	return &api.CustomerAgentRating{Positive: r.Positive, Comment: r.Comment, RatedAt: r.At}
}

// addRating adds the customer's rating to its finished run. Without it the
// customer still sees the run.
func (c customer) addRating(ctx context.Context, out *api.CustomerAgentRun) {
	if out.FinishedAt == nil || !c.s.Host.RatingsOn(c.acct) {
		return
	}
	rating, err := c.store.RunRating(ctx, c.acct.ID, c.tenantID, out.ID)
	if err != nil {
		c.s.Host.Log().Warn("agent offers: read the run's rating", "account_id", c.acct.ID, "run_id", out.ID, "err", err)
		return
	}
	out.CanRate, out.Rating = true, ratingJSON(rating)
}

// ListRatings handles GET /v1/agent-offers/{agent}/ratings.
func (s *Service) ListRatings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.offers(w, acct)
	if !ok {
		return
	}
	if !s.Host.RatingsOn(acct) {
		httpkit.NoSuchRoute(w)
		return
	}
	ctx := r.Context()
	offer, err := store.Offer(ctx, acct.ID, r.PathValue("agent"))
	if err != nil {
		s.fail(w, acct, "agent_rating.list", err)
		return
	}
	list, err := store.AgentRatings(ctx, acct.ID, offer.AgentName, ratingListMax)
	if err != nil {
		s.fail(w, acct, "agent_rating.list", err)
		return
	}
	sums, err := store.RatingSummaries(ctx, acct.ID, offer.AgentName)
	if err != nil {
		s.fail(w, acct, "agent_rating.list", err)
		return
	}
	page, err := store.PublicPage(ctx, acct.ID)
	if err != nil && !errors.Is(err, agentstore.ErrPublicPageNotFound) {
		s.fail(w, acct, "agent_rating.list", err)
		return
	}
	sum := sums[offer.AgentName]
	out := api.AgentRatingList{Summary: ratingSummary(sum, 1), Public: page.ShowRatings && page.SignupPlanID != "" && ratingSummary(sum, api.AgentRatingPublicMinCustomers) != nil,
		Items: make([]api.AgentRating, 0, len(list))}
	for _, x := range list {
		out.Items = append(out.Items, api.AgentRating{RunID: x.RunID, AgentVersion: x.AgentVersion, TenantID: x.TenantID, Customer: x.TenantName,
			Positive: x.Positive, Comment: x.Comment, RatedAt: x.At})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// ratingSummary is nil below least customers. The percentage rounds down, so
// 100 means that nobody was unhappy.
func ratingSummary(sum agentstore.RatingSummary, least int) *api.PublicAgentRating {
	if sum.Customers < least {
		return nil
	}
	return &api.PublicAgentRating{Customers: sum.Customers, PositivePercent: sum.Positive * 100 / sum.Customers}
}

// publicRatings are the ratings strangers may see, by agent.
func (s *Service) publicRatings(ctx context.Context, store Store, acct state.Account, page agentstore.PublicPage) (map[string]agentstore.RatingSummary, error) {
	if !page.ShowRatings || !s.Host.RatingsOn(acct) {
		return nil, nil
	}
	return store.RatingSummaries(ctx, acct.ID, "")
}
