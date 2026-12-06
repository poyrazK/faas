// Package releasewriter advances a same-database release using a retained
// intent. Every side effect has an exact replay key; losing a reply is not
// proof that an effect did not happen.
package releasewriter

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type Phase string

const (
	Reserved  Phase = "reserved"
	Fenced    Phase = "fenced"
	Retired   Phase = "retired"
	Delivered Phase = "delivered"
	Published Phase = "published"
)

var ErrPending = errors.New("single-writer handoff waiting for evidence")
var ErrConflict = errors.New("single-writer handoff identity or phase changed")

// Intent is immutable after reservation. The backend generation names the
// database incarnation, not the application release or binding generation.
// Logical versions or deployment names must not be substituted for these IDs.
type Intent struct {
	ID, Account, App, Scope, Database, Binding string
	Backend, Fingerprint, ProviderResource     string
	BackendGeneration, BindingGeneration       int64
	SourceDeployment, TargetDeployment         string
	SourceIdentity, TargetIdentity             string
}

func (i Intent) Valid() bool {
	for _, id := range []string{i.ID, i.Account, i.App, i.Database, i.Binding, i.SourceDeployment, i.TargetDeployment} {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return false
		}
	}
	return i.Scope != "" && i.Backend != "" && i.Fingerprint != "" && i.ProviderResource != "" &&
		i.BackendGeneration > 0 && i.BindingGeneration > 0 && i.SourceDeployment != i.TargetDeployment &&
		i.SourceIdentity != "" && i.SourceIdentity != i.TargetIdentity && i.TargetIdentity == "release-writer/"+i.TargetDeployment
}

type Record struct {
	Intent
	Phase            Phase
	FenceReceipt     string
	DeliveryReceipt  string
	PromotionReceipt string
}

// Journal implementations reserve one unfinished intent per app and database,
// reject reused IDs with different pins, and compare-and-swap the full record.
type Journal interface {
	Reserve(context.Context, Intent) (Record, error)
	Read(context.Context, string) (Record, error)
	Advance(context.Context, Record, Record) (Record, error)
}

type Writer interface {
	RetireReleaseWriter(context.Context, managedpostgres.CredentialRequest) (managedpostgres.SessionObservation, error)
	AdmitReleaseWriter(context.Context, managedpostgres.CredentialRequest, managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error)
}

// Runtime is the control-plane boundary. It must not issue a fence receipt
// before it has checked the exact old deployment, database generation and
// binding, blocked both fresh starts and in-flight DB admission, and made that
// proof recoverable. Publish must atomically compare the old release and
// present fence/delivery receipts before replacing traffic. It must retain
// the result under Intent.ID; it must never republish an earlier target after
// a later release became live.
type Runtime interface {
	Fence(context.Context, Intent) (string, error)
	ValidateFence(context.Context, Intent, string) error
	Deliver(context.Context, Intent, string, managedpostgres.CredentialMaterial) (string, error)
	Publish(context.Context, Intent, string, string) (string, error)
}

// RetirementPreparer is required by the native runtime adapter to retain
// policy-checked traffic while routes and process starts are still fenced.
type RetirementPreparer interface {
	PrepareRetirement(context.Context, Intent, string) error
}

type Controller struct {
	Journal Journal
	Runtime Runtime
	Writer  Writer
}

// Begin records intent before invoking the runtime or provider.
func (c *Controller) Begin(ctx context.Context, i Intent) (Record, error) {
	if !i.Valid() || c.Journal == nil || c.Runtime == nil || c.Writer == nil {
		return Record{}, ErrConflict
	}
	return c.Journal.Reserve(ctx, i)
}

// Step does one effect and one state transition. It leaves the app fenced on
// errors rather than trying to restore a credential that might already be
// irrevocably retired. To recover, retry the original intent ID.
func (c *Controller) Step(ctx context.Context, id string) (Record, error) {
	if c.Journal == nil || c.Runtime == nil || c.Writer == nil {
		return Record{}, ErrConflict
	}
	r, err := c.Journal.Read(ctx, id)
	if err != nil {
		return Record{}, err
	}
	if !r.Valid() || r.ID != id {
		return r, ErrConflict
	}
	if r.Phase == Published {
		return r, nil
	}
	next := r
	if r.Phase != Reserved {
		if r.FenceReceipt == "" {
			return r, ErrConflict
		}
		if err = c.Runtime.ValidateFence(ctx, r.Intent, r.FenceReceipt); err != nil {
			return r, err
		}
	}
	source, target := requests(r.Intent)
	switch r.Phase {
	case Reserved:
		next.FenceReceipt, err = c.Runtime.Fence(ctx, r.Intent)
		if err == nil && next.FenceReceipt == "" {
			err = ErrPending
		}
		next.Phase = Fenced
	case Fenced:
		if prepare, ok := c.Runtime.(RetirementPreparer); ok {
			if err = prepare.PrepareRetirement(ctx, r.Intent, r.FenceReceipt); err != nil {
				return r, fmt.Errorf("single-writer traffic preparation: %w", err)
			}
		}
		var obs managedpostgres.SessionObservation
		obs, err = c.Writer.RetireReleaseWriter(ctx, source)
		if err == nil && obs != (managedpostgres.SessionObservation{}) {
			err = ErrPending
		}
		next.Phase = Retired
	case Retired:
		var material managedpostgres.CredentialMaterial
		material, err = c.Writer.AdmitReleaseWriter(ctx, source, target)
		if err == nil {
			next.DeliveryReceipt, err = c.Runtime.Deliver(ctx, r.Intent, r.FenceReceipt, material)
		}
		if err == nil && next.DeliveryReceipt == "" {
			err = ErrPending
		}
		next.Phase = Delivered
	case Delivered:
		if r.DeliveryReceipt == "" {
			return r, ErrConflict
		}
		next.PromotionReceipt, err = c.Runtime.Publish(ctx, r.Intent, r.FenceReceipt, r.DeliveryReceipt)
		if err == nil && next.PromotionReceipt == "" {
			err = ErrPending
		}
		next.Phase = Published
	default:
		return r, ErrConflict
	}
	if err != nil {
		return r, fmt.Errorf("single-writer %s: %w", r.Phase, err)
	}
	return c.Journal.Advance(ctx, r, next)
}

func requests(i Intent) (managedpostgres.CredentialRequest, managedpostgres.CredentialRequest) {
	old := managedpostgres.CredentialRequest{ProviderResourceID: i.ProviderResource, BindingID: i.Binding,
		IdentityKey: i.SourceIdentity, Access: managedpostgres.CredentialReadWrite, IdempotencyKey: i.ID + "-retire"}
	next := old
	next.IdentityKey, next.IdempotencyKey = i.TargetIdentity, i.ID+"-admit"
	return old, next
}
