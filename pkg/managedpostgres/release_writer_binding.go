package managedpostgres

import "context"

// ReleaseWriterProvider is the native provider contract, not a generic
// binding rotation. Both calls may be retried with the exact same identities.
type ReleaseWriterProvider interface {
	RetireReleaseWriter(context.Context, CredentialRequest) (SessionObservation, error)
	AdmitReleaseWriter(context.Context, CredentialRequest, CredentialRequest) (CredentialMaterial, error)
}

type ReleaseWriterBinding struct {
	Binding
	Database        Database
	InitialIdentity string
	Provider        ReleaseWriterProvider
	Sealer          CredentialSealer
}

func (s *BindingService) ResolveReleaseWriterBinding(ctx context.Context, account, app, id string) (ReleaseWriterBinding, error) {
	if !s.provisioningEnabled() || !s.provisioningAllowed(ctx, account) {
		return ReleaseWriterBinding{}, ErrProvisioningClosed
	}
	b, err := s.Get(ctx, account, id)
	if err != nil {
		return ReleaseWriterBinding{}, err
	}
	if b.AccountID != account || b.DatabaseNamespace() != account || b.AppID != app || b.Scope != "default" ||
		b.Access != CredentialReadWrite || b.State != BindingStateReady || b.EnvironmentKey != "DATABASE_URL" ||
		b.ConnectionLimit != 0 || b.RotationPreviousGeneration != 0 {
		return ReleaseWriterBinding{}, ErrConflict
	}
	d, err := s.databases.Get(ctx, account, b.DatabaseID)
	if err != nil {
		return ReleaseWriterBinding{}, err
	}
	if d.State != StateReady || d.Spec.Availability != AvailabilitySingleZone || d.DataResourceID == "" ||
		d.DesiredGeneration != d.ObservedGeneration || !d.ExpiresAt.IsZero() || !d.RestoreSlotUntil.IsZero() ||
		d.EnvironmentCloneOperationID != "" {
		return ReleaseWriterBinding{}, ErrConflict
	}
	if err := s.validateReleaseWriterBindingPolicies(ctx, b, d); err != nil {
		return ReleaseWriterBinding{}, err
	}
	be, err := s.registry.Resolve(d.BackendID, d.BackendFingerprint)
	if err != nil {
		return ReleaseWriterBinding{}, err
	}
	p, ok := be.Provider.(ReleaseWriterProvider)
	sealer, sealOK := s.sink.(CredentialSealer)
	if !ok || !sealOK {
		return ReleaseWriterBinding{}, ErrUnsupported
	}
	return ReleaseWriterBinding{Binding: b, Database: d, InitialIdentity: bindingCredentialIdentity(b), Provider: p, Sealer: sealer}, nil
}

// A successor for this preview deliberately cannot inherit these policy
// classes. Reject even a zero-valued timeout revision, which carries explicit
// reset semantics, and custom roles still being reconciled.
func (s *BindingService) validateReleaseWriterBindingPolicies(ctx context.Context, binding Binding, database Database) error {
	roles, ok := s.databases.(CustomRoleStore)
	timeouts, timeoutOK := s.bindings.(bindingTimeoutStore)
	if !ok || !timeoutOK {
		return ErrUnsupported
	}
	customRoles, err := roles.ListCustomRoles(ctx, database.AccountID, database.ID)
	if err != nil {
		return err
	}
	if len(customRoles) != 0 {
		return ErrConflict
	}
	status, err := timeouts.bindingTimeouts(ctx, binding.ID)
	if err != nil {
		return err
	}
	if status.Revision != 0 || status.BindingTimeoutDefaults != (BindingTimeoutDefaults{}) {
		return ErrConflict
	}
	return nil
}
