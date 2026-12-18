package state

import (
	"context"
	"errors"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// Database switch phases (ADR-20261023181931). A switch moves through them in
// order; aborting runs the compensation that ends in failed or cancelled.
const (
	DatabaseSwitchRestoring = "restoring"
	DatabaseSwitchStaging   = "staging"
	DatabaseSwitchVerifying = "verifying"
	DatabaseSwitchFencing   = "fencing"
	DatabaseSwitchSettling  = "settling"
	DatabaseSwitchDraining  = "draining"
	DatabaseSwitchSwitching = "switching"
	DatabaseSwitchResuming  = "resuming"
	DatabaseSwitchAborting  = "aborting"
	DatabaseSwitchCompleted = "completed"
	DatabaseSwitchFailed    = "failed"
	DatabaseSwitchCancelled = "cancelled"
)

// DatabaseSwitchTerminal reports whether a phase ends the switch.
func DatabaseSwitchTerminal(phase string) bool {
	return phase == DatabaseSwitchCompleted || phase == DatabaseSwitchFailed || phase == DatabaseSwitchCancelled
}

// DatabaseSwitchCancellable reports whether a person may still cancel a
// switch in phase: until it starts switching the release and the bindings.
// ErrDatabaseSwitchesActive means the account already runs
// api.DatabaseSwitchesActivePerAccount unfinished switches.
var ErrDatabaseSwitchesActive = errors.New("state: too many unfinished database switches for the account")

// ErrDatabaseSwitchRehearsalGone means the rehearsal run a restore switch
// names no longer has its sandbox copy (it was purged), so the switch's
// admission fence could not re-read the reviewed request.
var ErrDatabaseSwitchRehearsalGone = errors.New("state: restore switch rehearsal copy is gone")

func DatabaseSwitchCancellable(phase string) bool {
	switch phase {
	case DatabaseSwitchRestoring, DatabaseSwitchStaging, DatabaseSwitchVerifying,
		DatabaseSwitchFencing, DatabaseSwitchSettling, DatabaseSwitchDraining:
		return true
	}
	return false
}

// DatabaseSwitchDrain counts the drain plan's members by outcome.
type DatabaseSwitchDrain struct {
	Retired, Parked, Pending, Blocked int
}

// DatabaseSwitch is a rollback that restores the app's managed PostgreSQL
// database with the code (ADR-20261023181931), or a restore that moves the
// app to the copy and keeps its code (amendment 3, KeepsRelease).
// UndoneDeploymentIDs are the deployments whose release commands the
// restore undoes; none when the switch keeps the release.
type DatabaseSwitch struct {
	ID                    string
	AccountID             string
	AppID                 string
	Scope                 string
	FromDeploymentID      string
	TargetDeploymentID    string
	UndoneDeploymentIDs   []string
	releaseReviewHash     string
	releasePromotionEpoch *time.Time
	SourceDatabaseID      string
	TargetDatabaseID      string
	TargetName            string
	RestorePoint          time.Time
	RehearsalRunID        string
	MigrationOperationID  string
	CutoverID             string
	Phase                 string
	// HealthStatus tracks serving separately from the irreversible binding
	// move. The catalog phase remains resuming while checks are pending.
	HealthStatus       string
	Verification       *api.DatabaseSwitchVerification
	FailureCode        string
	FailureDetail      string
	RequestedBy        string
	ReviewedSourceHash string
	CancelRequestedAt  *time.Time
	FencedAt           *time.Time
	DrainRequestedAt   *time.Time
	ReleaseSwitchedAt  *time.Time
	ActivatedAt        *time.Time
	FinishedAt         *time.Time
	PhaseStartedAt     time.Time
	Drain              DatabaseSwitchDrain
	AttemptCount       int
	LastErrorCode      string
	LeaseToken         string
	LeaseUntil         *time.Time
	RetryAt            time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// DatabaseSwitchStore persists database switches. apid writes them; schedd
// reads the ones waiting for a drain plan.
type DatabaseSwitchStore interface {
	// CreateDatabaseSwitch records a new switch in phase restoring. It
	// returns ErrConflict when the app already has an active switch.
	CreateDatabaseSwitch(ctx context.Context, sw DatabaseSwitch) (DatabaseSwitch, error)
	// DatabaseSwitch returns one of an account's switches (ErrNotFound
	// otherwise).
	DatabaseSwitch(ctx context.Context, accountID, id string) (DatabaseSwitch, error)
	// ListDatabaseSwitches lists an app's switches, newest first.
	ListDatabaseSwitches(ctx context.Context, accountID, appID string, migration bool, limit int) ([]DatabaseSwitch, error)
	// DatabaseSwitchAdmission reports active switch occupancy without reserving it.
	DatabaseSwitchAdmission(ctx context.Context, accountID, appID string) (appBusy bool, accountActive int, err error)
	// ClaimDueDatabaseSwitches leases up to limit active switches whose
	// retry time has come and whose lease is free or expired.
	ClaimDueDatabaseSwitches(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error)
	// Lifecycle steps and HTTP verification have independent claim loops and
	// share the same lease so each switch has only one worker at a time.
	ClaimDueDatabaseSwitchSteps(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error)
	ClaimDueDatabaseSwitchChecks(ctx context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error)
	// RenewDatabaseSwitchCheckLease extends a live verification lease for
	// the same worker and returns ErrConflict after expiration or replacement.
	RenewDatabaseSwitchCheckLease(ctx context.Context, id, token string, now, until time.Time) error
	// SaveDatabaseSwitch writes a leased switch's progress and releases the
	// lease. It returns ErrConflict when the lease was lost. A cancellation
	// request recorded meanwhile is kept.
	SaveDatabaseSwitch(ctx context.Context, sw DatabaseSwitch, now time.Time) (DatabaseSwitch, error)
	// RequestDatabaseSwitchCancel records a cancellation request. It
	// returns ErrConflict once the switch is past cancelling.
	RequestDatabaseSwitchCancel(ctx context.Context, accountID, appID, id string, now time.Time) (DatabaseSwitch, error)
	// DrainingDatabaseSwitches lists switches that asked schedd for a drain
	// plan, oldest first.
	DrainingDatabaseSwitches(ctx context.Context, limit int) ([]DatabaseSwitch, error)
	// ReleasesUndoneByDatabaseSwitches lists the deployments whose release
	// commands an activated switch undid, even while health is pending.
	ReleasesUndoneByDatabaseSwitches(ctx context.Context, appID, scope string) ([]string, error)
}

var _ DatabaseSwitchStore = (*MemStore)(nil)

func validNewDatabaseSwitch(sw DatabaseSwitch) bool {
	if v := sw.Verification; v != nil && (sw.KeepsRelease() || v.Policy.Validate() != nil || v.Current != nil || len(v.History) > 0) {
		return false
	}
	for _, id := range []string{sw.AccountID, sw.AppID, sw.TargetDeploymentID, sw.SourceDatabaseID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	if sw.FromDeploymentID != "" {
		if _, err := uuid.Parse(sw.FromDeploymentID); err != nil {
			return false
		}
	}
	for _, id := range sw.UndoneDeploymentIDs {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	// A switch that undoes no release keeps the release it was requested
	// on (ADR-20261023181931 amendment 3).
	if len(sw.UndoneDeploymentIDs) == 0 && (sw.FromDeploymentID == "" || sw.FromDeploymentID != sw.TargetDeploymentID) {
		return false
	}
	if sw.TargetName == "" || len(sw.TargetName) > 63 || normalizedDeploymentScope(sw.Scope) == "" {
		return false
	}
	if sw.RehearsalRunID != "" && (!api.ValidPostgresAppRehearsalID(sw.RehearsalRunID) || !sw.KeepsRelease() || sw.MigrationOperationID != "") {
		return false
	}
	if sw.MigrationOperationID != "" {
		_, requestErr := uuid.Parse(sw.ID)
		_, operationErr := uuid.Parse(sw.MigrationOperationID)
		_, targetErr := uuid.Parse(sw.TargetDatabaseID)
		return requestErr == nil && operationErr == nil && targetErr == nil &&
			sw.SourceDatabaseID != sw.TargetDatabaseID && sw.KeepsRelease() && sw.RestorePoint.IsZero()
	}
	return len(sw.UndoneDeploymentIDs) <= 64 && !sw.RestorePoint.IsZero()
}

// KeepsRelease reports whether the switch moves the app to the restored
// copy without changing its code: `gregale postgres restore --switch`
// (ADR-20261023181931 amendment 3). It undoes no release, and its target
// deployment is the one that served when it was requested.
func (sw DatabaseSwitch) KeepsRelease() bool {
	return len(sw.UndoneDeploymentIDs) == 0
}

func (m *MemStore) CreateDatabaseSwitch(_ context.Context, sw DatabaseSwitch) (DatabaseSwitch, error) {
	return m.createDatabaseSwitch(sw, nil)
}

func (m *MemStore) CreateReservedDatabaseSwitch(ctx context.Context, sw DatabaseSwitch, reviewHash string, reserve func(pgx.Tx) error) (DatabaseSwitch, error) {
	if reserve == nil || !validReservedSwitch(sw) || !api.ValidRollbackPlanHash(reviewHash) {
		return DatabaseSwitch{}, ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return DatabaseSwitch{}, err
	}
	sw.releaseReviewHash = reviewHash
	return m.createDatabaseSwitch(sw, reserve)
}

func (m *MemStore) createDatabaseSwitch(sw DatabaseSwitch, reserve func(pgx.Tx) error) (DatabaseSwitch, error) {
	if !validNewDatabaseSwitch(sw) {
		return DatabaseSwitch{}, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.apps[sw.AppID]; !ok {
		return DatabaseSwitch{}, ErrNotFound
	}
	if _, exists := m.databaseSwitches[sw.ID]; sw.ID != "" && exists {
		return DatabaseSwitch{}, ErrConflict
	}
	active := 0
	for _, existing := range m.databaseSwitches {
		if existing.AppID == sw.AppID && !DatabaseSwitchTerminal(existing.Phase) {
			return DatabaseSwitch{}, ErrConflict
		}
		if existing.AccountID == sw.AccountID && !DatabaseSwitchTerminal(existing.Phase) {
			active++
		}
	}
	if active >= api.DatabaseSwitchesActivePerAccount {
		return DatabaseSwitch{}, ErrDatabaseSwitchesActive
	}
	if m.databaseSwitches == nil {
		m.databaseSwitches = map[string]DatabaseSwitch{}
	}
	if sw.ID == "" {
		sw.ID = uuid.NewString()
	}
	now := sw.CreatedAt.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	sw.Scope = normalizedDeploymentScope(sw.Scope)
	sw.UndoneDeploymentIDs = append([]string{}, sw.UndoneDeploymentIDs...)
	sw.RestorePoint = sw.RestorePoint.UTC()
	sw.CutoverID = ""
	if sw.MigrationOperationID != "" {
		sw.Phase = DatabaseSwitchStaging
	} else if reserve != nil {
		sw.Phase = DatabaseSwitchRestoring
		if err := m.checkDatabaseSwitchReleaseReviewLocked(sw); err != nil {
			return DatabaseSwitch{}, err
		}
		if err := reserve(nil); err != nil {
			return DatabaseSwitch{}, err
		}
	} else {
		sw.Phase, sw.TargetDatabaseID = DatabaseSwitchRestoring, ""
	}
	sw.FailureCode, sw.FailureDetail, sw.LastErrorCode = "", "", ""
	sw.HealthStatus = ""
	if sw.Verification != nil {
		sw.Verification = &api.DatabaseSwitchVerification{Policy: sw.Verification.Policy}
	}
	sw.CancelRequestedAt, sw.FencedAt, sw.DrainRequestedAt = nil, nil, nil
	sw.ReleaseSwitchedAt, sw.ActivatedAt, sw.FinishedAt = nil, nil, nil
	sw.Drain, sw.AttemptCount, sw.LeaseToken, sw.LeaseUntil = DatabaseSwitchDrain{}, 0, "", nil
	sw.PhaseStartedAt, sw.RetryAt, sw.CreatedAt, sw.UpdatedAt = now, now, now, now
	m.databaseSwitches[sw.ID] = sw
	return copyDatabaseSwitch(sw), nil
}

func (m *MemStore) DatabaseSwitch(_ context.Context, accountID, id string) (DatabaseSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sw, ok := m.databaseSwitches[id]
	if !ok || sw.AccountID != accountID {
		return DatabaseSwitch{}, ErrNotFound
	}
	return copyDatabaseSwitch(sw), nil
}

func (m *MemStore) DatabaseSwitchAdmission(_ context.Context, accountID, appID string) (bool, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var appBusy bool
	var accountActive int
	for _, sw := range m.databaseSwitches {
		if sw.AccountID == accountID && !DatabaseSwitchTerminal(sw.Phase) {
			accountActive++
			appBusy = appBusy || sw.AppID == appID
		}
	}
	return appBusy, accountActive, nil
}

func (m *MemStore) ListDatabaseSwitches(_ context.Context, accountID, appID string, migration bool, limit int) ([]DatabaseSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DatabaseSwitch
	for _, sw := range m.databaseSwitches {
		if sw.AccountID == accountID && sw.AppID == appID && (sw.MigrationOperationID != "") == migration {
			out = append(out, copyDatabaseSwitch(sw))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) ClaimDueDatabaseSwitches(_ context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return m.claimDueDatabaseSwitches(token, now, until, limit, nil)
}

func (m *MemStore) ClaimDueDatabaseSwitchSteps(_ context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return m.claimDueDatabaseSwitches(token, now, until, limit, new(false))
}

func (m *MemStore) ClaimDueDatabaseSwitchChecks(_ context.Context, token string, now, until time.Time, limit int) ([]DatabaseSwitch, error) {
	return m.claimDueDatabaseSwitches(token, now, until, limit, new(true))
}

func (m *MemStore) claimDueDatabaseSwitches(token string, now, until time.Time, limit int, verificationOnly *bool) ([]DatabaseSwitch, error) {
	if token == "" || !until.After(now) || limit <= 0 {
		return nil, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []DatabaseSwitch
	for _, sw := range m.databaseSwitches {
		if !sw.WorkPending() || sw.RetryAt.After(now) || (sw.LeaseUntil != nil && sw.LeaseUntil.After(now)) ||
			(verificationOnly != nil && sw.CheckingHealth() != *verificationOnly) {
			continue
		}
		due = append(due, sw)
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].RetryAt.Equal(due[j].RetryAt) {
			return due[i].RetryAt.Before(due[j].RetryAt)
		}
		return due[i].ID < due[j].ID
	})
	if len(due) > limit {
		due = due[:limit]
	}
	out := make([]DatabaseSwitch, 0, len(due))
	for _, sw := range due {
		leaseUntil := until.UTC()
		sw.LeaseToken, sw.LeaseUntil, sw.UpdatedAt = token, &leaseUntil, now.UTC()
		m.databaseSwitches[sw.ID] = sw
		out = append(out, copyDatabaseSwitch(sw))
	}
	return out, nil
}

func (m *MemStore) RenewDatabaseSwitchCheckLease(ctx context.Context, id, token string, now, until time.Time) error {
	if token == "" || !until.After(now) {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	sw, ok := m.databaseSwitches[id]
	if !ok || !sw.CheckingHealth() || sw.MigrationOperationID != "" || sw.LeaseToken != token ||
		sw.LeaseUntil == nil || !sw.LeaseUntil.After(now) {
		return ErrConflict
	}
	leaseUntil := sw.LeaseUntil.UTC()
	if until.After(leaseUntil) {
		leaseUntil = until.UTC()
	}
	sw.LeaseUntil = &leaseUntil
	m.databaseSwitches[id] = sw
	return nil
}

func (m *MemStore) SaveDatabaseSwitch(_ context.Context, sw DatabaseSwitch, now time.Time) (DatabaseSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, ok := m.databaseSwitches[sw.ID]
	if !ok {
		return DatabaseSwitch{}, ErrNotFound
	}
	if sw.LeaseToken == "" || current.LeaseToken != sw.LeaseToken || current.LeaseUntil == nil || !current.LeaseUntil.After(now) {
		return DatabaseSwitch{}, ErrConflict
	}
	if err := validDatabaseSwitchProgress(sw); err != nil {
		return DatabaseSwitch{}, err
	}
	if current.TargetDatabaseID != "" && sw.TargetDatabaseID != current.TargetDatabaseID {
		return DatabaseSwitch{}, ErrConflict
	}
	if current.RecheckingHealth() {
		if !sameVerificationRun(current, sw) {
			return DatabaseSwitch{}, ErrConflict
		}
		current.Verification, current.RetryAt = sw.Verification, sw.RetryAt
		current.LeaseToken, current.LeaseUntil, current.UpdatedAt = "", nil, now.UTC()
		m.databaseSwitches[sw.ID] = copyDatabaseSwitch(current)
		m.enqueueAppRollbackHealthLocked(databaseSwitchHealthDelivery(current))
		return copyDatabaseSwitch(current), nil
	}
	if current.CancelRequestedAt != nil && DatabaseSwitchCancellable(current.Phase) && sw.Phase == DatabaseSwitchSwitching {
		// A cancel accepted while the drain step ran: hold the phase, due
		// now, so the next step aborts.
		sw.Phase, sw.PhaseStartedAt, sw.RetryAt = current.Phase, current.PhaseStartedAt, now
	}
	saved := current
	applyDatabaseSwitchProgress(&saved, sw)
	saved.LeaseToken, saved.LeaseUntil, saved.UpdatedAt = "", nil, now.UTC()
	m.databaseSwitches[sw.ID] = saved
	m.enqueueAppRollbackHealthLocked(databaseSwitchHealthDelivery(saved))
	return copyDatabaseSwitch(saved), nil
}

func (m *MemStore) RequestDatabaseSwitchCancel(_ context.Context, accountID, appID, id string, now time.Time) (DatabaseSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sw, ok := m.databaseSwitches[id]
	if !ok || sw.AccountID != accountID || sw.AppID != appID {
		return DatabaseSwitch{}, ErrNotFound
	}
	if !DatabaseSwitchCancellable(sw.Phase) {
		return copyDatabaseSwitch(sw), ErrConflict
	}
	if sw.CancelRequestedAt == nil {
		at := now.UTC()
		sw.CancelRequestedAt = &at
	}
	sw.RetryAt, sw.UpdatedAt = now.UTC(), now.UTC()
	m.databaseSwitches[id] = sw
	return copyDatabaseSwitch(sw), nil
}

func (m *MemStore) DrainingDatabaseSwitches(_ context.Context, limit int) ([]DatabaseSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []DatabaseSwitch
	for _, sw := range m.databaseSwitches {
		if sw.Phase == DatabaseSwitchDraining && sw.DrainRequestedAt != nil && sw.CutoverID != "" {
			out = append(out, copyDatabaseSwitch(sw))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DrainRequestedAt.Before(*out[j].DrainRequestedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) ReleasesUndoneByDatabaseSwitches(_ context.Context, appID, scope string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.releasesUndoneByDatabaseSwitchesLocked(appID, scope), nil
}

func (m *MemStore) releasesUndoneByDatabaseSwitchesLocked(appID, scope string) []string {
	scope = normalizedDeploymentScope(scope)
	var out []string
	for _, sw := range m.databaseSwitches {
		if sw.AppID != appID || sw.Scope != scope || sw.ActivatedAt == nil {
			continue
		}
		for _, id := range sw.UndoneDeploymentIDs {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	sort.Strings(out)
	return out
}

// validDatabaseSwitchProgress checks the fields a save may change.
func validDatabaseSwitchProgress(sw DatabaseSwitch) error {
	if sw.HealthStatus != "" {
		if sw.ActivatedAt == nil || sw.KeepsRelease() {
			return ErrInvalidArgument
		}
		switch sw.HealthStatus {
		case "checking":
			if sw.Phase != DatabaseSwitchResuming {
				return ErrInvalidArgument
			}
		case "passed", "skipped", "failed":
			if sw.Phase != DatabaseSwitchCompleted || (sw.HealthStatus == "failed") != (sw.FailureCode != "") {
				return ErrInvalidArgument
			}
		default:
			return ErrInvalidArgument
		}
	}
	switch sw.Phase {
	case DatabaseSwitchRestoring, DatabaseSwitchStaging, DatabaseSwitchVerifying, DatabaseSwitchFencing,
		DatabaseSwitchSettling, DatabaseSwitchDraining, DatabaseSwitchSwitching, DatabaseSwitchResuming,
		DatabaseSwitchAborting, DatabaseSwitchCompleted, DatabaseSwitchFailed, DatabaseSwitchCancelled:
	default:
		return ErrInvalidArgument
	}
	if DatabaseSwitchTerminal(sw.Phase) != (sw.FinishedAt != nil) {
		return ErrInvalidArgument
	}
	if (sw.Phase == DatabaseSwitchFailed || sw.Phase == DatabaseSwitchAborting) && sw.FailureCode == "" {
		return ErrInvalidArgument
	}
	if sw.ActivatedAt != nil && sw.Phase != DatabaseSwitchSwitching && sw.Phase != DatabaseSwitchResuming && sw.Phase != DatabaseSwitchCompleted {
		return ErrInvalidArgument
	}
	if sw.Phase == DatabaseSwitchCompleted && (sw.ActivatedAt == nil || sw.ReleaseSwitchedAt == nil || sw.TargetDatabaseID == "" || sw.CutoverID == "") {
		return ErrInvalidArgument
	}
	return nil
}

func applyDatabaseSwitchProgress(dst *DatabaseSwitch, src DatabaseSwitch) {
	dst.HealthStatus = src.HealthStatus
	dst.Verification = copyVerification(src.Verification)
	dst.TargetDatabaseID, dst.CutoverID, dst.Phase = src.TargetDatabaseID, src.CutoverID, src.Phase
	dst.FailureCode, dst.FailureDetail, dst.LastErrorCode = src.FailureCode, src.FailureDetail, src.LastErrorCode
	dst.FencedAt, dst.DrainRequestedAt = utcTimePtr(src.FencedAt), utcTimePtr(src.DrainRequestedAt)
	dst.ReleaseSwitchedAt, dst.ActivatedAt = utcTimePtr(src.ReleaseSwitchedAt), utcTimePtr(src.ActivatedAt)
	dst.FinishedAt, dst.PhaseStartedAt = utcTimePtr(src.FinishedAt), src.PhaseStartedAt.UTC()
	dst.Drain, dst.AttemptCount, dst.RetryAt = src.Drain, src.AttemptCount, src.RetryAt.UTC()
}

func utcTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func copyDatabaseSwitch(sw DatabaseSwitch) DatabaseSwitch {
	sw.Verification = copyVerification(sw.Verification)
	sw.UndoneDeploymentIDs = append([]string{}, sw.UndoneDeploymentIDs...)
	for _, p := range []**time.Time{&sw.CancelRequestedAt, &sw.FencedAt, &sw.DrainRequestedAt, &sw.ReleaseSwitchedAt,
		&sw.ActivatedAt, &sw.FinishedAt, &sw.LeaseUntil, &sw.releasePromotionEpoch} {
		*p = utcTimePtr(*p)
	}
	return sw
}
