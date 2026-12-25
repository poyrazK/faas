// Package gpuendpoints runs customer containers on GPUs behind an HTTP
// endpoint, on capacity rented from any provider. Gregale owns the endpoint,
// its lifecycle, its usage records and its spend cap; a Provider only turns
// one endpoint specification into running capacity.
package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

var (
	ErrUnavailable   = errors.New("gpu endpoints: unavailable")
	ErrClosed        = fmt.Errorf("%w: new endpoints are not open", ErrUnavailable)
	ErrNotFound      = errors.New("gpu endpoints: not found")
	ErrConflict      = errors.New("gpu endpoints: conflict")
	ErrInvalid       = errors.New("gpu endpoints: invalid request")
	ErrUnsupported   = errors.New("gpu endpoints: unsupported by the configured capacity")
	ErrQuotaExceeded = errors.New("gpu endpoints: endpoint limit reached")
	// ErrLeaseLost means another worker owns the endpoint now. The holder
	// must drop its result.
	ErrLeaseLost = fmt.Errorf("%w: lease lost", ErrConflict)
	// ErrRejected marks a provider answer that a retry cannot change, such as
	// an image it can never run. Other provider errors are retried.
	ErrRejected = errors.New("gpu endpoints: provider rejected the endpoint")
	// ErrGone is Apply's answer when the resource it was given no longer
	// exists, for example after an operator removed it at the provider.
	ErrGone = errors.New("gpu endpoints: provider resource is gone")
)

// GPUClass names a promise about GPU memory, not a card. Adapters map it to
// the cards they can rent.
type GPUClass string

const (
	GPU16GB GPUClass = "gpu-16gb"
	GPU24GB GPUClass = "gpu-24gb"
	GPU48GB GPUClass = "gpu-48gb"
	GPU80GB GPUClass = "gpu-80gb"
)

func (c GPUClass) Valid() bool {
	switch c {
	case GPU16GB, GPU24GB, GPU48GB, GPU80GB:
		return true
	}
	return false
}

type State string

const (
	StateProvisioning State = "provisioning"
	StateReady        State = "ready"
	StateUpdating     State = "updating"
	StateDeleting     State = "deleting"
	StateFailed       State = "failed"
	StateDeleted      State = "deleted"
)

// SuspendReason says why Gregale holds an endpoint at zero workers.
type SuspendReason string

const (
	NotSuspended        SuspendReason = ""
	SuspendedSpendCap   SuspendReason = "spend_cap"
	SuspendedUsageStale SuspendReason = "usage_stale"
	// SuspendedAccount holds the endpoints of a suspended or leaving account.
	SuspendedAccount SuspendReason = "account"
)

const (
	MaxWorkersCeiling        = 100
	minIdleTimeoutSeconds    = 5
	maxIdleTimeoutSeconds    = 3600
	maxRequestTimeoutSeconds = 3600
	maxImageLength           = 512
)

var (
	namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	// An endpoint pins a digest: a moved tag must not change what a
	// scale-from-zero starts.
	imagePattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)
	healthPattern = regexp.MustCompile(`^/[A-Za-z0-9._~/-]{0,254}$`)
	codePattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
)

// Spec is what the customer asks for. Every endpoint scales to zero, so there
// is no minimum worker count to set.
type Spec struct {
	Region                    string
	GPUClass                  GPUClass
	Image                     string
	Port                      int
	HealthPath                string
	MaxWorkers                int
	IdleTimeoutSeconds        int
	RequestTimeoutSeconds     int
	MonthlySpendCapMillicents int64
}

func (s Spec) Validate() error {
	switch {
	case !namePattern.MatchString(s.Region):
		return fmt.Errorf("%w: region", ErrInvalid)
	case !s.GPUClass.Valid():
		return fmt.Errorf("%w: gpu class", ErrInvalid)
	case len(s.Image) > maxImageLength || !imagePattern.MatchString(s.Image):
		return fmt.Errorf("%w: image must be pinned by sha256 digest", ErrInvalid)
	case s.Port < 1 || s.Port > 65535:
		return fmt.Errorf("%w: port must be 1 to 65535", ErrInvalid)
	case !healthPattern.MatchString(s.HealthPath):
		return fmt.Errorf("%w: health path", ErrInvalid)
	case s.MaxWorkers < 1 || s.MaxWorkers > MaxWorkersCeiling:
		return fmt.Errorf("%w: max workers must be 1 to %d", ErrInvalid, MaxWorkersCeiling)
	case s.IdleTimeoutSeconds < minIdleTimeoutSeconds || s.IdleTimeoutSeconds > maxIdleTimeoutSeconds:
		return fmt.Errorf("%w: idle timeout must be %d to %d seconds", ErrInvalid, minIdleTimeoutSeconds, maxIdleTimeoutSeconds)
	case s.RequestTimeoutSeconds < 1 || s.RequestTimeoutSeconds > maxRequestTimeoutSeconds:
		return fmt.Errorf("%w: request timeout must be 1 to %d seconds", ErrInvalid, maxRequestTimeoutSeconds)
	case s.MonthlySpendCapMillicents <= 0:
		return fmt.Errorf("%w: a monthly spend cap is required", ErrInvalid)
	}
	return nil
}

