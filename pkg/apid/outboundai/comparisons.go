package outboundai

import (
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
func (s *Service) Compare(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, id, ok := s.comparisonStore(w, r, acct)
	if !ok {
		return
	}
	var req api.AIComparisonRequest
	bad := func(detail string) { problem(w, http.StatusBadRequest, api.CodeValidation, detail) }
	if httpkit.DecodeJSONSized(r, &req, api.AIComparisonMaxBytes) != nil || !req.Valid() {
		bad("Choose a second target, a judge, a test budget and either text fixtures or captures from one app.")
		return
	}
	if app, err := uuid.Parse(req.AppID); err == nil {
		req.AppID = app.String()
	}
	if !s.comparisonApp(w, r, acct, req.AppID) {
		return
	}
	routes, ok := s.routeStore(w)
	if !ok {
		return
	}
	route, err := routes.GetOutboundAIRoute(r.Context(), acct.ID, id)
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, "AI route not found")
		return
	}
	if err != nil {
		comparisonUnavailable(w)
		return
	}
	if len(route.Targets) < req.Target {
		bad("The target is no longer on this route.")
		return
	}
	base, next := route.Targets[0], route.Targets[req.Target-1]
	if base.Model == "" {
		base.Model = req.Model
	}
	if next.Model == "" {
		next.Model = req.Model
	}
	if base.Model == "" || next.Model == "" {
		bad("Supply a model for unpinned route targets.")
		return
	}
	bindings, ok := s.Host.Store().(state.OutboundBindingStore)
	if !ok {
		comparisonUnavailable(w)
		return
	}
	offers, err := bindings.ListOutboundIntegrationOffers(r.Context(), acct.ID)
	if err != nil {
		comparisonUnavailable(w)
		return
	}
	providers := map[string]string{}
	for _, o := range offers {
		if o.Enabled && o.OwnerKind == "customer" && o.AccountID == acct.ID {
			providers[o.ID] = o.AIProvider
		}
	}
	target := func(id, model string) api.AIComparisonTarget {
		return api.AIComparisonTarget{IntegrationID: id, Provider: providers[id], Model: model}
	}
	job := api.AIComparisonJob{Request: req, Plan: api.AIComparison{State: "ready", Target: req.Target,
		Baseline: target(base.IntegrationID, base.Model), Candidate: target(next.IntegrationID, next.Model), Judge: target(req.JudgeIntegrationID, req.JudgeModel), Excluded: map[string]int{}}}
	plan := &job.Plan
	for _, t := range []api.AIComparisonTarget{plan.Baseline, plan.Candidate, plan.Judge} {
		if t.Provider == "" {
			bad("Choose enabled, account-owned AI integrations.")
			return
		}
	}
	for i, text := range req.Fixtures {
		job.Cases = append(job.Cases, api.AIComparisonCase{ID: fmt.Sprintf("fixture-%d", i+1), Messages: []api.AIComparisonMessage{{Role: "user", Content: text}}})
	}
	if req.AppID != "" {
		actual := req.CaptureModel
		if actual == "" {
			actual = base.Model
		}
		rows, err := store.ComparisonCaptures(r.Context(), acct.ID, id, base.IntegrationID, actual, req.AppID, req.Feature)
		if err != nil {
			comparisonUnavailable(w)
			return
		}
		selectComparisonCaptures(&job, rows)
		if len(job.Cases) != len(req.CaptureIDs) {
			bad("Select distinct, eligible captures from the current sample.")
			return
		}
	}
	if len(job.Cases) == 0 {
		httpkit.WriteJSON(w, http.StatusOK, plan)
		return
	}
	priceStore, ok := s.Host.Store().(state.OutboundAIStore)
	if !ok {
		comparisonUnavailable(w)
		return
	}
	for _, t := range []*api.AIComparisonTarget{&plan.Baseline, &plan.Candidate, &plan.Judge} {
		if t == &plan.Baseline && req.AppID != "" {
			continue
		}
		prices, err := priceStore.GetOutboundAIPrices(r.Context(), acct.ID, t.IntegrationID)
		if err != nil {
			comparisonUnavailable(w)
			return
		}
		t.Estimate, ok = outbound.ComparisonEstimate(*t, prices.Entries, job.Cases, t == &plan.Judge)
		if !ok {
			bad("Every destination must have a model price within the evaluation limit.")
			return
		}
	}
	// Bind consent to exact examples, destinations, prices, budget and assertions.
	// Newer unselected traffic does not invalidate a quote.
	job.Request.Quote = ""
	eligible, excluded := plan.Eligible, plan.Excluded
	plan.Eligible, plan.Excluded = nil, nil
	encoded, err := json.Marshal(struct {
		Account, Route string
		Job            api.AIComparisonJob
	}{acct.ID, id, job})
	if err != nil {
		comparisonUnavailable(w)
		return
	}
	plan.Quote = fmt.Sprintf("%x", sha256.Sum256(encoded))
	if req.Quote == "" {
		plan.Eligible, plan.Excluded = eligible, excluded
		httpkit.WriteJSON(w, http.StatusOK, plan)
		return
	}
	if req.Quote != plan.Quote {
		problem(w, http.StatusConflict, api.CodeConflict, "The comparison changed. Review a new estimate.")
		return
	}
	if plan.Baseline.Estimate+plan.Candidate.Estimate+plan.Judge.Estimate > req.Budget {
		bad("The estimate exceeds the test budget.")
		return
	}
	// Do not duplicate the fixture text when persisting the job.
	job.Request.Fixtures = nil
	run, err := store.QueueComparison(r.Context(), acct.ID, id, job)
	if errors.Is(err, state.ErrNotFound) {
		httpkit.NotFound(w, "AI route not found")
		return
	}
	if errors.Is(err, state.ErrOutboundAIEvaluationLimit) {
		api.WriteProblem(w, api.ErrOutboundAIEvaluationLimit(api.OutboundAIEvaluationsPerDay))
		return
	}
	if err != nil {
		comparisonUnavailable(w)
		return
	}
	plan.ID, plan.State = run, "pending"
	httpkit.WriteJSON(w, http.StatusAccepted, plan)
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
