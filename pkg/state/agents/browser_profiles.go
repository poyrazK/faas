package agents

// Browser profiles (ADR-20261128180713 §2): named copies of a sandbox
// browser's profile, owned by an account or by an organization's resource
// namespace (ADR-20261203195815 §1). apid creates a personal profile the
// first time a session names it, and an organization's when an owner or
// admin asks, and records the session holding it; at most one live
// session holds a profile read_write. agentd reserves each save against
// SandboxSnapshotBytesPerAccount, and once vmmd has written the sealed
// archive makes it the profile's current generation; the generation it
// replaces is kept as an old save the sweep deletes, so a failed save never
// loses the last good copy.

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Browser profile modes.
const (
	BrowserProfileReadWrite = "read_write"
	BrowserProfileReadOnly  = "read_only"
)

// Profile kinds (ADR-20261124075005 amendment 10): a browser session's
// Chromium profile, or a desktop session's home. Both kinds share one name
// space per account, the saves, sealing and sweeps.
const (
	ProfileKindBrowser = "browser"
	ProfileKindDesktop = "desktop"
)

// ProfileKindError is a session naming a profile of the other kind.
type ProfileKindError struct {
	// Kind is the named profile's kind.
	Kind string
}

func (e *ProfileKindError) Error() string {
	return fmt.Sprintf("agents: the name is a %s profile's", e.Kind)
}

// ProfileError is why a session could not hold, or apid delete, a profile
// of Kind: a *BrowserProfileInUseError, ErrBrowserProfileDeleting or a
// *ProfileKindError, which it wraps, so callers answer in the kind's terms.
type ProfileError struct {
	Kind string
	Err  error
}

func (e *ProfileError) Error() string { return e.Err.Error() }
func (e *ProfileError) Unwrap() error { return e.Err }

// browserProfileNameRE is a profile name, as the table's check has it.
var browserProfileNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidBrowserProfileName reports whether name may name a profile.
func ValidBrowserProfileName(name string) bool { return browserProfileNameRE.MatchString(name) }

// ErrBrowserProfileDeleting is a profile asked to be deleted, which no new
// session may hold.
var ErrBrowserProfileDeleting = errors.New("agents: the browser profile is being deleted")

// ErrBrowserProfileNotFound is an organization's profile a session named
// that does not exist (ADR-20261203195815 §1).
var ErrBrowserProfileNotFound = errors.New("agents: no such browser profile")

// ErrBrowserProfileExists is a create of a name the owner already has.
var ErrBrowserProfileExists = errors.New("agents: the browser profile exists")

// BrowserProfileInUseError is a profile another live session holds: as
// its writer for a read_write claim, or at all for a delete.
type BrowserProfileInUseError struct {
	SessionID string
}

func (e *BrowserProfileInUseError) Error() string {
	return fmt.Sprintf("agents: the browser profile is in use by session %s", e.SessionID)
}

// BrowserProfileClaim is the profile a new session holds.
type BrowserProfileClaim struct {
	// OwnerID is the organization namespace that owns the profile
	// (ADR-20261203195815 §2); empty is the session's account. An
	// organization's profile must exist: a session never creates one.
	OwnerID string
	Name    string
	Mode    string
	// Kind is ProfileKindBrowser (the default) or ProfileKindDesktop.
	Kind string
	// Max is the plan's SandboxBrowserProfilesMax or
	// SandboxDesktopProfilesMax: a new profile past it is a *LimitError.
	Max int
}

// kind is the claim's kind, browser when unset.
func (c BrowserProfileClaim) kind() string {
	if c.Kind == "" {
		return ProfileKindBrowser
	}
	return c.Kind
}

// profileLimit is the limit a kind's profile count is held to.
func profileLimit(kind string) string {
	if kind == ProfileKindDesktop {
		return "SandboxDesktopProfilesMax"
	}
	return "SandboxBrowserProfilesMax"
}

