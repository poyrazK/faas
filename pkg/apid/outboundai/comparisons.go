package outboundai

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *Service) comparisonStore(w http.ResponseWriter, r *http.Request, acct state.Account) (state.AIComparisonStore, string, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.comparisonsEnabled(acct) || !s.contentReadable(r) {
		httpkit.NotFound(w, "Not found")
		return nil, "", false
	}
	id, ok := routePathID(w, r)
	if !ok {
		return nil, "", false
	}
	store, ok := s.Host.Store().(state.AIComparisonStore)
	if !ok {
		comparisonUnavailable(w)
	}
	return store, id, ok
}
func comparisonUnavailable(w http.ResponseWriter) {
	problem(w, http.StatusServiceUnavailable, "outbound_ai_unavailable", "Model comparisons are unavailable")
}
func (s *Service) comparisonApp(w http.ResponseWriter, r *http.Request, acct state.Account, id string) bool {
	if id == "" {
		return true
	}
	if _, err := uuid.Parse(id); err == nil {
		visible, err := s.visibleCallers(r, acct, []string{id})
		if err != nil {
			comparisonUnavailable(w)
			return false
		}
		if visible[id] {
			return true
		}
	}
	httpkit.NotFound(w, "App not found")
	return false
}
func (s *Service) GetComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, route, ok := s.comparisonStore(w, r, acct)
	if !ok {
		return
	}
	id := r.PathValue("comparison")
	if _, err := uuid.Parse(id); err != nil {
		httpkit.NotFound(w, "Comparison not found")
		return
	}
	result, app, err := store.GetComparison(r.Context(), acct.ID, route, id)
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, "Comparison not found")
		return
	}
	if err != nil {
		comparisonUnavailable(w)
		return
	}
	if s.comparisonApp(w, r, acct, app) {
		httpkit.WriteJSON(w, http.StatusOK, result)
	}
}

// PreviewComparison estimates a comparison and never runs one, so an agent
// may call it without a person's approval.
func (s *Service) PreviewComparison(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.compare(w, r, acct, true)
}

func (s *Service) Compare(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.compare(w, r, acct, false)
}

func (s *Service) compare(w http.ResponseWriter, r *http.Request, acct state.Account, preview bool) {
	store, id, ok := s.comparisonStore(w, r, acct)
	if !ok {
		return
	}
	req, ok := s.decodeComparison(w, r, acct)
	if !ok {
		return
	}
	if preview && req.Quote != "" {
		comparisonBad("A preview takes no quote. Post the quote to the comparisons route to run it.")(w)
		return
	}
	job, base, fail := s.comparisonPlan(r.Context(), acct, id, req)
	if fail == nil && req.AppID != "" {
		fail = comparisonCaptures(r.Context(), store, acct.ID, id, base, &job)
	}
	if fail != nil {
		// A refused run started nothing, and its reason can clear.
		httpkit.SkipIdempotentReplay(w)
		fail(w)
		return
	}
	if req.Quote == "" {
		// An estimate may quote captured prompts, so it is never stored for
		// replay. Asking again starts nothing.
		httpkit.SkipIdempotentReplay(w)
	}
	plan := &job.Plan
	if len(job.Cases) == 0 {
		httpkit.WriteJSON(w, http.StatusOK, plan)
		return
	}
	if fail = s.priceComparison(r.Context(), acct.ID, &job); fail != nil {
		httpkit.SkipIdempotentReplay(w)
		fail(w)
		return
	}
	eligible, excluded := plan.Eligible, plan.Excluded
	if fail = quoteComparison(acct.ID, id, &job); fail != nil {
		fail(w)
		return
	}
	if req.Quote == "" {
		plan.Eligible, plan.Excluded = eligible, excluded
		httpkit.WriteJSON(w, http.StatusOK, plan)
		return
	}
	s.queueQuotedComparison(w, r.Context(), store, acct.ID, id, req, job)
}

// comparisonFailure writes the response of a step that refused the request.
type comparisonFailure func(http.ResponseWriter)

func comparisonBad(detail string) comparisonFailure {
	return func(w http.ResponseWriter) { problem(w, http.StatusBadRequest, api.CodeValidation, detail) }
}

func (s *Service) decodeComparison(w http.ResponseWriter, r *http.Request, acct state.Account) (api.AIComparisonRequest, bool) {
	var req api.AIComparisonRequest
	if httpkit.DecodeJSONSized(r, &req, api.AIComparisonMaxBytes) != nil || !req.Valid() {
		comparisonBad("Choose a second target, a judge, a test budget and either text fixtures or captures from one app.")(w)
		return req, false
	}
	if app, err := uuid.Parse(req.AppID); err == nil {
		req.AppID = app.String()
	}
	return req, s.comparisonApp(w, r, acct, req.AppID)
}

