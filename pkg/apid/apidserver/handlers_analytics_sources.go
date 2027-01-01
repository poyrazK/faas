package apidserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Analytics event sources (ADR 20261205221000 §1–§4): environment ingest
// keys, the public POST /v1/events endpoint and request events.

type analyticsSourceScope struct {
	insightsScope
	sources state.AnalyticsSourceStore
}

func (sc analyticsSourceScope) flagScope() state.FeatureFlagScope {
	return state.FeatureFlagScope{AccountID: sc.acct.ID, ProjectID: sc.project.ID, EnvironmentID: sc.env.ID}
}

// analyticsSourceScopeFor is insightsScope plus the plan check: event
// sources need a plan that keeps analytics.
func (s *server) analyticsSourceScopeFor(w http.ResponseWriter, r *http.Request, acct state.Account) (analyticsSourceScope, bool) {
	// The plan refusal comes before insightsScope's platform flag: after the
	// beta flip product_analytics is off for Free by its plan rule, and Free
	// must get 402 plan_feature_gated (ADR-20261210122852 §2).
	if !s.analyticsPlanAllows(w, acct) {
		return analyticsSourceScope{}, false
	}
	sc, ok := s.insightsScope(w, r, acct)
	if !ok {
		return analyticsSourceScope{}, false
	}
	sources, ok := s.store.(state.AnalyticsSourceStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("analytics sources unavailable"))
		return analyticsSourceScope{}, false
	}
	return analyticsSourceScope{insightsScope: sc, sources: sources}, true
}

// analyticsExportScopeFor is analyticsSourceScopeFor for exports, which Free
// does not have (ADR-20261210122852 am. 5); an account that
// downgraded can still list and delete its destinations.
func (s *server) analyticsExportScopeFor(w http.ResponseWriter, r *http.Request, acct state.Account) (analyticsSourceScope, bool) {
	if !s.advancedAnalyticsAllows(w, acct) {
		return analyticsSourceScope{}, false
	}
	return s.analyticsSourceScopeFor(w, r, acct)
}

func analyticsIngestKeyResponse(k state.AnalyticsIngestKey) api.AnalyticsIngestKey {
	return api.AnalyticsIngestKey{ID: k.ID, Kind: k.Kind, Name: k.Name, KeyPrefix: k.KeyPrefix,
		AllowedOrigins: k.AllowedOrigins, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt}
}

func (s *server) listAnalyticsIngestKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	keys, err := sc.sources.ListAnalyticsIngestKeys(r.Context(), sc.env.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics ingest keys unavailable"))
		return
	}
	out := api.AnalyticsIngestKeyList{Keys: make([]api.AnalyticsIngestKey, 0, len(keys))}
	for _, k := range keys {
		out.Keys = append(out.Keys, analyticsIngestKeyResponse(k))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) createAnalyticsIngestKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	var req api.CreateAnalyticsIngestKeyRequest
	if !decodeJSONLimit(w, r, &req, 16<<10) {
		return
	}
	origins, problem := validateAnalyticsIngestKey(req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	secret, hash, display := newAnalyticsIngestKey(req.Kind)
	k, err := sc.sources.CreateAnalyticsIngestKey(r.Context(), state.AnalyticsIngestKeyCreate{Scope: sc.flagScope(), Kind: req.Kind,
		Name: req.Name, KeyHash: hash, KeyPrefix: display, AllowedOrigins: origins, CreatedBy: acct.ID, MaxKeys: api.AnalyticsIngestKeysPerEnvironment})
	if errors.Is(err, state.ErrAnalyticsIngestKeyLimit) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "analytics_ingest_key_limit", "Ingest key limit reached",
			"the environment already holds the maximum of active ingest keys; revoke one first").
			WithLimit(api.AnalyticsIngestKeysPerEnvironment, api.AnalyticsIngestKeysPerEnvironment))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics ingest keys unavailable"))
		return
	}
	s.audit.Emit(r.Context(), "insights.ingest_key_created", &acct.ID, map[string]any{"environment_id": sc.env.ID, "key_id": k.ID, "kind": k.Kind, "name": k.Name})
	out := analyticsIngestKeyResponse(k)
	out.Key = secret
	writeJSON(w, http.StatusCreated, out)
}

func (s *server) revokeAnalyticsIngestKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	revoked, err := sc.sources.RevokeAnalyticsIngestKey(r.Context(), sc.env.ID, r.PathValue("id"), time.Now())
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics ingest keys unavailable"))
		return
	}
	if !revoked {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Ingest key not found", "no active ingest key has that ID in this environment"))
		return
	}
	s.audit.Emit(r.Context(), "insights.ingest_key_revoked", &acct.ID, map[string]any{"environment_id": sc.env.ID, "key_id": r.PathValue("id")})
	w.WriteHeader(http.StatusNoContent)
}

// validateAnalyticsIngestKey checks a key request and returns its
// normalized origins.
func validateAnalyticsIngestKey(req api.CreateAnalyticsIngestKeyRequest) ([]string, *api.Problem) {
	if !flags.ValidEventName(req.Name) {
		return nil, api.ErrValidation("name must start with a lowercase letter, then up to 63 of a-z 0-9 _ . -")
	}
	switch req.Kind {
	case state.AnalyticsIngestKeyServer:
		if len(req.AllowedOrigins) > 0 {
			return nil, api.ErrValidation("a server key takes no allowed_origins; create a browser key for web pages")
		}
		return nil, nil
	case state.AnalyticsIngestKeyBrowser:
	default:
		return nil, api.ErrValidation("kind must be server or browser")
	}
	if len(req.AllowedOrigins) == 0 || len(req.AllowedOrigins) > api.AnalyticsIngestKeyOriginsMax {
		return nil, api.ErrValidation(fmt.Sprintf("a browser key needs 1 to %d allowed_origins", api.AnalyticsIngestKeyOriginsMax))
	}
	out := make([]string, 0, len(req.AllowedOrigins))
	for _, raw := range req.AllowedOrigins {
		origin, err := normalizeOrigin(raw)
		if err != nil {
			return nil, api.ErrValidation(err.Error())
		}
		out = append(out, origin)
	}
	return out, nil
}

// normalizeOrigin accepts scheme://host[:port] with an optional trailing
// slash; plain http is allowed only for localhost.
func normalizeOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(strings.TrimSpace(raw), "/"))
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("%q is not an origin: use https://host or https://host:port", raw)
	}
	// Browsers send an origin without its default port and with an ASCII host.
	host := strings.ToLower(u.Hostname())
	if ascii, err := idna.Lookup.ToASCII(host); err == nil {
		host = ascii
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" && (u.Scheme != "https" || port != "443") && (u.Scheme != "http" || port != "80") {
		host += ":" + port
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", fmt.Errorf("%q: origins use https (http only for localhost)", raw)
	}
	return u.Scheme + "://" + host, nil
}

// newAnalyticsIngestKey returns the key, its SHA-256 and the prefix shown
// in lists.
func newAnalyticsIngestKey(kind string) (secret string, hash []byte, display string) {
	prefix := api.AnalyticsServerKeyPrefix
	if kind == state.AnalyticsIngestKeyBrowser {
		prefix = api.AnalyticsBrowserKeyPrefix
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	secret = prefix + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(secret))
	return secret, sum[:], secret[:len(prefix)+6]
}

func (s *server) getAnalyticsSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	st, err := sc.sources.AnalyticsSettings(r.Context(), sc.env.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics settings unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, analyticsSettingsResponse(st))
}

func (s *server) updateAnalyticsSettings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	sc, ok := s.analyticsSourceScopeFor(w, r, acct)
	if !ok {
		return
	}
	var req api.UpdateAnalyticsSettingsRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	st, err := sc.sources.AnalyticsSettings(r.Context(), sc.env.ID)
	if err == nil && req.RequestEvents != nil {
		st, err = sc.sources.SetAnalyticsRequestEvents(r.Context(), sc.flagScope(), *req.RequestEvents, time.Now())
		s.audit.Emit(r.Context(), "insights.settings_updated", &acct.ID, map[string]any{"environment_id": sc.env.ID, "request_events": *req.RequestEvents})
	}
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics settings unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, analyticsSettingsResponse(st))
}

