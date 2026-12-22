package managedpostgres

import (
	"bytes"
	"context"
	"fmt"
	"time"
)

// ErrDatabaseSwitchReleaseStillServing keeps the catalog fenced until the
// pre-switch release is restored or the live release otherwise changes.
var ErrDatabaseSwitchReleaseStillServing = fmt.Errorf("%w: database switch release still serves", ErrConflict)

// ErrCredentialRefused means the verifier checked a staged credential and
// refused it (its SQL privileges, identity or envelope are wrong). Retrying
// the same envelope cannot pass, unlike ErrUnavailable.
var ErrCredentialRefused = fmt.Errorf("%w: staged credential refused", ErrConflict)

// CutoverCodeCredentialRefused is the cutover's last_error_code after an
// ErrCredentialRefused; a database switch gives up after
// api.DatabaseSwitchCredentialRefusals of them instead of waiting out its
// phase timeout.
const CutoverCodeCredentialRefused = "credential_refused"

type CutoverState string

const (
	CutoverPreparing  CutoverState = "preparing"
	CutoverPrepared   CutoverState = "prepared"
	CutoverVerifying  CutoverState = "verifying"
	CutoverVerified   CutoverState = "verified"
	CutoverCancelling CutoverState = "cancelling"
	CutoverCancelled  CutoverState = "cancelled"
	// CutoverActivated is final: the app's bindings moved to the target. Only
	// a rollback database switch activates a cutover (ADR-20261023181931).
	CutoverActivated CutoverState = "activated"
)

// Closed reports whether the cutover no longer pins its databases, bindings
// or the app's admission.
func (s CutoverState) Closed() bool { return s == CutoverCancelled || s == CutoverActivated }

// CutoverPrepared means target credentials are sealed, not that workloads have
// moved or SQL connectivity has been verified. Activation requires writer drain.
type Cutover struct {
	ID, AccountID, AppID, Scope   string
	Source, Target                Database `json:"-"`
	State                         CutoverState
	LastErrorCode                 string
	LeaseToken                    string    `json:"-"`
	LeaseUntil                    time.Time `json:"-"`
	AttemptCount                  int32
	RetryAt, CreatedAt, UpdatedAt time.Time
	VerifiedAt                    time.Time
	Credentials                   []CutoverCredential `json:"-"`
}
type CutoverCredential struct {
	ID, SourceBindingID, EnvironmentKey string
	SourceCredentialGeneration          int64
	Access                              CredentialAccess
	State                               string
	VerifiedAt                          time.Time
	Sealed                              SealedCredential `json:"-"`
}

// SealedCredential is an unpublished age envelope. It never enters app_secrets
// during preparation and must never be rendered in a customer response.
type SealedCredential struct {
	ProviderIdentityID string `json:"-"`
	Ref                string `json:"-"`
	Ciphertext         []byte `json:"-"`
	Kid                string `json:"-"`
	ValueHash          string `json:"-"`
}
type CredentialSealer interface {
	SealCredential(context.Context, Binding, CredentialMaterial) (SealedCredential, error)
}

// CredentialVerifier checks the exact staged envelope without publishing it.
type CredentialVerifier interface {
	VerifyCredential(context.Context, Binding, SealedCredential, Database) error
}

// CutoverCredentialVerifier delegates exact staged-envelope verification using
// its durable lease, without exposing a runtime-domain private key to apid.
type CutoverCredentialVerifier interface {
	VerifyCutoverCredential(context.Context, Cutover, CutoverCredential, Database) error
}

const CutoverVerificationMaxAge = 5 * time.Minute

// VerificationFresh describes control-plane SQL evidence, not application
// reachability, data correctness, or permission to activate a cutover.
func (c Cutover) VerificationFresh(now time.Time) bool {
	if c.State != CutoverVerified || c.VerifiedAt.IsZero() || len(c.Credentials) == 0 || c.VerifiedAt.After(now) {
		return false
	}
	for _, m := range c.Credentials {
		if m.State != "sealed" || m.VerifiedAt.IsZero() || m.VerifiedAt.After(now) || now.Sub(m.VerifiedAt) > CutoverVerificationMaxAge {
			return false
		}
	}
	return true
}

type PrepareCutoverRequest struct {
	ID, AccountID, AppID, Scope, SourceDatabaseID, TargetDatabaseID string
	ExpectedSourceHash                                              string
}

type CutoverStore interface {
	ReserveCutover(context.Context, PrepareCutoverRequest, time.Time) (Cutover, bool, error)
	GetCutover(context.Context, string, string) (Cutover, error)
	ClaimCutover(context.Context, string, string, string, time.Time, time.Time) (Cutover, error)
	SaveCutoverCredential(context.Context, Cutover, CutoverCredential, SealedCredential, time.Time) error
	RequestCutoverVerification(context.Context, string, string, time.Time) (Cutover, error)
	SaveCutoverVerification(context.Context, Cutover, CutoverCredential, time.Time) error
	RevokeCutoverCredential(context.Context, Cutover, CutoverCredential, time.Time) error
	ReleaseCutover(context.Context, Cutover, string, time.Time, time.Time) error
	CancelCutover(context.Context, string, string, time.Time) (Cutover, error)
	DueCutovers(context.Context, bool, int, time.Time) ([]Cutover, error)
}

func cutoverBinding(c Cutover, member CutoverCredential) Binding {
	return Binding{ID: member.ID, AccountID: c.AccountID, AppID: c.AppID, Scope: c.Scope,
		DatabaseID: c.Target.ID, EnvironmentKey: member.EnvironmentKey, Access: member.Access, CredentialGeneration: 1}
}
func validPrepareCutover(r PrepareCutoverRequest, now time.Time) bool {
	return r.ID != "" && r.AccountID != "" && r.AppID != "" && r.SourceDatabaseID != "" && r.TargetDatabaseID != "" && r.SourceDatabaseID != r.TargetDatabaseID && validBindingScope(r.Scope) && !now.IsZero()
}
func sameCutoverRequest(c Cutover, r PrepareCutoverRequest) bool {
	return c.AccountID == r.AccountID && c.AppID == r.AppID && c.Scope == r.Scope && c.Source.ID == r.SourceDatabaseID && c.Target.ID == r.TargetDatabaseID
}
func validSealedCredential(c SealedCredential) bool {
	return validOpaqueID(c.ProviderIdentityID) && validOpaqueID(c.Ref) && len(c.Ciphertext) > 0 && c.Kid != "" && c.ValueHash != ""
}

func sameSealedCredential(a, b SealedCredential) bool {
	return a.ProviderIdentityID == b.ProviderIdentityID && a.Ref == b.Ref && a.Kid == b.Kid && a.ValueHash == b.ValueHash && bytes.Equal(a.Ciphertext, b.Ciphertext)
}