// comparisonPlan resolves the route's baseline and candidate targets and the
// judge to the account's enabled integrations and adds the fixture cases.
func (s *Service) comparisonPlan(ctx context.Context, acct state.Account, id string, req api.AIComparisonRequest) (api.AIComparisonJob, state.OutboundAIRouteTarget, comparisonFailure) {
	var job api.AIComparisonJob
	var base state.OutboundAIRouteTarget
	routes, ok := s.Host.Store().(state.OutboundAIRouteStore)
	if !ok {
		return job, base, func(w http.ResponseWriter) {
			problem(w, http.StatusServiceUnavailable, "outbound_ai_routes_unavailable", "Outbound AI routes are unavailable")
		}
	}
	route, err := routes.GetOutboundAIRoute(ctx, acct.ID, id)
	if errors.Is(err, state.ErrNotFound) {
		return job, base, func(w http.ResponseWriter) { httpkit.NotFound(w, "AI route not found") }
	}
	if err != nil {
		return job, base, comparisonUnavailable
	}
	if len(route.Targets) < req.Target {
		return job, base, comparisonBad("The target is no longer on this route.")
	}
	base, next := route.Targets[0], route.Targets[req.Target-1]
	if base.Model == "" {
		base.Model = req.Model
	}
	if next.Model == "" {
		next.Model = req.Model
	}
	if base.Model == "" || next.Model == "" {
		return job, base, comparisonBad("Supply a model for unpinned route targets.")
	}
	providers, fail := s.comparisonProviders(ctx, acct.ID)
	if fail != nil {
		return job, base, fail
	}
	target := func(id, model string) api.AIComparisonTarget {
		return api.AIComparisonTarget{IntegrationID: id, Provider: providers[id], Model: model}
	}
	job = api.AIComparisonJob{Request: req, Plan: api.AIComparison{State: "ready", Target: req.Target,
		Baseline: target(base.IntegrationID, base.Model), Candidate: target(next.IntegrationID, next.Model), Judge: target(req.JudgeIntegrationID, req.JudgeModel), Excluded: map[string]int{}}}
	for _, t := range []api.AIComparisonTarget{job.Plan.Baseline, job.Plan.Candidate, job.Plan.Judge} {
		if t.Provider == "" {
			return job, base, comparisonBad("Choose enabled, account-owned AI integrations with your own provider key; models supplied by Gregale cannot be compared yet.")
		}
	}
	for i, text := range req.Fixtures {
		job.Cases = append(job.Cases, api.AIComparisonCase{ID: fmt.Sprintf("fixture-%d", i+1), Messages: []api.AIComparisonMessage{{Role: "user", Content: text}}})
	}
	return job, base, nil
}

// comparisonProviders maps the account's enabled, customer-owned
// integrations to their AI provider. It leaves out Gregale's own models: the
// estimate reads the customer's price list, which does not price them.
func (s *Service) comparisonProviders(ctx context.Context, account string) (map[string]string, comparisonFailure) {
	bindings, ok := s.Host.Store().(state.OutboundBindingStore)
	if !ok {
		return nil, comparisonUnavailable
	}
	offers, err := bindings.ListOutboundIntegrationOffers(ctx, account)
	if err != nil {
		return nil, comparisonUnavailable
	}
	providers := map[string]string{}
	for _, o := range offers {
		if o.Enabled && o.OwnerKind == "customer" && o.AccountID == account && o.CredentialSource != outbound.CredentialSourceGregale {
			providers[o.ID] = o.AIProvider
		}
	}
	return providers, nil
}

// comparisonCaptures adds the selected captured calls of one app.
func comparisonCaptures(ctx context.Context, store state.AIComparisonStore, account, id string, base state.OutboundAIRouteTarget, job *api.AIComparisonJob) comparisonFailure {
	req := job.Request
	actual := req.CaptureModel
	if actual == "" {
		actual = base.Model
	}
	rows, err := store.ComparisonCaptures(ctx, account, id, base.IntegrationID, actual, req.AppID, req.Feature)
	if err != nil {
		return comparisonUnavailable
	}
	selectComparisonCaptures(job, rows)
	if len(job.Cases) != len(req.CaptureIDs) {
		return comparisonBad("Select distinct, eligible captures from the current sample.")
	}
	return nil
}