func analyticsSettingsResponse(st state.AnalyticsSettings) api.AnalyticsSettings {
	out := api.AnalyticsSettings{RequestEvents: st.RequestEvents}
	if !st.UpdatedAt.IsZero() {
		t := st.UpdatedAt
		out.UpdatedAt = &t
	}
	return out
}

// analyticsIngestLimiter rate limits POST /v1/events per key, in memory.
type analyticsIngestLimiter struct {
	mu   sync.Mutex
	keys map[string]*rate.Limiter
}

func (l *analyticsIngestLimiter) allow(keyID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil || len(l.keys) > 10_000 {
		l.keys = map[string]*rate.Limiter{}
	}
	lim, ok := l.keys[keyID]
	if !ok {
		lim = rate.NewLimiter(api.AnalyticsIngestKeyRequestsPerSecond, api.AnalyticsIngestKeyBurst)
		l.keys[keyID] = lim
	}
	return lim.Allow()
}

// ingestAnalyticsEventsPreflight answers CORS preflight for POST
// /v1/events. It cannot see the key, so it allows any origin; the POST
// itself checks the browser key's origins.
func ingestAnalyticsEventsPreflight(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" || r.Header.Get("Access-Control-Request-Method") != http.MethodPost {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Add("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", "POST")
	h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
	h.Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// ingestAnalyticsEvents is POST /v1/events (ADR 20261205221000 §2).
func (s *server) ingestAnalyticsEvents(w http.ResponseWriter, r *http.Request) {
	key, acct, ok := s.analyticsIngestKeyAuth(w, r)
	if !ok {
		return
	}
	store, ok := s.store.(state.FlagEventStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("analytics events unavailable"))
		return
	}
	var req api.IngestEventsRequest
	if !decodeJSONLimit(w, r, &req, api.FlagEventsMaxBodyBytes) {
		return
	}
	if problem := eventBatchProblem(len(req.Events), len(req.Identities), len(req.Profiles), 0); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	now := time.Now().UTC()
	anonymous := key.Kind == state.AnalyticsIngestKeyBrowser &&
		s.platformFlagFor(platformflags.AnalyticsAnonymousVisitors, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
	insights.CorrectEventTimes(req.Events, req.SentAt, now)
	events, invalid, err := s.analyticsIngestEvents(r, acct.ID, req.Events, now, anonymous)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics events unavailable"))
		return
	}
	source := state.AnalyticsSourceServer
	if key.Kind == state.AnalyticsIngestKeyBrowser {
		source = state.AnalyticsSourceBrowser
	}
	quota := s.flagEventQuota(acct)
	res, err := store.IngestFlagEvents(r.Context(), state.FlagEventIngest{Scope: key.Scope(), Quota: quota, MaxNames: api.FlagEventNamesMaxPerEnvironment,
		Events: events, Now: now, Analytics: true, MaxPropertyKeys: api.AnalyticsPropertyKeysMaxPerEnvironment, Source: source,
		Anonymous: anonymous, AnonymousQuota: api.Plan(acct.Plan).AnonymousEventsPerMonth()})
	if err != nil {
		s.log.Error("analytics events ingest", "err", err, "environment", key.EnvironmentID)
		api.WriteProblem(w, api.ErrInternal("analytics events unavailable"))
		return
	}
	identities, profiles, err := s.applyAnalyticsIdentities(r, key.EnvironmentID, source, api.Plan(acct.Plan), req.Identities, req.Profiles, now)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("analytics events unavailable"))
		return
	}
	if sources, ok := s.store.(state.AnalyticsSourceStore); ok {
		_ = sources.TouchAnalyticsIngestKey(r.Context(), key.ID, now)
	}
	out := api.FlagEventsResponse{Accepted: res.Accepted, Identities: identities, Profiles: profiles,
		Dropped: api.FlagEventsDropped{Quota: res.DroppedQuota, UnknownCustomer: res.DroppedUnknownCustomer, NameLimit: res.DroppedNameLimit, Invalid: invalid}}
	if key.Kind == state.AnalyticsIngestKeyServer { // a browser key's answer is public
		out.Month = api.FlagEventsMonth{Limit: quota, Accepted: res.MonthAccepted, Dropped: res.MonthDropped}
	}
	writeJSON(w, http.StatusOK, out)
}

