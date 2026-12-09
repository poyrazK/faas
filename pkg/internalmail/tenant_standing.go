package internalmail

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	q "github.com/onebox-faas/faas/pkg/internalmail/sqlc"
)

// Customer email abuse controls (ADR-20261209094951 §7, slice 4).
//
// Every tenant has a standing. After each bounce or complaint maild judges
// the tenant's hard bounce and complaint rates over its recent sends
// (customer_email_policy.abuse): past the warn level it is warned, past the
// pause level it is paused. Operators suspend a tenant (the kill switch) and
// apid holds one on an account abuse signal. A paused, suspended or held
// tenant's new sends are refused and its queued mail waits; only an operator
// resumes it, naming the standing revision they reviewed. New senders also
// ramp up: a daily cap that starts at ramp.first_day and doubles on each
// later sending day while the tenant is not warned.

// TenantStandingPath is the operator API root for tenant standings.
const TenantStandingPath = OperationsPath + "/tenants"

// TenantStanding is a tenant's abuse standing. State is "ok" when the tenant
// is in good standing.
type TenantStanding struct {
	Namespace  string     `json:"namespace,omitempty"`
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Samples    int64      `json:"samples"`
	Bounces    int64      `json:"bounces"`
	Complaints int64      `json:"complaints"`
	Revision   int64      `json:"revision,omitempty"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
}

// TenantResumeRequest resumes a paused, suspended or held tenant.
type TenantResumeRequest struct {
	OperatorAuditInput
	ExpectedRevision  *int64 `json:"expected_revision"`
	ConfirmedReviewed bool   `json:"confirmed_reviewed"`
}

func (r TenantResumeRequest) Validate() error {
	if r.OperatorAuditInput.Validate() != nil || r.ExpectedRevision == nil || *r.ExpectedRevision < 1 || !r.ConfirmedReviewed {
		return ErrInvalid
	}
	return nil
}

var (
	// ErrTenantPaused refuses a send from a paused, suspended or held tenant.
	ErrTenantPaused = errors.New("internal mail customer sending is paused")
	// ErrRampLimit is a new sender's send past today's ramp cap.
	ErrRampLimit = errors.New("internal mail new sender daily cap reached")
	// ErrStandingRevision means the standing changed since it was reviewed.
	ErrStandingRevision = errors.New("internal mail tenant standing revision changed")
)

func blockingStanding(state string) bool {
	return state == api.CustomerEmailStandingPaused || state == api.CustomerEmailStandingSuspended || state == api.CustomerEmailStandingHeld
}

func standingRow(r q.InternalMailTenantStanding) TenantStanding {
	updated := r.UpdatedAt.Time
	return TenantStanding{Namespace: r.Namespace, State: r.State, Reason: r.Reason, Samples: r.Samples, Bounces: r.Bounces,
		Complaints: r.Complaints, Revision: r.Revision, UpdatedAt: &updated}
}

// standing reads a tenant's standing; a tenant without a row is "ok".
func (s *PGStore) standing(ctx context.Context, db q.DBTX, namespace string) (TenantStanding, error) {
	r, err := s.queries.TenantStanding(ctx, db, namespace)
	if errors.Is(err, pgx.ErrNoRows) {
		return TenantStanding{Namespace: namespace, State: "ok"}, nil
	}
	if err != nil {
		return TenantStanding{}, err
	}
	return standingRow(r), nil
}

type rampKey struct{}

// withRamp carries the live ramp policy from the tenant send path to
// admission.
func withRamp(ctx context.Context, firstDay int) context.Context {
	return context.WithValue(ctx, rampKey{}, firstDay)
}

// tenantAdmission refuses a send from a blocked tenant and enforces the new
// sender ramp, inside the admission transaction. today is the tenant's
// recipients admitted so far this UTC day.
func (s *PGStore) tenantAdmission(ctx context.Context, tx pgx.Tx, today int64, count int) error {
	st, err := s.queries.TenantStandingForUpdate(ctx, tx, s.namespace)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil && blockingStanding(st.State) {
		return ErrTenantPaused
	}
	firstDay, _ := ctx.Value(rampKey{}).(int)
	if firstDay < 1 || firstDay >= s.dailyLimit {
		return nil
	}
	dayCap, err := s.queries.TenantRampDay(ctx, tx, q.TenantRampDayParams{Namespace: s.namespace, FirstDay: int64(firstDay),
		Grow: st.State != api.CustomerEmailStandingWarned, MaxCap: int64(s.dailyLimit)})
	if err != nil {
		return err
	}
	if today+int64(count) > dayCap {
		return ErrRampLimit
	}
	return nil
}

// rampCap is the tenant's daily cap today as admission would set it, for
// the usage view. It does not advance the ramp.
func (s *PGStore) rampCap(ctx context.Context, firstDay int, warned bool) (int64, error) {
	limit := int64(s.dailyLimit)
	if firstDay < 1 || int64(firstDay) >= limit {
		return limit, nil
	}
	r, err := s.queries.TenantRamp(ctx, s.pool, s.namespace)
	if errors.Is(err, pgx.ErrNoRows) {
		return int64(firstDay), nil
	}
	if err != nil {
		return 0, err
	}
	today := time.Now().UTC().Truncate(24 * time.Hour)
	if r.Day.Time.Before(today) && !warned {
		return min(r.DayCap*2, limit), nil
	}
	return r.DayCap, nil
}

// judgeStanding re-evaluates a tenant after a report: it escalates to warned
// or paused, or clears a warning the tenant's record no longer supports.
func (s *Service) judgeStanding(ctx context.Context) error {
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace == "" {
		return nil
	}
	abuse := s.Policy.Load().Abuse
	w, err := store.queries.TenantAbuseWindow(ctx, store.pool, q.TenantAbuseWindowParams{Namespace: store.namespace,
		WindowDays: int32(abuse.WindowDays), WindowRecipients: int32(abuse.WindowRecipients)})
	if err != nil {
		return err
	}
	state, reason := abuse.Standing(w.Samples, w.Bounces, w.Complaints)
	if state == "" {
		return store.queries.ClearTenantWarning(ctx, store.pool, store.namespace)
	}
	_, err = store.queries.EscalateTenantStanding(ctx, store.pool, q.EscalateTenantStandingParams{Namespace: store.namespace,
		State: state, Reason: reason, Samples: w.Samples, Bounces: w.Bounces, Complaints: w.Complaints})
	if errors.Is(err, pgx.ErrNoRows) {
		// Already paused, suspended or held: only an operator lowers it.
		return nil
	}
	return err
}

// standingStore returns the platform store for operator standing changes.
func (s *Service) standingStore() (*PGStore, error) {
	if !s.operationsEnabled() || !s.tenantsEnabled() {
		return nil, ErrDisabled
	}
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace != "" {
		return nil, ErrInvalid
	}
	return store, nil
}

// SuspendTenant is the operator kill switch: it holds the tenant's queued
// mail and refuses new sends until an operator resumes it.
func (s *Service) SuspendTenant(ctx context.Context, namespace string, input OperatorAuditInput) (OperationRecord, error) {
	store, err := s.standingStore()
	if err != nil {
		return OperationRecord{}, err
	}
	if !validTenantNamespace(namespace) {
		return OperationRecord{}, ErrInvalid
	}
	enabled := func() bool { return s.operationsEnabled() && s.tenantsEnabled() }
	return store.operatorMutation(ctx, input, "producer_suspend", "tenant:"+namespace, input, enabled, func(tx pgx.Tx) (any, error) {
		return store.holdStanding(ctx, tx, namespace, api.CustomerEmailStandingSuspended, "operator")
	})
}

// ResumeTenant returns a tenant to good standing after review.
func (s *Service) ResumeTenant(ctx context.Context, namespace string, input TenantResumeRequest) (OperationRecord, error) {
	store, err := s.standingStore()
	if err != nil {
		return OperationRecord{}, err
	}
	if !validTenantNamespace(namespace) || input.Validate() != nil {
		return OperationRecord{}, ErrInvalid
	}
	enabled := func() bool { return s.operationsEnabled() && s.tenantsEnabled() }
	return store.operatorMutation(ctx, input.OperatorAuditInput, "producer_resume", "tenant:"+namespace, input, enabled, func(tx pgx.Tx) (any, error) {
		n, err := store.queries.ResumeTenantStanding(ctx, tx, q.ResumeTenantStandingParams{Namespace: namespace, Revision: *input.ExpectedRevision})
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, ErrStandingRevision
		}
		return TenantStanding{Namespace: namespace, State: "ok"}, nil
	})
}

// holdStanding sets a blocking standing; setting the one already in place
// returns it unchanged.
func (s *PGStore) holdStanding(ctx context.Context, db q.DBTX, namespace, state, reason string) (TenantStanding, error) {
	r, err := s.queries.HoldTenantStanding(ctx, db, q.HoldTenantStandingParams{Namespace: namespace, State: state, Reason: reason})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.standing(ctx, db, namespace)
	}
	if err != nil {
		return TenantStanding{}, err
	}
	return standingRow(r), nil
}

func (s *Service) registerTenantStanding(mux *http.ServeMux) {
	mux.HandleFunc("GET "+TenantStandingPath, s.getTenantStandings)
	mux.HandleFunc("GET "+TenantStandingPath+"/{ns}/standing", s.getTenantStanding)
	mux.HandleFunc("POST "+TenantStandingPath+"/{ns}/suspend", s.postTenantSuspend)
	mux.HandleFunc("POST "+TenantStandingPath+"/{ns}/resume", s.postTenantResume)
}

func (s *Service) getTenantStandings(w http.ResponseWriter, r *http.Request) {
	store, err := s.standingStore()
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	list, err := operatorList(r, false, false)
	if err != nil || list.After != "" && !validTenantNamespace(list.After) {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	rows, err := store.queries.TenantStandings(r.Context(), store.pool, q.TenantStandingsParams{After: list.After, Limit: int32(list.Limit + 1)})
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	page := OperatorPage[TenantStanding]{Items: []TenantStanding{}}
	for i, row := range rows {
		if i == list.Limit {
			page.Next = page.Items[i-1].Namespace
			break
		}
		page.Items = append(page.Items, standingRow(row))
	}
	respond(w, page, nil, http.StatusOK)
}

func (s *Service) getTenantStanding(w http.ResponseWriter, r *http.Request) {
	store, err := s.standingStore()
	if err != nil {
		respond(w, nil, err, 0)
		return
	}
	if !validTenantNamespace(r.PathValue("ns")) {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	st, err := store.standing(r.Context(), store.pool, r.PathValue("ns"))
	respond(w, st, err, http.StatusOK)
}

func (s *Service) postTenantSuspend(w http.ResponseWriter, r *http.Request) {
	var input OperatorAuditInput
	if !decode(w, r, &input) {
		return
	}
	record, err := s.SuspendTenant(r.Context(), r.PathValue("ns"), input)
	respond(w, record, err, http.StatusOK)
}

func (s *Service) postTenantResume(w http.ResponseWriter, r *http.Request) {
	var input TenantResumeRequest
	if !decode(w, r, &input) {
		return
	}
	record, err := s.ResumeTenant(r.Context(), r.PathValue("ns"), input)
	respond(w, record, err, http.StatusOK)
}

// TenantStandingsPath lists, for apid, tenant standings whose owner has not
// been told yet: warned or paused at a revision past the notified one.
const TenantStandingsPath = TenantPath + "/standings"

// postTenantHold is apid's account abuse hold: the tenant's queued mail
// waits and new sends are refused until an operator resumes it. Holding a
// held tenant is a no-op; an operator suspension stays a suspension.
func (s *Service) postTenantHold(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace == "" {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	current, err := store.standing(r.Context(), store.pool, store.namespace)
	if err != nil || current.State == api.CustomerEmailStandingSuspended {
		respond(w, current, err, http.StatusOK)
		return
	}
	st, err := store.holdStanding(r.Context(), store.pool, store.namespace, api.CustomerEmailStandingHeld, "account_abuse")
	respond(w, st, err, http.StatusOK)
}

// postStandingNotified records that apid told the owner about a revision.
func (s *Service) postStandingNotified(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision int64 `json:"revision"`
	}
	if !decode(w, r, &input) {
		return
	}
	store, ok := s.Store.(*PGStore)
	if !ok || s.tenantNamespace == "" || input.Revision < 1 {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	n, err := store.queries.MarkTenantStandingNotified(r.Context(), store.pool, q.MarkTenantStandingNotifiedParams{Namespace: store.namespace, Revision: input.Revision})
	if err == nil && n != 1 {
		err = ErrStandingRevision
	}
	respond(w, map[string]string{"status": "notified"}, err, http.StatusOK)
}

func (s *Service) getUnnotifiedStandings(w http.ResponseWriter, r *http.Request) {
	store, ok := s.Store.(*PGStore)
	if !s.tenantsEnabled() {
		http.NotFound(w, r)
		return
	}
	if !ok || s.tenantNamespace != "" || r.URL.RawQuery != "" {
		respond(w, nil, ErrInvalid, 0)
		return
	}
	rows, err := store.queries.UnnotifiedTenantStandings(r.Context(), store.pool, api.CustomerMailStandingNoticeBatch)
	out := struct {
		Items []TenantStanding `json:"items"`
	}{Items: []TenantStanding{}}
	for _, row := range rows {
		out.Items = append(out.Items, standingRow(row))
	}
	respond(w, out, err, http.StatusOK)
}
