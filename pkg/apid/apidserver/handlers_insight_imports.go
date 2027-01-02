package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Event history imports (ADR-20270101182500).

type insightImportScope struct {
	analyticsSourceScope
	imports state.AnalyticsImportStore
}

// insightImportScopeFor is analyticsSourceScopeFor plus the import store.
// With write, the import platform flag must be on too; listing and undoing
// imports work without it.
func (s *server) insightImportScopeFor(w http.ResponseWriter, r *http.Request, acct state.Account, write bool) (insightImportScope, bool) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return insightImportScope{}, false
	}
	if write && !s.platformFlagFor(platformflags.AnalyticsImport, flagSubject(r, acct)) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Event imports unavailable", "event imports are not enabled for this account").
			WithHint("An operator releases event imports account by account. Your credentials are not the cause."))
		return insightImportScope{}, false
	}
	imports, ok := s.store.(state.AnalyticsImportStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("event imports unavailable"))
		return insightImportScope{}, false
	}
	return insightImportScope{analyticsSourceScope: sc, imports: imports}, true
}

func insightImportResponse(i state.AnalyticsImport) api.InsightImport {
	return api.InsightImport{ID: i.ID, Name: i.Name, Status: i.Status, From: i.From, Until: i.Until, NextBatch: i.NextSeq,
		Accepted: i.Accepted, Dropped: i.Dropped, CreatedAt: i.CreatedAt, CompletedAt: i.CompletedAt}
}

func (s *server) listInsightImports(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightImportScopeFor(w, r, acct, false)
	if !ok {
		return
	}
	now, plan := time.Now(), api.Plan(acct.Plan)
	imports, err := sc.imports.ListAnalyticsImports(r.Context(), sc.env.ID)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	used, err := sc.imports.AnalyticsImportUsage(r.Context(), acct.ID, now)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	events, properties, err := sc.imports.AnalyticsRegisteredNames(r.Context(), sc.env.ID)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	out := api.InsightImportList{Imports: make([]api.InsightImport, 0, len(imports)), Earliest: api.AnalyticsImportEarliest(now, plan.AnalyticsRetentionDays()),
		Allowance: api.InsightImportAllowance{Limit: plan.AnalyticsImportEventsPerMonth(), Used: used},
		Names: api.InsightImportNames{Events: append([]string{}, events...), EventsMax: api.AnalyticsImportEventNamesMax,
			Properties: append([]string{}, properties...), PropertiesMax: api.AnalyticsImportPropertyKeysMax}}
	for _, i := range imports {
		out.Imports = append(out.Imports, insightImportResponse(i))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) startInsightImport(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightImportScopeFor(w, r, acct, true)
	if !ok {
		return
	}
	var req api.StartInsightImportRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	now, retention := time.Now().UTC(), api.Plan(acct.Plan).AnalyticsRetentionDays()
	from, until, err := insights.ImportRange(req, now, retention)
	if err != nil {
		writeInsightsError(w, err)
		return
	}
	imp, err := sc.imports.StartAnalyticsImport(r.Context(), state.AnalyticsImportStart{Scope: sc.flagScope(), Fingerprint: req.Fingerprint,
		Settings: req.Settings, Name: req.Name, From: from, Until: until, Now: now, ForgetBefore: now.AddDate(0, 0, -retention-1),
		MaxImports: api.AnalyticsImportsMaxPerEnvironment})
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	s.audit.Emit(r.Context(), "insights.import_started", &acct.ID, map[string]any{"environment_id": sc.env.ID, "import_id": imp.ID})
	writeJSON(w, http.StatusOK, insightImportResponse(imp))
}

func (s *server) addInsightImportBatch(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightImportScopeFor(w, r, acct, true)
	if !ok {
		return
	}
	id, ok := insightImportID(w, r)
	if !ok {
		return
	}
	var req api.InsightImportBatchRequest
	if !decodeJSONLimit(w, r, &req, api.AnalyticsImportBatchMaxBytes) {
		return
	}
	if p := insightImportBatchProblem(req); p != nil {
		api.WriteProblem(w, p)
		return
	}
	now, plan := time.Now().UTC(), api.Plan(acct.Plan)
	batch, err := s.insightImportBatch(r, sc, id, req, now)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	batch.Quota = plan.AnalyticsImportEventsPerMonth()
	res, err := sc.imports.AddAnalyticsImportBatch(r.Context(), batch)
	if errors.Is(err, state.ErrAnalyticsImportQuota) {
		s.writeInsightImportQuota(w, r, sc, batch)
		return
	}
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	out := api.InsightImportBatchResult{Import: insightImportResponse(res.Import), Accepted: res.Accepted, Replayed: res.Replayed}
	if !res.Replayed {
		out.Dropped = api.InsightImportDropped{Invalid: batch.Invalid, UnknownCustomer: res.DroppedUnknownCustomer, NameLimit: res.DroppedNameLimit}
	}
	writeJSON(w, http.StatusOK, out)
}

func insightImportBatchProblem(req api.InsightImportBatchRequest) *api.Problem {
	switch {
	case len(req.Identities) > api.AnalyticsIdentitiesPerBatch:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid import batch",
			"an import batch carries at most 100 identities").WithLimit(api.AnalyticsIdentitiesPerBatch, int64(len(req.Identities)))
	case len(req.Events) > api.AnalyticsImportBatchMaxEvents || req.Batch < 0 || (len(req.Events)+len(req.Identities) == 0 && !req.Last):
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid import batch",
			"a batch has a number from 0 and up to 1000 events; only the last one may be empty").WithLimit(api.AnalyticsImportBatchMaxEvents, int64(len(req.Events)))
	}
	return nil
}

