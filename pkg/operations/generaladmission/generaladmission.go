// Package generaladmission decides Operations beta admission
// (ADR-20261017102231 amendment 2). The preview cohort file names exact
// accounts, apps and tenants; general admission instead opens an app when
// the operator's hot switch operations_general_admission is on and the
// operations capability flag is on for the account that owns the app, with
// its plan and organization, so plan rules on that flag apply. The hot list
// operations_general_admission_kinds narrows which execution families open.
package generaladmission

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Capability is the product capability whose flag releases Operations.
const Capability = "operations"

// Reasons an enabled switch did not open an app, reported by `operation
// doctor` in place of the cohort file's code.
const (
	ReasonFlagOff     = "general_admission_flag_off"
	ReasonOwnerClosed = "general_admission_owner_inactive"
	ReasonUnavailable = "general_admission_unavailable"
)

const (
	// lookupTimeout bounds the owner reads of one decision. The gate's
	// callers carry no context to it; a slow or failed read closes admission.
	lookupTimeout = 2 * time.Second
	// ownerTTL is how long an app's owner (plan, organization, status) is
	// reused. The switch, the kinds and the flag are read on every decision.
	ownerTTL = 10 * time.Second
	// warnEvery throttles lookup-failure warnings during a database outage.
	warnEvery = 30 * time.Second
)

// Store reads the app and the account that owns it.
type Store interface {
	state.AppOwnerReader
	AppByID(context.Context, string) (state.App, error)
}

// Config is one daemon's view of general admission.
type Config struct {
	// Switch reads operations_general_admission. Nil is off.
	Switch func() bool
	// Kinds reads operations_general_admission_kinds. Nil opens every kind.
	Kinds func() []string
	Store Store
	// Enabled decides a capability for a subject. Nil (no flag catalog, as in
	// unit fixtures) leaves the decision to the switch alone.
	Enabled func(capability string, subject platformflags.Subject) bool
	Log     *slog.Logger
	Now     func() time.Time
}

// Source decides general admission and keeps the owner cache. Build it with
// New; pass its Decide to the preview gate.
type Source struct {
	Config
	owners   sync.Map // app ID -> cachedOwner
	lastWarn atomic.Int64
}

type cachedOwner struct {
	subject platformflags.Subject
	active  bool
	until   time.Time
}

// New returns a Source for cfg.
func New(cfg Config) *Source {
	return &Source{Config: cfg}
}

// Decide answers for one app. Callers have already authorized the account
// for the app, so the decision rests on the app's owner alone: an
// organization member who did not create the app is admitted like its
// creator.
func (s *Source) Decide(_ string, app string) operations.GeneralDecision {
	if s == nil || s.Switch == nil || !s.Switch() {
		return operations.GeneralDecision{}
	}
	if s.Store == nil || app == "" {
		return operations.GeneralDecision{Reason: ReasonUnavailable}
	}
	owner, ok := s.owner(app)
	if !ok {
		return operations.GeneralDecision{Reason: ReasonUnavailable}
	}
	if !owner.active {
		return operations.GeneralDecision{Reason: ReasonOwnerClosed}
	}
	if s.Enabled != nil && !s.Enabled(Capability, owner.subject) {
		return operations.GeneralDecision{Reason: ReasonFlagOff}
	}
	kinds := operations.ExecutionKinds()
	if s.Kinds != nil {
		kinds = s.Kinds()
	}
	return operations.GeneralDecision{Open: true, Kinds: kinds}
}

func (s *Source) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// owner reads the app's owner, reusing a recent answer. Only successful
// reads are kept, so a failure is retried on the next decision.
func (s *Source) owner(app string) (cachedOwner, bool) {
	now := s.now()
	if v, ok := s.owners.Load(app); ok {
		if c := v.(cachedOwner); now.Before(c.until) {
			return c, true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	owned, err := s.Store.AppByID(ctx, app)
	if err != nil {
		s.warn("app", app, err)
		return cachedOwner{}, false
	}
	c := cachedOwner{until: now.Add(ownerTTL)}
	if owned.Status == state.AppDeleted || owned.DeletedAt != nil {
		s.owners.Store(app, c)
		return c, true
	}
	acct, err := state.AppResourceAccount(ctx, s.Store, owned)
	if err != nil {
		s.warn("owner", app, err)
		return cachedOwner{}, false
	}
	c.active = acct.Active()
	c.subject = platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan), OrgID: owned.OrgID}
	s.owners.Store(app, c)
	return c, true
}

func (s *Source) warn(what, app string, err error) {
	if s.Log == nil {
		return
	}
	now := s.now().UnixNano()
	last := s.lastWarn.Load()
	if now-last < int64(warnEvery) || !s.lastWarn.CompareAndSwap(last, now) {
		return
	}
	s.Log.Warn("operations: general admission lookup failed; admission closed for the app", "read", what, "app_id", app, "err", err)
}

// DefaultKinds is operations_general_admission_kinds before any operator
// write: every execution family.
const DefaultKinds = "http,workflow,job"

// ValidateKindsSetting checks a stored operations_general_admission_kinds
// value: a JSON string listing execution families, possibly none.
func ValidateKindsSetting(raw json.RawMessage) error {
	var list string
	if err := json.Unmarshal(raw, &list); err != nil {
		return fmt.Errorf("operations_general_admission_kinds must be a string: %w", err)
	}
	_, err := operations.ParseExecutionKinds(list)
	return err
}

// KindsFromSetting reads a stored operations_general_admission_kinds value.
// A value it cannot read opens no kind, so a bad write fails closed.
func KindsFromSetting(raw json.RawMessage) []string {
	var list string
	if err := json.Unmarshal(raw, &list); err != nil {
		return []string{}
	}
	kinds, err := operations.ParseExecutionKinds(list)
	if err != nil {
		return []string{}
	}
	return kinds
}