// BrowserProfile is one profile, as apid lists it.
type BrowserProfile struct {
	ID         string
	Name       string
	Bytes      int64
	Generation int
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastUsedAt time.Time
	// InUseBy is the live session writing it, if any.
	InUseBy string
	// ExpiresAt is when it is deleted if nobody uses it; zero while a live
	// session holds it.
	ExpiresAt time.Time
}

// SessionBrowserProfile is what a session boots its profile from. An empty
// StorageKey is a profile never saved: the session starts with an empty
// one.
type SessionBrowserProfile struct {
	// OwnerID and OwnerPlan are the profile's owner, the session's account
	// or an organization (ADR-20261203195815 §1), whose plan bounds saves.
	OwnerID    string
	OwnerPlan  string
	ProfileID  string
	Mode       string
	Kind       string
	Generation int
	StorageKey string
	SealedKey  []byte
	Bytes      int64
	// RestoreDenied protects a generation published after the session was admitted.
	RestoreDenied bool
}

// BrowserProfileSaveKey is where a profile save's sealed archive lives.
func BrowserProfileSaveKey(accountID, profileID, saveID string) string {
	return "agents/browser-profiles/" + accountID + "/" + profileID + "/" + saveID + ".tar.gz"
}

// holdBrowserProfile makes session hold the claimed profile, creating it
// within the plan's profiles, inside the account's lock. An organization's
// profile is held under the organization's lock as well, which its creates,
// deletes and saves take.
func (s *Store) holdBrowserProfile(ctx context.Context, tx pgx.Tx, a SandboxAdmission, sessionID string, requiresAppRead bool) error {
	c := *a.BrowserProfile
	accountID := a.AccountID
	kind := c.kind()
	if !ValidBrowserProfileName(c.Name) || (c.Mode != BrowserProfileReadWrite && c.Mode != BrowserProfileReadOnly) ||
		(kind != ProfileKindBrowser && kind != ProfileKindDesktop) {
		return fmt.Errorf("hold browser profile: invalid name %q, mode %q or kind %q", c.Name, c.Mode, kind)
	}
	owner := accountID
	if c.OwnerID != "" && c.OwnerID != accountID {
		if requiresAppRead {
			return ErrSandboxAppReadRequired
		}
		owner = c.OwnerID
		if err := s.q.LockAccountAgents(ctx, tx, owner); err != nil {
			return fmt.Errorf("lock browser profile owner: %w", err)
		}
	}
	row, err := s.q.LockSandboxBrowserProfile(ctx, tx, sqlc.LockSandboxBrowserProfileParams{AccountID: owner, Name: c.Name})
	var id string
	switch {
	case errors.Is(err, pgx.ErrNoRows) && c.OwnerID != "":
		return ErrBrowserProfileNotFound
	case errors.Is(err, pgx.ErrNoRows):
		n, err := s.q.CountSandboxBrowserProfiles(ctx, tx, sqlc.CountSandboxBrowserProfilesParams{AccountID: accountID, Kind: kind})
		if err != nil {
			return fmt.Errorf("count browser profiles: %w", err)
		}
		if int(n) >= c.Max {
			return &LimitError{Limit: profileLimit(kind), Max: c.Max, Observed: int(n)}
		}
		if id, err = s.q.InsertSandboxBrowserProfile(ctx, tx, sqlc.InsertSandboxBrowserProfileParams{AccountID: accountID, Name: c.Name,
			Kind: kind}); err != nil {
			return fmt.Errorf("insert browser profile: %w", err)
		}
	case err != nil:
		return fmt.Errorf("lock browser profile: %w", err)
	case row.Deleting:
		return &ProfileError{Kind: kind, Err: ErrBrowserProfileDeleting}
	case row.Kind != kind:
		return &ProfileError{Kind: kind, Err: &ProfileKindError{Kind: row.Kind}}
	default:
		if row.RequiresAppRead && (!a.AppReadAllowed || a.TenantID != "" && a.TenantID != row.AppReadTenantID || owner != accountID) {
			return ErrSandboxAppReadRequired
		}
		id = row.ID
	}
	if c.Mode == BrowserProfileReadWrite {
		holders, err := s.q.SandboxBrowserProfileHolders(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("read browser profile holders: %w", err)
		}
		for _, h := range holders {
			if h.Mode == BrowserProfileReadWrite && h.SessionID != sessionID {
				return &ProfileError{Kind: kind, Err: &BrowserProfileInUseError{SessionID: h.SessionID}}
			}
		}
	}
	if err := s.q.HoldSandboxBrowserProfile(ctx, tx, sqlc.HoldSandboxBrowserProfileParams{Mode: c.Mode, SessionID: sessionID, ProfileID: id}); err != nil {
		return fmt.Errorf("hold browser profile: %w", err)
	}
	if err := s.q.SetSandboxSessionBrowserProfile(ctx, tx, sqlc.SetSandboxSessionBrowserProfileParams{ProfileID: id, Mode: c.Mode,
		SessionID: sessionID, ProfileRequiresAppRead: row.RequiresAppRead}); err != nil {
		return fmt.Errorf("set session browser profile: %w", err)
	}
	return nil
}

