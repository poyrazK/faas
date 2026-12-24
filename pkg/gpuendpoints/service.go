package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// Policy is the operator's live configuration. Service reads it on every
// call, so a switch or price change needs no restart. The zero value is off.
type Policy struct {
	// Enabled opens new endpoints. Existing ones keep being reconciled,
	// metered, capped and deleted while it is false.
	Enabled bool
	// ProviderRates is what each backend charges Gregale per class, in
	// millicents per GPU-hour. A class without a price is not offered.
	ProviderRates map[string]map[GPUClass]int64
}

func (p Policy) rate(backendID string, class GPUClass) int64 {
	return p.ProviderRates[backendID][class]
}

type Options struct {
	Policy func() Policy
	// MaxEndpoints is the account's plan limit; nil or zero allows none.
	MaxEndpoints func(ctx context.Context, accountID string) (int, error)
	// Seal is set where customers' values are accepted, Open where endpoints
	// are applied. No daemon needs both.
	Seal   Sealer
	Open   Opener
	Now    func() time.Time
	Logger *slog.Logger
}

// Service owns endpoint intent and drives providers towards it.
type Service struct {
	registry *Registry
	store    *Store
	policy   func() Policy
	now      func() time.Time
	logger   *slog.Logger
	limit    func(context.Context, string) (int, error)
	sealer   Sealer
	opener   Opener
}

