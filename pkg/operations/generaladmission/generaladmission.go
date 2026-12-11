// Package generaladmission decides Operations beta admission
// (ADR-20261017102231 amendment 2). The preview cohort file names exact
// accounts, apps and tenants; general admission instead opens an app when
// the operator's hot switch operations_general_admission is on and the
// operations capability flag is on for the account that owns the app, with
// its plan and organization, so plan rules on that flag apply.
package generaladmission

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Capability is the product capability whose flag releases Operations.
const Capability = "operations"

// lookupTimeout bounds the owner reads one admission decision makes. A slow
// or failed read closes admission; the caller answers as a closed preview.
const lookupTimeout = 2 * time.Second

// Store reads the app and the account that owns it.
type Store interface {
	state.AppOwnerReader
	AppByID(context.Context, string) (state.App, error)
}

// Source is one daemon's view of general admission.
type Source struct {
	// Switch reads operations_general_admission. Nil is off.
	Switch func() bool
	Store  Store
	// Enabled decides a capability for a subject. Nil (no flag catalog, as in
	// unit fixtures) leaves the decision to the switch alone.
	Enabled func(capability string, subject platformflags.Subject) bool
}

// Allows reports whether account's app is open to every tenant and kind.
func (s Source) Allows(account, app string) bool {
	if s.Switch == nil || !s.Switch() || s.Store == nil || account == "" || app == "" {
		return false
	}
	// Admission paths do not carry a context to the gate; bound the reads.
	ctx, cancel := context.WithTimeout(context.Background(), lookupTimeout)
	defer cancel()
	owned, err := s.Store.AppByID(ctx, app)
	if err != nil || owned.AccountID != account {
		return false
	}
	owner, err := state.AppResourceAccount(ctx, s.Store, owned)
	if err != nil {
		return false
	}
	if s.Enabled == nil {
		return true
	}
	return s.Enabled(Capability, platformflags.Subject{AccountID: owner.ID, Plan: string(owner.Plan), OrgID: owned.OrgID})
}