// CreateBrowserProfile creates an empty profile for owner, an
// organization namespace (ADR-20261203195815 §1), within max profiles.
// It is a browser profile; desktop profiles stay personal.
// ErrBrowserProfileExists: the name is taken, or still being deleted;
// *LimitError: the owner has max.
func (s *Store) CreateBrowserProfile(ctx context.Context, ownerID, name string, max int) (BrowserProfile, error) {
	if !isUUID(ownerID) || !ValidBrowserProfileName(name) {
		return BrowserProfile{}, fmt.Errorf("create browser profile: invalid owner or name %q", name)
	}
	var out BrowserProfile
	err := s.locked(ctx, ownerID, func(tx pgx.Tx) error {
		_, err := s.q.LockSandboxBrowserProfile(ctx, tx, sqlc.LockSandboxBrowserProfileParams{AccountID: ownerID, Name: name})
		switch {
		case err == nil:
			return ErrBrowserProfileExists
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("lock browser profile: %w", err)
		}
		n, err := s.q.CountSandboxBrowserProfiles(ctx, tx, sqlc.CountSandboxBrowserProfilesParams{AccountID: ownerID, Kind: ProfileKindBrowser})
		if err != nil {
			return fmt.Errorf("count browser profiles: %w", err)
		}
		if int(n) >= max {
			return &LimitError{Limit: "SandboxBrowserProfilesMax", Max: max, Observed: int(n)}
		}
		id, err := s.q.InsertSandboxBrowserProfile(ctx, tx, sqlc.InsertSandboxBrowserProfileParams{AccountID: ownerID, Name: name,
			Kind: ProfileKindBrowser})
		if err != nil {
			return fmt.Errorf("insert browser profile: %w", err)
		}
		now := time.Now().UTC()
		out = BrowserProfile{ID: id, Name: name, CreatedAt: now, UpdatedAt: now, LastUsedAt: now}
		return nil
	})
	return out, err
}

// BrowserProfiles lists an account's browser profiles by name, at most
// limit.
func (s *Store) BrowserProfiles(ctx context.Context, accountID string, limit int) ([]BrowserProfile, error) {
	return s.Profiles(ctx, accountID, ProfileKindBrowser, limit)
}