// Endpoint is the durable record. The desired side (Spec, Suspended,
// DesiredGeneration) and the observed side are written by different calls.
type Endpoint struct {
	ID        string
	AccountID string
	Name      string
	Spec      Spec
	// SecretNames are the environment names set; values are never returned.
	SecretNames []string
	sealed      []byte
	// ProviderRate is the last known provider price, millicents per GPU-hour.
	ProviderRate       int64
	BackendID          string
	BackendFingerprint string
	ProviderResourceID string
	// resourceIDs are all provider resources the endpoint ever had.
	resourceIDs        []string
	State              State
	Suspended          SuspendReason
	SuspendedAt        time.Time
	DesiredGeneration  int64
	ObservedGeneration int64
	LastErrorCode      string
	// Attempts counts passes since the last clean one, for backoff.
	Attempts int
	// ProvisionStartedAt is set before the first provider call, so a delete
	// knows an unacknowledged create may still appear.
	ProvisionStartedAt time.Time
	// VerifiedAt is when the provider last confirmed the resource.
	VerifiedAt time.Time
	// ComputeStoppedAt is when the provider confirmed deletion. The record
	// stays until usage is complete up to here.
	ComputeStoppedAt time.Time
	// UsageThrough is the time up to which provider usage is recorded.
	UsageThrough  time.Time
	NextAttemptAt time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DeletedAt     time.Time
}

// ProviderStatus is the state of what a provider was last asked to run.
type ProviderStatus string

const (
	ProviderPending ProviderStatus = "pending"
	ProviderReady   ProviderStatus = "ready"
)

type ApplyRequest struct {
	// EndpointID is the idempotency key. Applying the same endpoint twice,
	// including after a lost answer, must converge on one provider resource.
	EndpointID string
	// ResourceID is empty until the provider's first answer is stored.
	ResourceID string
	Generation int64
	Spec       Spec
	Secrets    Secrets
	// Suspended asks for zero workers now: running ones are stopped, not
	// drained, and no request may start one.
	Suspended bool
}

type Observation struct {
	ResourceID string
	Status     ProviderStatus
	// Generation is the newest request the resource fully reflects.
	Generation int64
}

type DeleteRequest struct {
	EndpointID string
	// ResourceID may be empty after a lost create answer. The adapter must
	// then find the resource by EndpointID.
	ResourceID string
}

type DeleteResult struct {
	// Gone means no worker of the endpoint runs or can start.
	Gone bool
}

// UsageRequest covers every resource the endpoint ever had. ResourceIDs lists
// them, because a deleted one cannot be found by EndpointID. Start and End lie
// in one UTC hour.
type UsageRequest struct {
	EndpointID  string
	ResourceIDs []string
	Start       time.Time
	End         time.Time
}

type Usage struct {
	// GPUMilliseconds is the billed GPU time in [Start, End), summed over
	// workers and including start-up and idle time the provider charges for.
	GPUMilliseconds int64
	// CompleteThrough is the time up to which this figure is final. It must
	// advance while the endpoint is idle too.
	CompleteThrough time.Time
}

// TargetRequest asks where the gateway sends a customer request.
type TargetRequest struct {
	EndpointID string
	ResourceID string
}

// Target is held in memory by the gateway only. It is never stored and never
// shown to a customer.
type Target struct {
	URL           string
	Authorization string
	// PrivateHeaders is the prefix of headers between Gregale and the
	// provider. The proxy drops them in both directions.
	PrivateHeaders string
}

func (Target) String() string   { return "[REDACTED]" }
func (Target) GoString() string { return "gpuendpoints.Target{[REDACTED]}" }

// Capabilities is what a backend can promise.
type Capabilities struct {
	GPUClasses []GPUClass
	MaxWorkers int
	// HTTPIngress means a plain HTTP request reaches the container's port,
	// with streaming. A queue-only product cannot back an endpoint.
	HTTPIngress bool
	// UsageAfterDelete means usage stays readable once the resource is gone,
	// so the last minutes can be billed.
	UsageAfterDelete bool
	// PrivateImages means a registry login can be passed on.
	PrivateImages            bool
	MaxRequestTimeoutSeconds int
}

func (c Capabilities) Validate() error {
	if !c.HTTPIngress || !c.UsageAfterDelete || c.MaxWorkers < 1 || c.MaxRequestTimeoutSeconds < 1 || len(c.GPUClasses) == 0 {
		return ErrUnsupported
	}
	for _, class := range c.GPUClasses {
		if !class.Valid() {
			return ErrUnsupported
		}
	}
	return nil
}

func (c Capabilities) Supports(spec Spec) error {
	if spec.MaxWorkers > c.MaxWorkers || spec.RequestTimeoutSeconds > c.MaxRequestTimeoutSeconds {
		return ErrUnsupported
	}
	for _, class := range c.GPUClasses {
		if class == spec.GPUClass {
			return nil
		}
	}
	return ErrUnsupported
}

// Provider is the vendor boundary. Rented clouds and a Gregale-owned pool
// implement the same five calls. Errors must not contain credentials.
type Provider interface {
	Capabilities() Capabilities
	Apply(context.Context, ApplyRequest) (Observation, error)
	Delete(context.Context, DeleteRequest) (DeleteResult, error)
	Usage(context.Context, UsageRequest) (Usage, error)
	Target(context.Context, TargetRequest) (Target, error)
}