// eventBatchProblem bounds an event batch: at most FlagEventsMaxBatch
// events, AnalyticsIdentitiesPerBatch identities, AnalyticsProfilesPerBatch
// profiles and FlagExposuresPerRequest exposures, and at least one of them.
func eventBatchProblem(events, identities, profiles, exposures int) *api.Problem {
	switch {
	case events > api.FlagEventsMaxBatch || events+identities+profiles+exposures == 0:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid event batch",
			"a batch carries 1 to 100 events, or only identities, profiles or exposures").WithLimit(api.FlagEventsMaxBatch, int64(events))
	case profiles > api.AnalyticsProfilesPerBatch:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid profile batch",
			"a batch carries at most 100 profiles").WithLimit(api.AnalyticsProfilesPerBatch, int64(profiles))
	case identities > api.AnalyticsIdentitiesPerBatch:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid identity batch",
			"a batch carries at most 100 identities").WithLimit(api.AnalyticsIdentitiesPerBatch, int64(identities))
	case exposures > api.FlagExposuresPerRequest:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid exposure batch",
			"a batch carries at most 100 exposures").WithLimit(api.FlagExposuresPerRequest, int64(exposures))
	}
	return nil
}

// linkAnalyticsIdentities records a batch's identities
// (ADR-20261220100138 §1) and returns the ones whose link holds; it
// returns nil when there are none.
func (s *server) linkAnalyticsIdentities(r *http.Request, environmentID, source string, in []api.AnalyticsIdentify, now time.Time) (*api.AnalyticsIdentitiesResult, []api.AnalyticsIdentify, error) {
	if len(in) == 0 {
		return nil, nil, nil
	}
	store, ok := s.store.(state.AnalyticsIdentityStore)
	if !ok {
		return nil, nil, errors.New("analytics identities unavailable")
	}
	res, accepted, err := insights.LinkIdentities(r.Context(), store, environmentID, source, in, now)
	if err != nil {
		s.log.Error("analytics identities", "err", err, "environment", environmentID)
	}
	return res, accepted, err
}

// applyAnalyticsIdentities records a batch's identities, then its profile
// changes (ADR-20261220100138 §1, §4), so a profile set for an anonymous
// identifier linked in the same batch reaches the user.
func (s *server) applyAnalyticsIdentities(r *http.Request, environmentID, source string, plan api.Plan, ids []api.AnalyticsIdentify, sets []api.AnalyticsProfileSet, now time.Time) (*api.AnalyticsIdentitiesResult, *api.AnalyticsProfilesResult, error) {
	identities, accepted, err := s.linkAnalyticsIdentities(r, environmentID, source, ids, now)
	if err != nil {
		return nil, nil, err
	}
	store, ok := s.store.(state.AnalyticsProfileStore)
	if !ok {
		return identities, nil, nil
	}
	profiles, err := insights.ApplyProfiles(r.Context(), store, environmentID, source, plan.AnalyticsProfilesMax(), accepted, sets, now)
	if err != nil {
		s.log.Error("analytics profiles", "err", err, "environment", environmentID)
	}
	return identities, profiles, err
}