// Profiles lists an account's profiles of kind by name, at most limit.
func (s *Store) Profiles(ctx context.Context, accountID, kind string, limit int) ([]BrowserProfile, error) {
	if !isUUID(accountID) {
		return nil, nil
	}
	rows, err := s.q.ListSandboxBrowserProfiles(ctx, s.pool, sqlc.ListSandboxBrowserProfilesParams{AccountID: accountID, Kind: kind,
		MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list browser profiles: %w", err)
	}
	out := make([]BrowserProfile, 0, len(rows))
	for _, r := range rows {
		p := BrowserProfile{ID: r.ID, Name: r.Name, Bytes: r.Bytes, Generation: int(r.Generation), CreatedAt: r.CreatedAt.Time.UTC(),
			UpdatedAt: r.UpdatedAt.Time.UTC(), LastUsedAt: r.LastUsedAt.Time.UTC(), InUseBy: r.InUseBy}
		if !r.Held {
			p.ExpiresAt = profileExpiresAt(r.OwnerPlan, r.LastUsedAt.Time, r.ExpiryNoticeAt.Time, time.Now())
		}
		out = append(out, p)
	}
	return out, nil
}

// DeleteBrowserProfile asks for a browser profile to be deleted: agentd's
// sweep deletes its archives and row. ErrNotFound: no such profile;
// *BrowserProfileInUseError: a live session holds it.
func (s *Store) DeleteBrowserProfile(ctx context.Context, accountID, name string) error {
	return s.DeleteProfile(ctx, accountID, ProfileKindBrowser, name)
}

// DeleteProfile is DeleteBrowserProfile for a profile of kind; a profile
// of the other kind is ErrNotFound.
func (s *Store) DeleteProfile(ctx context.Context, accountID, kind, name string) error {
	if !isUUID(accountID) || !ValidBrowserProfileName(name) {
		return ErrNotFound
	}
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		row, err := s.q.LockSandboxBrowserProfile(ctx, tx, sqlc.LockSandboxBrowserProfileParams{AccountID: accountID, Name: name})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && (row.Deleting || row.Kind != kind)) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("lock browser profile: %w", err)
		}
		holders, err := s.q.SandboxBrowserProfileHolders(ctx, tx, row.ID)
		if err != nil {
			return fmt.Errorf("read browser profile holders: %w", err)
		}
		if len(holders) > 0 {
			return &ProfileError{Kind: kind, Err: &BrowserProfileInUseError{SessionID: holders[0].SessionID}}
		}
		if _, err := s.q.RequestSandboxBrowserProfileDelete(ctx, tx, row.ID); err != nil {
			return fmt.Errorf("request browser profile delete: %w", err)
		}
		return nil
	})
}

// SessionBrowserProfile is the profile a session holds. ErrNotFound: it
// holds none.
func (s *Store) SessionBrowserProfile(ctx context.Context, sessionID string) (SessionBrowserProfile, error) {
	if !isUUID(sessionID) {
		return SessionBrowserProfile{}, ErrNotFound
	}
	r, err := s.q.SandboxSessionBrowserProfile(ctx, s.pool, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionBrowserProfile{}, ErrNotFound
	}
	if err != nil {
		return SessionBrowserProfile{}, fmt.Errorf("read session browser profile: %w", err)
	}
	return SessionBrowserProfile{OwnerID: r.OwnerID, OwnerPlan: r.OwnerPlan, ProfileID: r.ProfileID, Mode: r.Mode, Kind: r.Kind,
		Generation: int(r.Generation), StorageKey: r.StorageKey,
		SealedKey: r.SealedKey, Bytes: r.Bytes, RestoreDenied: r.RestoreDenied}, nil
}

// BrowserProfileSaveReservation reserves room for one profile save.
type BrowserProfileSaveReservation struct {
	SaveID     string
	AccountID  string
	ProfileID  string
	SandboxID  string
	MaxBytes   int64
	QuotaBytes int64
}

// BrowserProfileSave is a reserved save: where vmmd writes it and at most
// how much.
type BrowserProfileSave struct {
	ID            string
	StorageKey    string
	ReservedBytes int64
}