// priceComparison estimates each destination's cost from its live prices.
// Recorded baseline answers of captures are not called again.
func (s *Service) priceComparison(ctx context.Context, account string, job *api.AIComparisonJob) comparisonFailure {
	priceStore, ok := s.Host.Store().(state.OutboundAIStore)
	if !ok {
		return comparisonUnavailable
	}
	plan := &job.Plan
	for _, t := range []*api.AIComparisonTarget{&plan.Baseline, &plan.Candidate, &plan.Judge} {
		if t == &plan.Baseline && job.Request.AppID != "" {
			continue
		}
		prices, err := priceStore.GetOutboundAIPrices(ctx, account, t.IntegrationID)
		if err != nil {
			return comparisonUnavailable
		}
		if t.Estimate, ok = outbound.ComparisonEstimate(*t, prices.Entries, job.Cases, t == &plan.Judge); !ok {
			return comparisonBad("Every destination must have a model price within the evaluation limit.")
		}
	}
	return nil
}

// quoteComparison binds consent to exact examples, destinations, prices,
// budget and assertions. Newer unselected traffic does not invalidate a
// quote, so the eligible and excluded counts are left out of the hash (and
// of the plan, which the caller restores for a preview).
func quoteComparison(account, id string, job *api.AIComparisonJob) comparisonFailure {
	quote := job.Request.Quote
	job.Request.Quote = ""
	job.Plan.Eligible, job.Plan.Excluded = nil, nil
	encoded, err := json.Marshal(struct {
		Account, Route string
		Job            api.AIComparisonJob
	}{account, id, *job})
	job.Request.Quote = quote
	if err != nil {
		return comparisonUnavailable
	}
	job.Plan.Quote = fmt.Sprintf("%x", sha256.Sum256(encoded))
	return nil
}

// queueQuotedComparison queues an approved quote within its test budget.
func (s *Service) queueQuotedComparison(w http.ResponseWriter, ctx context.Context, store state.AIComparisonStore, account, id string, req api.AIComparisonRequest, job api.AIComparisonJob) {
	plan := &job.Plan
	if req.Quote != plan.Quote {
		httpkit.SkipIdempotentReplay(w)
		problem(w, http.StatusConflict, api.CodeConflict, "The comparison changed. Review a new estimate.")
		return
	}
	if plan.Baseline.Estimate+plan.Candidate.Estimate+plan.Judge.Estimate > req.Budget {
		httpkit.SkipIdempotentReplay(w)
		comparisonBad("The estimate exceeds the test budget.")(w)
		return
	}
	// Do not duplicate the fixture text when persisting the job.
	job.Request.Quote, job.Request.Fixtures = "", nil
	run, err := store.QueueComparison(ctx, account, id, job)
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "AI route not found")
	case errors.Is(err, state.ErrOutboundAIEvaluationLimit):
		api.WriteProblem(w, api.ErrOutboundAIEvaluationLimit(api.OutboundAIEvaluationsPerDay))
	case err != nil:
		comparisonUnavailable(w)
	default:
		// The response is stored for replay; the caller has the captured
		// prompts from the estimate.
		plan.ID, plan.State, plan.Previews = run, "pending", nil
		httpkit.WriteJSON(w, http.StatusAccepted, plan)
	}
}

func selectComparisonCaptures(job *api.AIComparisonJob, rows []state.AIComparisonCapture) {
	selected := map[string]bool{}
	for _, id := range job.Request.CaptureIDs {
		selected[id] = true
	}
	for _, row := range rows {
		var reason string
		switch {
		case row.Status < 200 || row.Status >= 300:
			reason = "provider_error"
		case row.Truncated:
			reason = "truncated"
		case len(row.Request) == 0 || len(row.Response) == 0:
			reason = "no_capture"
		}
		var messages []api.AIComparisonMessage
		if reason == "" {
			messages, reason = outbound.ComparisonMessages(row.Path, row.Request)
		}
		answer := outbound.ComparisonRecorded(row.Response, row.ContentType)
		if reason == "" && (strings.TrimSpace(answer) == "" || strings.Contains(answer, "[tool ")) {
			reason = "unsupported_answer"
		}
		if reason != "" {
			job.Plan.Excluded[reason]++
			continue
		}
		job.Plan.Eligible = append(job.Plan.Eligible, row.ID)
		if len(selected) == 0 {
			if job.Plan.Previews == nil {
				job.Plan.Previews = map[string]string{}
			}
			for i := len(messages) - 1; i >= 0; i-- {
				if messages[i].Role == "user" {
					text := []rune(messages[i].Content)
					job.Plan.Previews[row.ID] = string(text[:min(100, len(text))])
					break
				}
			}
		}
		if selected[row.ID] {
			job.Cases = append(job.Cases, api.AIComparisonCase{ID: row.ID, Messages: messages, Recorded: &api.AIComparisonAnswer{Text: answer, Cost: row.Cost, TTFB: row.TTFB}})
		}
	}
}