// analyticsIngestKeyAuth checks the key, its origin rule, its rate limit,
// the account's release and plan. It writes the problem when it fails.
func (s *server) analyticsIngestKeyAuth(w http.ResponseWriter, r *http.Request) (state.AnalyticsIngestKey, state.Account, bool) {
	unauthorized := func(detail string) (state.AnalyticsIngestKey, state.Account, bool) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Ingest key required", detail))
		return state.AnalyticsIngestKey{}, state.Account{}, false
	}
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(raw, api.AnalyticsServerKeyPrefix) && !strings.HasPrefix(raw, api.AnalyticsBrowserKeyPrefix) {
		return unauthorized("send an environment ingest key as Authorization: Bearer gik_...")
	}
	sources, ok := s.store.(state.AnalyticsSourceStore)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("analytics events unavailable"))
		return state.AnalyticsIngestKey{}, state.Account{}, false
	}
	sum := sha256.Sum256([]byte(raw))
	key, err := sources.AnalyticsIngestKeyByHash(r.Context(), sum[:])
	if errors.Is(err, state.ErrNotFound) {
		return unauthorized("the ingest key is unknown or revoked")
	}
	if err != nil {
		return s.ingestLookupFailed(w, r, "ingest key", err)
	}
	if problem := analyticsIngestOriginProblem(w, r, key); problem != nil {
		api.WriteProblem(w, problem)
		return state.AnalyticsIngestKey{}, state.Account{}, false
	}
	if !s.analyticsIngestLimit.allow(key.ID) {
		w.Header().Set("Retry-After", "1")
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many event batches",
			fmt.Sprintf("an ingest key sends at most %d batches a second; batch more events per request", api.AnalyticsIngestKeyRequestsPerSecond)))
		return state.AnalyticsIngestKey{}, state.Account{}, false
	}
	acct, err := s.store.AccountByID(r.Context(), key.AccountID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return s.ingestLookupFailed(w, r, "account", err)
	}
	if err != nil || acct.Status != state.AccountActive {
		return unauthorized("the ingest key's account is not active")
	}
	if s.analyticsRetentionDays(acct) <= 0 ||
		!s.platformFlagFor(platformflags.ProductAnalytics, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)}) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Product analytics unavailable",
			"product analytics are not enabled for this account or plan"))
		return state.AnalyticsIngestKey{}, state.Account{}, false
	}
	return key, acct, true
}

// ingestLookupFailed answers a failed key or account read with a retryable
// 503, never 401: a 401 counts toward the per-IP auth-failure limit on
// /v1/events, so a database hiccup under load would lock out every valid key
// sent from that address for a minute (prod load run 2026-12-16).
func (s *server) ingestLookupFailed(w http.ResponseWriter, r *http.Request, what string, err error) (state.AnalyticsIngestKey, state.Account, bool) {
	if !errors.Is(err, context.Canceled) {
		s.log.WarnContext(r.Context(), "analytics ingest: "+what+" lookup", "err", err)
	}
	w.Header().Set("Retry-After", "1")
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Events temporarily unavailable",
		"Gregale could not check the ingest key; retry the batch"))
	return state.AnalyticsIngestKey{}, state.Account{}, false
}

// analyticsIngestOriginProblem applies the key kind's origin rule and sets
// the CORS headers for an allowed browser origin.
func analyticsIngestOriginProblem(w http.ResponseWriter, r *http.Request, key state.AnalyticsIngestKey) *api.Problem {
	origin := r.Header.Get("Origin")
	if key.Kind == state.AnalyticsIngestKeyServer {
		if origin != "" {
			return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Server key in a browser",
				"server ingest keys are secret and refused from web pages; revoke this key and create a browser key with allowed origins")
		}
		return nil
	}
	for _, allowed := range key.AllowedOrigins {
		if strings.EqualFold(origin, allowed) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			return nil
		}
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Origin not allowed",
		"this browser key accepts events only from its allowed origins; add the page's origin to a browser key")
}

// analyticsIngestEvents resolves customer references, drops reserved and
// invalid events and returns the rest with the invalid count.
func (s *server) analyticsIngestEvents(r *http.Request, accountID string, in []api.IngestEvent, now time.Time, anonymous bool) ([]state.FlagConversionEvent, int, error) {
	refs := []string{}
	for _, e := range in {
		if e.CustomerID == "" && e.CustomerRef != "" {
			refs = append(refs, e.CustomerRef)
		}
	}
	ids := map[string]string{}
	if sources, ok := s.store.(state.AnalyticsSourceStore); ok && len(refs) > 0 {
		var err error
		if ids, err = sources.PlatformTenantIDsByExternalRef(r.Context(), accountID, refs); err != nil {
			return nil, 0, err
		}
	}
	flat := make([]api.FlagEvent, 0, len(in))
	for _, e := range in {
		ev := e.FlagEvent
		if ev.CustomerID == "" && e.CustomerRef != "" {
			ev.CustomerID = ids[e.CustomerRef]
			if ev.CustomerID == "" {
				// Not a tenant of the account: dropped as unknown_customer.
				ev.CustomerID = "00000000-0000-0000-0000-000000000000"
			}
		}
		flat = append(flat, ev)
	}
	events, invalid := validFlagEvents(flat, now, anonymous)
	return events, invalid, nil
}