// ReserveBrowserProfileSave reserves a save within what is left of the
// account's quota, which workspaces and profiles share, up to MaxBytes. A
// full quota is a *LimitError on SandboxSnapshotBytesPerAccount.
func (s *Store) ReserveBrowserProfileSave(ctx context.Context, r BrowserProfileSaveReservation) (BrowserProfileSave, error) {
	if !isUUID(r.SaveID) || !isUUID(r.ProfileID) || !isUUID(r.SandboxID) || r.MaxBytes <= 0 || r.QuotaBytes <= 0 {
		return BrowserProfileSave{}, errors.New("reserve browser profile save: invalid reservation")
	}
	key := BrowserProfileSaveKey(r.AccountID, r.ProfileID, r.SaveID)
	var reserved int64
	err := s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		used, err := s.storedBytes(ctx, tx, r.AccountID)
		if err != nil {
			return err
		}
		if used >= r.QuotaBytes {
			return &LimitError{Limit: "SandboxSnapshotBytesPerAccount", Max: int(r.QuotaBytes), Observed: int(used)}
		}
		reserved = min(r.MaxBytes, r.QuotaBytes-used)
		if err := s.q.InsertSandboxBrowserProfileSave(ctx, tx, sqlc.InsertSandboxBrowserProfileSaveParams{SaveID: r.SaveID, ProfileID: r.ProfileID,
			AccountID: r.AccountID, SandboxID: r.SandboxID, StorageKey: key, ReservedBytes: reserved}); err != nil {
			return fmt.Errorf("insert browser profile save: %w", err)
		}
		return nil
	})
	if err != nil {
		return BrowserProfileSave{}, err
	}
	return BrowserProfileSave{ID: r.SaveID, StorageKey: key, ReservedBytes: reserved}, nil
}

// storedBytes is what counts against SandboxSnapshotBytesPerAccount:
// workspaces and profiles.
func (s *Store) storedBytes(ctx context.Context, tx pgx.Tx, accountID string) (int64, error) {
	workspaces, err := s.q.SandboxSnapshotBytesUsed(ctx, tx, accountID)
	if err != nil {
		return 0, fmt.Errorf("sum sandbox snapshots: %w", err)
	}
	profiles, err := s.q.SandboxBrowserProfileBytesUsed(ctx, tx, accountID)
	if err != nil {
		return 0, fmt.Errorf("sum browser profiles: %w", err)
	}
	return workspaces + profiles, nil
}

// ErrBrowserProfileSaveGone is a save whose reservation is gone (swept) or
// whose profile is being deleted: vmmd deletes the archive.
var ErrBrowserProfileSaveGone = errors.New("agents: the browser profile save is no longer reserved")

// CompleteBrowserProfileSave makes a written save its profile's current
// generation and keeps the one it replaces as an old save.
func (s *Store) CompleteBrowserProfileSave(ctx context.Context, saveID, sandboxID string, bytes int64, sha256 string, sealedKey []byte) error {
	if !isUUID(saveID) || !isUUID(sandboxID) || bytes < 0 || len(sha256) != 64 || len(sealedKey) == 0 {
		return errors.New("complete browser profile save: invalid save")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		save, err := s.q.LockPendingSandboxBrowserProfileSave(ctx, tx, sqlc.LockPendingSandboxBrowserProfileSaveParams{SaveID: saveID, SandboxID: sandboxID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBrowserProfileSaveGone
		}
		if err != nil {
			return fmt.Errorf("lock browser profile save: %w", err)
		}
		if bytes > save.ReservedBytes {
			return ErrBrowserProfileSaveGone
		}
		if err := s.q.RetireSandboxBrowserProfileGeneration(ctx, tx, sqlc.RetireSandboxBrowserProfileGenerationParams{SandboxID: sandboxID,
			ProfileID: save.ProfileID}); err != nil {
			return fmt.Errorf("retire browser profile generation: %w", err)
		}
		n, err := s.q.SetSandboxBrowserProfileGeneration(ctx, tx, sqlc.SetSandboxBrowserProfileGenerationParams{StorageKey: save.StorageKey,
			SealedKey: sealedKey, Bytes: bytes, Sha256: sha256, ProfileID: save.ProfileID, RequiresAppRead: save.RequiresAppRead,
			TenantID: save.TenantID})
		if err != nil {
			return fmt.Errorf("set browser profile generation: %w", err)
		}
		if n == 0 {
			return ErrBrowserProfileSaveGone
		}
		if _, err := s.q.DeleteSandboxBrowserProfileSave(ctx, tx, saveID); err != nil {
			return fmt.Errorf("delete browser profile save: %w", err)
		}
		return nil
	})
}