func NewService(registry *Registry, store *Store, options Options) (*Service, error) {
	if registry == nil || store == nil || options.Policy == nil || options.MaxEndpoints == nil {
		return nil, ErrInvalid
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	clock := options.Now
	return &Service{
		registry: registry, store: store, policy: options.Policy, logger: options.Logger,
		limit: options.MaxEndpoints, sealer: options.Seal, opener: options.Open,
		// Postgres keeps microseconds; a finer clock would not compare equal
		// to its own stored value.
		now: func() time.Time { return clock().UTC().Truncate(time.Microsecond) },
	}, nil
}

// Create reserves an endpoint. A reconcile pass provisions it. Repeating the
// same request returns the existing endpoint, unless it carries secrets: those
// cannot be compared with the sealed ones.
func (s *Service) Create(ctx context.Context, accountID, name string, spec Spec, secrets Secrets) (Endpoint, error) {
	policy := s.policy()
	if !policy.Enabled {
		return Endpoint{}, ErrClosed
	}
	if !namePattern.MatchString(name) {
		return Endpoint{}, fmt.Errorf("%w: name", ErrInvalid)
	}
	if err := spec.Validate(); err != nil {
		return Endpoint{}, err
	}
	sealed, err := s.seal(ctx, accountID, secrets)
	if err != nil {
		return Endpoint{}, err
	}
	existing, err := s.store.FindByName(ctx, accountID, name)
	if err == nil {
		return sameRequest(existing, spec, sealed)
	}
	if !errors.Is(err, ErrNotFound) {
		return Endpoint{}, err
	}
	backend, err := s.registry.Place(spec, func(b Backend) bool {
		return policy.rate(b.ID, spec.GPUClass) > 0 && (secrets.Registry == nil || b.Capabilities.PrivateImages)
	})
	if err != nil {
		return Endpoint{}, err
	}
	if err := checkCap(spec, policy.rate(backend.ID, spec.GPUClass)); err != nil {
		return Endpoint{}, err
	}
	limit, err := s.limit(ctx, accountID)
	if err != nil {
		return Endpoint{}, fmt.Errorf("gpu endpoints: read plan limit: %w", err)
	}
	endpoint, err := s.store.Reserve(ctx, Endpoint{
		ID: uuid.NewString(), AccountID: accountID, Name: name, Spec: spec,
		BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, ProviderRate: policy.rate(backend.ID, spec.GPUClass),
	}, sealed, limit, s.now())
	if errors.Is(err, ErrConflict) || errors.Is(err, ErrQuotaExceeded) {
		// A concurrent copy of this request may have won.
		if winner, findErr := s.store.FindByName(ctx, accountID, name); findErr == nil {
			return sameRequest(winner, spec, sealed)
		}
	}
	return endpoint, err
}

func sameRequest(existing Endpoint, spec Spec, sealed sealedSecrets) (Endpoint, error) {
	if existing.State == StateDeleting || existing.Spec != spec || len(sealed.blob) > 0 || len(existing.sealed) > 0 {
		return Endpoint{}, fmt.Errorf("%w: the name is already used", ErrConflict)
	}
	return existing, nil
}

func (s *Service) Get(ctx context.Context, accountID, id string) (Endpoint, error) {
	return s.store.Get(ctx, accountID, id)
}

func (s *Service) List(ctx context.Context, accountID string) ([]Endpoint, error) {
	return s.store.List(ctx, accountID)
}

// Update changes an endpoint in place on the backend it was placed on. Region
// and GPU class are fixed: they decide placement and the price of the hour
// being recorded. Nil secrets keep the stored ones; others replace them all.
// expectedGeneration is the DesiredGeneration the caller read.
func (s *Service) Update(ctx context.Context, accountID, id string, spec Spec, secrets *Secrets, expectedGeneration int64) (Endpoint, error) {
	if err := spec.Validate(); err != nil {
		return Endpoint{}, err
	}
	current, err := s.store.Get(ctx, accountID, id)
	if err != nil {
		return Endpoint{}, err
	}
	if spec.Region != current.Spec.Region || spec.GPUClass != current.Spec.GPUClass {
		return Endpoint{}, fmt.Errorf("%w: the region and GPU class of an endpoint cannot change; create a new endpoint", ErrInvalid)
	}
	backend, err := s.registry.Resolve(current.BackendID, current.BackendFingerprint)
	if err != nil {
		return Endpoint{}, err
	}
	rate := s.policy().rate(backend.ID, spec.GPUClass)
	if rate <= 0 {
		return Endpoint{}, ErrUnsupported
	}
	if err := backend.Capabilities.Supports(spec); err != nil {
		return Endpoint{}, err
	}
	if err := checkCap(spec, rate); err != nil {
		return Endpoint{}, err
	}
	var sealed *sealedSecrets
	if secrets != nil {
		if secrets.Registry != nil && !backend.Capabilities.PrivateImages {
			return Endpoint{}, ErrUnsupported
		}
		replacement, err := s.seal(ctx, accountID, *secrets)
		if err != nil {
			return Endpoint{}, err
		}
		sealed = &replacement
	}
	return s.store.SetDesired(ctx, accountID, id, spec, sealed, expectedGeneration, s.now())
}

// Delete records the intent. It works while the feature is off.
func (s *Service) Delete(ctx context.Context, accountID, id string) (Endpoint, error) {
	return s.store.RequestDelete(ctx, accountID, id, s.now())
}

// Target returns where the gateway proxies a request. Only a ready endpoint
// that is not suspended has one.
func (s *Service) Target(ctx context.Context, accountID, id string) (Target, error) {
	endpoint, err := s.store.Get(ctx, accountID, id)
	if err != nil {
		return Target{}, err
	}
	return s.target(ctx, endpoint)
}

func (s *Service) target(ctx context.Context, endpoint Endpoint) (Target, error) {
	if endpoint.Suspended != NotSuspended || endpoint.State == StateDeleting || endpoint.State == StateFailed {
		return Target{}, errStopped
	}
	serving := endpoint.State == StateReady || endpoint.State == StateUpdating && endpoint.ObservedGeneration > 0
	if !serving || endpoint.ProviderResourceID == "" {
		return Target{}, errStarting
	}
	backend, err := s.registry.Resolve(endpoint.BackendID, endpoint.BackendFingerprint)
	if err != nil {
		return Target{}, err
	}
	return backend.Provider.Target(ctx, TargetRequest{EndpointID: endpoint.ID, ResourceID: endpoint.ProviderResourceID})
}

// BillableMonth lists what an account owes for the UTC month containing at.
func (s *Service) BillableMonth(ctx context.Context, accountID string, at time.Time) ([]MonthlyCharge, error) {
	return s.store.BillableMonth(ctx, accountID, at)
}

// SpendThisMonth is what the customer owes for the current UTC month so far.
func (s *Service) SpendThisMonth(ctx context.Context, endpoint Endpoint) (int64, error) {
	start := monthStart(s.now())
	return s.store.CustomerCost(ctx, endpoint.ID, start, start.AddDate(0, 1, 0))
}
