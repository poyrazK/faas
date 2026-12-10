package internalmail

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Customer tenant namespaces (ADR-20261209094951).
//
// One maild process sends for every customer. Each customer's mail lives in
// its own tenant namespace, so every existing per-namespace control applies
// per customer unchanged: suppression, daily and pending budgets, pacing,
// holds, encryption fences, recovery and retention. apid is the only caller;
// it names the namespace from the authenticated account and authenticates
// with the tenant token, which authorizes nothing else.

const (
	// tenantNamespacePrefix marks customer namespaces. The platform
	// namespace and operator-configured namespaces never start with it.
	tenantNamespacePrefix = "t-"
	// TenantPath is the private tenant API root on the maild socket.
	TenantPath = APIPath + "/tenants"
)

var errTenantsDisabled = errors.New("internal mail: tenant namespaces are disabled")

// validTenantNamespace accepts "t-" followed by 32 lowercase hex characters,
// the form apid derives from an account or org UUID.
func validTenantNamespace(v string) bool {
	if !strings.HasPrefix(v, tenantNamespacePrefix) || len(v) != len(tenantNamespacePrefix)+32 {
		return false
	}
	for _, c := range v[len(tenantNamespacePrefix):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ValidTenantNamespace reports whether v is a tenant namespace.
func ValidTenantNamespace(v string) bool { return validTenantNamespace(v) }

// TenantNamespace returns the tenant namespace for an account or org UUID.
func TenantNamespace(ownerID string) (string, bool) {
	ns := tenantNamespacePrefix + strings.ReplaceAll(strings.ToLower(ownerID), "-", "")
	return ns, validTenantNamespace(ns)
}

func validateTenantToken(token, service, reports, operations string, feeds map[string]FeedbackSource, producers map[string]Producer) error {
	invalid := errors.New("internal mail: tenants require a separate tenant token of at least 32 bytes")
	if !validToken(token) || token == service || token == reports || token == operations {
		return invalid
	}
	for _, f := range feeds {
		if token == f.Token {
			return invalid
		}
	}
	for _, p := range producers {
		if token == p.Token || token == p.ReplacementToken {
			return invalid
		}
	}
	return nil
}

func (s *Service) tenantsEnabled() bool {
	return s.enabled() && s.TenantsEnabled != nil && s.TenantsEnabled()
}

type tenantCache struct {
	mu       sync.Mutex
	services map[string]*Service
}

var tenantCacheInit sync.Mutex

func (s *Service) cache() *tenantCache {
	tenantCacheInit.Lock()
	defer tenantCacheInit.Unlock()
	if s.tenants == nil {
		s.tenants = &tenantCache{services: map[string]*Service{}}
	}
	return s.tenants
}

// Tenant returns the service scoped to one customer tenant namespace. The
// first call for a namespace loads its durable encryption selection.
func (s *Service) Tenant(ctx context.Context, namespace string) (*Service, error) {
	if !s.tenantsEnabled() {
		return nil, errTenantsDisabled
	}
	if !validTenantNamespace(namespace) {
		return nil, ErrInvalid
	}
	c := s.cache()
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.services[namespace]; t != nil {
		return t, nil
	}
	base, ok := s.Store.(*PGStore)
	if !ok || s.TenantDomains.validate() != nil {
		return nil, ErrInvalid
	}
	limit := s.TenantDailyLimit
	if limit == 0 {
		limit = api.CustomerMailDefaultDailyRecipients
	}
	store, err := base.forTenant(namespace, limit, s.TenantDomains.TestZone)
	if err != nil {
		return nil, err
	}
	t := *s
	t.Store = store
	t.tenants = nil
	t.TenantsEnabled = nil
	t.TenantToken = ""
	t.Producers = nil
	t.ProducersEnabled = nil
	t.OnTick = nil
	t.Metrics = nil
	t.Monitoring = nil
	// Customers send to any address that passed admission validation; the
	// platform pilot allowlist does not apply to tenant namespaces.
	t.RecipientAllowed = tenantRecipientAllowed
	t.tenantDomains = s.TenantDomains
	t.tenantNamespace = namespace
	t.trust = &trustCache{}
	if codec, ok := s.Codec.(*KeyringCodec); ok {
		scoped, err := codec.forNamespace(namespace)
		if err != nil {
			return nil, err
		}
		if err := store.ConfigureEncryption(ctx, scoped); err != nil {
			return nil, err
		}
		t.Codec = scoped
	} else if codec, ok := s.Codec.(AgeCodec); ok {
		codec.Namespace = namespace
		t.Codec = codec
	} else {
		return nil, ErrInvalid
	}
	c.services[namespace] = &t
	return &t, nil
}

func tenantRecipientAllowed(address string) bool {
	parsed, err := parseAddress(address)
	return err == nil && parsed.Name == "" && strings.EqualFold(parsed.Address, address)
}

func (s *Service) registerTenants(mux *http.ServeMux) {
	scoped := func(h func(*Service, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			t, err := s.Tenant(r.Context(), r.PathValue("namespace"))
			if errors.Is(err, errTenantsDisabled) {
				http.NotFound(w, r)
				return
			}
			if err != nil {
				respond(w, nil, err, 0)
				return
			}
			h(t, w, r)
		}
	}
	root := TenantPath + "/{namespace}"
	mux.HandleFunc("POST "+root+"/domains", scoped((*Service).postDomain))
	mux.HandleFunc("GET "+root+"/domains/{id}", scoped((*Service).getDomain))
	mux.HandleFunc("POST "+root+"/domains/{id}/verify", scoped((*Service).postVerify))
	mux.HandleFunc("POST "+root+"/domains/{id}/disable", scoped((*Service).postDisable))
	mux.HandleFunc("GET "+root+"/messages/{id}", scoped((*Service).getMessage))
	mux.HandleFunc("GET "+root+"/messages/{id}/events", scoped((*Service).getEvents))
	mux.HandleFunc("GET "+root+"/domains", scoped((*Service).getTenantDomains))
	mux.HandleFunc("POST "+root+"/sends", scoped((*Service).postTenantSend))
	mux.HandleFunc("GET "+root+"/usage", scoped((*Service).getTenantUsage))
	mux.HandleFunc("GET "+root+"/messages", scoped((*Service).getTenantMessages))
	mux.HandleFunc("GET "+root+"/suppressions", scoped((*Service).getTenantSuppressions))
	mux.HandleFunc("POST "+root+"/suppressions", scoped((*Service).postTenantSuppression))
	mux.HandleFunc("POST "+root+"/suppressions/release", scoped((*Service).postTenantSuppressionRelease))
	mux.HandleFunc("POST "+root+"/test-domain", scoped((*Service).postTestDomain))
	mux.HandleFunc("POST "+root+"/hold", scoped((*Service).postTenantHold))
	mux.HandleFunc("POST "+root+"/standing/notified", scoped((*Service).postStandingNotified))
	mux.HandleFunc("GET "+TenantStandingsPath, s.getUnnotifiedStandings)
}

// TenantMonthlyLimitHeader carries the account's monthly recipient limit
// on a tenant send. apid sets it from the plan allowance; maild checks it in
// the admission transaction.
const TenantMonthlyLimitHeader = "X-Gregale-Monthly-Limit"

// TenantUsage is a tenant's recipient counts.
type TenantUsage struct {
	Month   int64 `json:"month"`
	Today   int64 `json:"today"`
	Pending int64 `json:"pending"`
	// DailyLimit is today's cap: the new-sender ramp or the tenant limit.
	DailyLimit int64          `json:"daily_limit"`
	Standing   TenantStanding `json:"standing"`
}

func (s *Service) getTenantDomains(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !ok {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	list, err := operatorList(r, true, false)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	page, err := store.operatorDomains(r.Context(), list)
	respond(w, page, err, http.StatusOK)
}

func (s *Service) postTenantSend(w http.ResponseWriter, r *http.Request) {
	values := r.Header.Values(TenantMonthlyLimitHeader)
	if len(values) != 1 {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	limit, err := strconv.ParseInt(values[0], 10, 64)
	if err != nil || limit < 1 || limit > api.CustomerMailMaxMonthlyRecipients {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	ctx := withMonthlyLimit(r.Context(), limit)
	if values := r.Header.Values(TenantTestRecipientHeader); len(values) == 1 {
		ctx = withTestRecipient(ctx, values[0])
	}
	if values := r.Header.Values(TenantAccountCreatedHeader); len(values) == 1 {
		created, err := time.Parse(time.RFC3339, values[0])
		if err != nil {
			respond(w, nil, ErrInvalid, 0)
			return
		}
		ctx = withAccountCreated(ctx, created)
	}
	if values := r.Header.Values(TenantSenderAppHeader); len(values) > 0 {
		if len(values) != 1 || !canonicalSenderApp(values[0]) {
			respond(w, nil, ErrInvalid, 0)
			return
		}
		ctx = withSenderApp(ctx, values[0])
	}
	s.postMessage(w, r.WithContext(ctx))
}

func (s *Service) getTenantUsage(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !ok {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	month, err := store.monthRecipients(r.Context())
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	usage, err := store.queries.Quota(r.Context(), store.pool, store.namespace)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	standing, err := store.standing(r.Context(), store.pool, store.namespace)
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	standing.Namespace = ""
	limit, err := store.rampCap(r.Context(), s.Policy.Load().Ramp.FirstDay, standing.State == api.CustomerEmailStandingWarned)
	respond(w, TenantUsage{Month: month, Today: usage.Daily, Pending: usage.Pending, DailyLimit: limit, Standing: standing}, err, http.StatusOK)
}

func tenantRoute(path string) bool { return strings.HasPrefix(path, TenantPath+"/") }

// RunWorkers runs n concurrent delivery loops. Each pass serves the platform
// namespace, then every tenant namespace with due mail, starting at a
// different tenant per worker so one busy customer cannot starve the others.
// A loop that delivered something goes again at once; an idle loop waits
// for the poll interval.
func (s *Service) RunWorkers(ctx context.Context, n int, onError func(error)) {
	if n < 1 {
		n = 1
	}
	if n > api.InternalMailMaxDeliveryWorkers {
		n = api.InternalMailMaxDeliveryWorkers
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runWorker(ctx, i, onError)
		}()
	}
	wg.Wait()
}

func (s *Service) runWorker(ctx context.Context, index int, onError func(error)) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		busy := s.workerPass(ctx, index, onError)
		if s.OnTick != nil {
			s.OnTick()
		}
		if busy {
			timer.Reset(0)
		} else {
			timer.Reset(api.InternalMailPollInterval)
		}
	}
}

func (s *Service) workerPass(ctx context.Context, index int, onError func(error)) bool {
	report := func(err error) {
		if err != nil && ctx.Err() == nil && onError != nil {
			onError(err)
		}
	}
	busy, err := s.deliverPass(ctx)
	report(err)
	if !s.tenantsEnabled() || ctx.Err() != nil {
		return busy
	}
	store, ok := s.Store.(*PGStore)
	if !ok {
		return busy
	}
	listCtx, cancel := context.WithTimeout(ctx, api.InternalMailWorkerPassTimeout)
	due, err := store.dueTenantNamespaces(listCtx, api.CustomerMailDueTenantBatch)
	cancel()
	if err != nil {
		report(err)
		return busy
	}
	for i := range due {
		if ctx.Err() != nil {
			return busy
		}
		t, err := s.Tenant(ctx, due[(index+i)%len(due)])
		if err != nil {
			report(err)
			continue
		}
		delivered, err := t.deliverPass(ctx)
		report(err)
		busy = busy || delivered
	}
	return busy
}

func (s *Service) deliverPass(ctx context.Context) (bool, error) {
	passCtx, cancel := context.WithTimeout(ctx, api.InternalMailWorkerPassTimeout)
	defer cancel()
	return s.deliverNext(passCtx)
}