// DropBrowserProfileSave deletes a save's row: one that failed, or one
// whose archive the sweep deleted.
func (s *Store) DropBrowserProfileSave(ctx context.Context, saveID string) error {
	if !isUUID(saveID) {
		return nil
	}
	if _, err := s.q.DeleteSandboxBrowserProfileSave(ctx, s.pool, saveID); err != nil {
		return fmt.Errorf("delete browser profile save: %w", err)
	}
	return nil
}

// SweepableArchive is an archive the sweep deletes, and the row it goes
// with.
type SweepableArchive struct {
	ID         string
	StorageKey string
}

// SweepableBrowserProfileSaves are old generations (kept pendingTTL, for a
// session still loading one) and reservations never
// completed within pendingTTL.
func (s *Store) SweepableBrowserProfileSaves(ctx context.Context, pendingTTL time.Duration, limit int) ([]SweepableArchive, error) {
	rows, err := s.q.ListSweepableSandboxBrowserProfileSaves(ctx, s.pool, sqlc.ListSweepableSandboxBrowserProfileSavesParams{
		PendingTtlSeconds: pendingTTL.Seconds(), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list sweepable browser profile saves: %w", err)
	}
	out := make([]SweepableArchive, 0, len(rows))
	for _, r := range rows {
		out = append(out, SweepableArchive{ID: r.ID, StorageKey: r.StorageKey})
	}
	return out, nil
}

// MarkIdleBrowserProfiles asks for profiles unused past their plan's idle
// days, and warned about SandboxBrowserProfileExpiryNoticeDays ago or more,
// to be deleted, and reports how many.
func (s *Store) MarkIdleBrowserProfiles(ctx context.Context) (int64, error) {
	days := api.SandboxBrowserProfileKeepDays()
	n, err := s.q.MarkIdleSandboxBrowserProfiles(ctx, s.pool, sqlc.MarkIdleSandboxBrowserProfilesParams{IdleDaysFree: int32(days[0]),
		IdleDaysHobby: int32(days[1]), IdleDaysPro: int32(days[2]), IdleDaysScale: int32(days[3]),
		NoticeDays: int32(api.SandboxBrowserProfileExpiryNoticeDays)})
	if err != nil {
		return 0, fmt.Errorf("mark idle browser profiles: %w", err)
	}
	return n, nil
}

// SweepableBrowserProfiles are profiles asked to be deleted that no live
// session holds; StorageKey is their current archive, if any.
func (s *Store) SweepableBrowserProfiles(ctx context.Context, limit int) ([]SweepableArchive, error) {
	rows, err := s.q.ListSweepableSandboxBrowserProfiles(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("list sweepable browser profiles: %w", err)
	}
	out := make([]SweepableArchive, 0, len(rows))
	for _, r := range rows {
		out = append(out, SweepableArchive{ID: r.ID, StorageKey: r.StorageKey})
	}
	return out, nil
}

// DeleteSweptBrowserProfile deletes a profile's row once its archive is
// gone, unless a session took it meanwhile.
func (s *Store) DeleteSweptBrowserProfile(ctx context.Context, profileID string) error {
	if _, err := s.q.DeleteSandboxBrowserProfile(ctx, s.pool, profileID); err != nil {
		return fmt.Errorf("delete browser profile: %w", err)
	}
	return nil
}

// BrowserProfileStoredBytes is each account's stored profile bytes, for
// metering.
func (s *Store) BrowserProfileStoredBytes(ctx context.Context) (map[string]int64, error) {
	rows, err := s.q.SandboxBrowserProfileStoredBytes(ctx, s.pool)
	if err != nil {
		return nil, fmt.Errorf("sum browser profile bytes: %w", err)
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.AccountID] = r.Bytes
	}
	return out, nil
}