// linkInsightImport records a batch's identities before its events: a batch
// counts as sent once its events are in, so a failure here is tried again.
// They follow the rule of a browser's identities and never re-point an
// identifier that live events already linked.
func (s *server) linkInsightImport(r *http.Request, sc insightImportScope, imp state.AnalyticsImport, req api.InsightImportBatchRequest, now time.Time) error {
	if imp.Status != state.AnalyticsImportRunning || req.Batch != imp.NextSeq {
		return nil
	}
	ids := make([]api.AnalyticsIdentify, 0, len(req.Identities))
	for _, id := range req.Identities {
		ids = append(ids, api.AnalyticsIdentify{AnonymousID: id.AnonymousID, Subject: id.Subject})
	}
	_, _, err := s.linkAnalyticsIdentities(r, sc.env.ID, state.AnalyticsSourceBrowser, ids, now)
	return err
}

// insightImportBatch links the batch's identities, resolves its customers and
// checks its events against the import's range. The range is checked again against now: an
// import that goes on later must not write days that were archived since.
func (s *server) insightImportBatch(r *http.Request, sc insightImportScope, id string, req api.InsightImportBatchRequest, now time.Time) (state.AnalyticsImportBatch, error) {
	imp, err := insightImportByID(r, sc, id)
	if err != nil {
		return state.AnalyticsImportBatch{}, err
	}
	if err := s.linkInsightImport(r, sc, imp, req, now); err != nil {
		return state.AnalyticsImportBatch{}, err
	}
	refs, ids := []string{}, map[string]string{}
	for _, e := range req.Events {
		if e.CustomerID == "" && e.CustomerRef != "" {
			refs = append(refs, e.CustomerRef)
		}
	}
	if len(refs) > 0 {
		if ids, err = sc.sources.PlatformTenantIDsByExternalRef(r.Context(), sc.acct.ID, refs); err != nil {
			return state.AnalyticsImportBatch{}, err
		}
	}
	from := imp.From
	if earliest := api.AnalyticsImportEarliest(now, api.Plan(sc.acct.Plan).AnalyticsRetentionDays()); earliest.After(from) {
		from = earliest
	}
	events, invalid := insights.ImportEvents(req.Events, ids, from, imp.Until)
	return state.AnalyticsImportBatch{Scope: sc.flagScope(), ImportID: id, Seq: req.Batch, Events: events, Invalid: invalid, Last: req.Last, Now: now,
		MaxNames: api.AnalyticsImportEventNamesMax, MaxPropertyKeys: api.AnalyticsImportPropertyKeysMax}, nil
}

// insightImportID is the route's import ID; one that is not a UUID is no
// import.
func insightImportID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Import not found", "the environment has no such import"))
		return "", false
	}
	return id.String(), true
}

func insightImportByID(r *http.Request, sc insightImportScope, id string) (state.AnalyticsImport, error) {
	imports, err := sc.imports.ListAnalyticsImports(r.Context(), sc.env.ID)
	if err != nil {
		return state.AnalyticsImport{}, err
	}
	for _, i := range imports {
		if i.ID == id {
			return i, nil
		}
	}
	return state.AnalyticsImport{}, state.ErrNotFound
}

func (s *server) deleteInsightImport(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.insightImportScopeFor(w, r, acct, false)
	if !ok {
		return
	}
	id, ok := insightImportID(w, r)
	if !ok {
		return
	}
	deleted, done, err := sc.imports.DeleteAnalyticsImport(r.Context(), sc.env.ID, id, api.AnalyticsSweepBatch)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	if done {
		s.audit.Emit(r.Context(), "insights.import_deleted", &acct.ID, map[string]any{"environment_id": sc.env.ID, "import_id": id})
	}
	writeJSON(w, http.StatusOK, api.InsightImportDeletion{Deleted: deleted, Done: done})
}

func (s *server) writeInsightImportQuota(w http.ResponseWriter, r *http.Request, sc insightImportScope, batch state.AnalyticsImportBatch) {
	used, err := sc.imports.AnalyticsImportUsage(r.Context(), sc.acct.ID, batch.Now)
	if err != nil {
		s.writeInsightImportError(w, r, err)
		return
	}
	api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, "analytics_import_quota_exceeded", "Import allowance used up",
		"the batch does not fit what is left of this month's import allowance; nothing of it was stored. The allowance starts again on the 1st (UTC)").
		WithLimit(batch.Quota, used))
}

func (s *server) writeInsightImportError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Import not found", "the environment has no such import"))
	case errors.Is(err, state.ErrAnalyticsImportLimit):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_import_limit", "Import limit reached",
			"the environment holds as many imports as it may; put several files in one import").
			WithLimit(api.AnalyticsImportsMaxPerEnvironment, api.AnalyticsImportsMaxPerEnvironment))
	case errors.Is(err, state.ErrAnalyticsImportSettings):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_import_exists", "Files already imported",
			"these files were imported with other settings; delete that import first, or its events would count twice"))
	case errors.Is(err, state.ErrAnalyticsImportState):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_import_closed", "Import closed", "the import is complete or being deleted and takes no more events"))
	case errors.Is(err, state.ErrAnalyticsImportSequence):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_import_out_of_order", "Import batch out of order", "send the batch the import's next_batch names"))
	default:
		s.log.ErrorContext(r.Context(), "analytics import", "err", err)
		api.WriteProblem(w, api.ErrInternal("event imports unavailable"))
	}
}
