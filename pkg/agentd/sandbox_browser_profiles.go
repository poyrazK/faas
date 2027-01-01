package agentd

// Browser profiles (ADR-20261128180713 §2). A browser session holding a
// profile starts with it: agentd names its current archive to vmmd, which
// unpacks it before the session is reported booted. A save reaches agentd
// on the session's stream like a workspace persist (kind browser_profile):
// agentd reserves it against SandboxSnapshotBytesPerAccount, within the
// plan's SandboxBrowserProfileMaxMB, and once vmmd has written the sealed
// archive makes it the profile's current generation. The sweep deletes
// replaced generations, reservations never completed, and profiles asked
// to be deleted or idle past SandboxBrowserProfileIdleDays once no live
// session holds them.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// persistKindBrowserProfile is a profile save's persist kind.
const persistKindBrowserProfile = "browser_profile"

// browserProfileStore is the store's browser profile half;
// *agentstore.Store implements it. A store without it serves no profiles.
type browserProfileStore interface {
	SessionBrowserProfile(ctx context.Context, sessionID string) (agentstore.SessionBrowserProfile, error)
	ReserveBrowserProfileSave(ctx context.Context, r agentstore.BrowserProfileSaveReservation) (agentstore.BrowserProfileSave, error)
	CompleteBrowserProfileSave(ctx context.Context, saveID, sandboxID string, bytes int64, sha256 string, sealedKey []byte) error
	DropBrowserProfileSave(ctx context.Context, saveID string) error
	SweepableBrowserProfileSaves(ctx context.Context, pendingTTL time.Duration, limit int) ([]agentstore.SweepableArchive, error)
	WarnIdleBrowserProfiles(ctx context.Context) (int64, error)
	MarkIdleBrowserProfiles(ctx context.Context) (int64, error)
	SweepableBrowserProfiles(ctx context.Context, limit int) ([]agentstore.SweepableArchive, error)
	DeleteSweptBrowserProfile(ctx context.Context, profileID string) error
}

func (s *Sandboxes) profileStore() browserProfileStore {
	store, _ := s.store.(browserProfileStore)
	return store
}

// sessionBrowserProfile is the profile a claimed browser session holds,
// for its start frame: nil when it holds none. Every boot of a new VM
// loads the archive, a cold resume (no capture left) too, so its first save
// never replaces the profile with an empty browser; a session restored from
// a capture (resume or fork) or reattached has its browser in memory
// already, and keeps the profile only to save it.
//
// If a profile becomes protected after admission, an existing session may
// recover its own workspace and capture. It skips the new archive and loses
// the profile save hook. A first boot still fails if its profile cannot load.
// The largest plan's profile size bounds the load and the owner's plan bounds
// new saves.
func (s *Sandboxes) sessionBrowserProfile(ctx context.Context, claim agentstore.SandboxClaim) (*agentstore.SessionBrowserProfile, *scheddpb.SandboxBrowserProfile, error) {
	store := s.profileStore()
	if store == nil || (!claim.Browser && claim.DesktopResolution == "") {
		return nil, nil, nil
	}
	p, err := store.SessionBrowserProfile(ctx, claim.ID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read session browser profile: %w", err)
	}
	if p.RestoreDenied {
		if claim.Resuming || claim.Reattach != nil {
			s.log.Info("sandbox: skipping a protected profile on recovery", "sandbox_id", claim.ID)
			return nil, nil, nil
		}
		return nil, nil, agentstore.ErrSandboxAppReadRequired
	}
	out := &scheddpb.SandboxBrowserProfile{ProfileId: p.ProfileID, Mode: p.Mode, MaxBytes: browserProfileLoadMaxBytes(p.Kind),
		OwnerId: p.OwnerID}
	if p.Kind == agentstore.ProfileKindDesktop {
		out.Kind = agentstore.ProfileKindDesktop
	}
	if bootsNewBrowser(claim) {
		out.StorageKey, out.SealedKey = p.StorageKey, p.SealedKey
	}
	return &p, out, nil
}

// browserProfileLoadMaxBytes bounds a profile load: the largest plan's
// profile size of its kind (ADR-20261124075005 amendment 10), which any
// save of that kind fit under.
func browserProfileLoadMaxBytes(kind string) int64 {
	if kind == agentstore.ProfileKindDesktop {
		return int64(slices.Max(api.SandboxDesktopProfileMaxMB[:])) << 20
	}
	return int64(slices.Max(api.SandboxBrowserProfileMaxMB[:])) << 20
}

// profileSaveMaxMB is the plan's size for a save of the profile's kind.
func profileSaveMaxMB(kind string, idx int) int {
	if kind == agentstore.ProfileKindDesktop {
		return api.SandboxDesktopProfileMaxMB[idx]
	}
	return api.SandboxBrowserProfileMaxMB[idx]
}

// bootsNewBrowser reports whether a claim starts a browser with nothing in
// memory: no capture to restore and no running VM to take over.
func bootsNewBrowser(claim agentstore.SandboxClaim) bool {
	return claim.Reattach == nil && claim.Resume == nil
}

// profileSave is a reserved save: its row and its archive.
type profileSave struct{ id, key string }

// grantProfileSave answers a profile save's persist request with a
// reservation or a refusal.
func (s *Sandboxes) grantProfileSave(ctx context.Context, ss *session, requestID string, send func(*scheddpb.SandboxRunRequest) error) {
	grant := &scheddpb.SandboxRunPersistGrant{RequestId: requestID}
	save, problem := s.reserveProfileSave(ctx, ss)
	if problem != nil {
		grant.Refusal = problemJSON(problem)
	} else {
		ss.mu.Lock()
		ss.profileSaves[requestID] = profileSave{save.ID, save.StorageKey}
		ss.mu.Unlock()
		grant.SnapshotId, grant.StorageKey, grant.MaxBytes = save.ID, save.StorageKey, save.ReservedBytes
	}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistGrant{PersistGrant: grant}}); err != nil {
		s.log.Warn("agentd: send profile save grant failed", "sandbox_id", ss.claim.ID, "err", err)
	}
}

func (s *Sandboxes) reserveProfileSave(ctx context.Context, ss *session) (agentstore.BrowserProfileSave, *api.Problem) {
	store := s.profileStore()
	switch {
	case store == nil || s.scfg.Workspaces == nil:
		return agentstore.BrowserProfileSave{}, api.ErrSandboxUnsupported("browser_profile", "browser profiles are not enabled here yet")
	case ss.profile == nil || ss.profile.Mode != agentstore.BrowserProfileReadWrite:
		return agentstore.BrowserProfileSave{}, api.ErrValidation("the session holds no browser profile read_write")
	}
	owner, plan := profileSaveOwner(ss.claim, ss.profile)
	idx := plan.PlanIndex()
	quota := api.SandboxSnapshotBytesPerAccount[idx]
	if quota == 0 {
		return agentstore.BrowserProfileSave{}, api.ErrAgentLimit(plan, "SandboxSnapshotBytesPerAccount", 0, 1)
	}
	save, err := store.ReserveBrowserProfileSave(ctx, agentstore.BrowserProfileSaveReservation{SaveID: uuid.NewString(),
		AccountID: owner, ProfileID: ss.profile.ProfileID, SandboxID: ss.claim.ID,
		MaxBytes: int64(profileSaveMaxMB(ss.profile.Kind, idx)) << 20, QuotaBytes: quota})
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		return agentstore.BrowserProfileSave{}, api.ErrAgentLimit(plan, limit.Limit, limit.Max, limit.Observed)
	case err != nil:
		s.log.Warn("agentd: reserve browser profile save failed", "sandbox_id", ss.claim.ID, "err", err)
		return agentstore.BrowserProfileSave{}, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxWorkspaceUnavailable,
			"Browser profile not saved", "the save could not be reserved; save again")
	}
	return save, nil
}

// profileSaveOwner is whom a profile save counts against: the session's
// account, or the organization that owns the profile, with its plan
// (ADR-20261203195815 §1).
func profileSaveOwner(claim agentstore.SandboxClaim, p *agentstore.SessionBrowserProfile) (string, api.Plan) {
	if p.OwnerID == "" || p.OwnerID == claim.AccountID {
		return claim.AccountID, api.Plan(claim.Plan)
	}
	return p.OwnerID, api.Plan(p.OwnerPlan)
}

// recordProfileSave makes a written save the profile's current
// generation, or drops a failed one, and answers vmmd. It reports whether
// the request was a profile save's.
func (s *Sandboxes) recordProfileSave(ctx context.Context, ss *session, done *scheddpb.SandboxRunPersistDone, send func(*scheddpb.SandboxRunRequest) error) bool {
	ss.mu.Lock()
	save, ok := ss.profileSaves[done.GetRequestId()]
	id := save.id
	delete(ss.profileSaves, done.GetRequestId())
	ss.mu.Unlock()
	if !ok {
		return false
	}
	store := s.profileStore()
	recorded := false
	switch {
	case id != done.GetSnapshotId() || store == nil:
	case done.GetFailed():
		if err := s.dropFailedArchive(ctx, save.key, func() error { return store.DropBrowserProfileSave(ctx, id) }); err != nil {
			s.log.Warn("agentd: drop browser profile save failed", "sandbox_id", ss.claim.ID, "save_id", id, "err", err)
		}
	default:
		err := store.CompleteBrowserProfileSave(ctx, id, ss.claim.ID, done.GetBytes(), done.GetSha256(), done.GetSealedKey())
		if err != nil {
			s.log.Warn("agentd: record browser profile save failed", "sandbox_id", ss.claim.ID, "save_id", id, "err", err)
		} else {
			recorded = true
			s.log.Info("agentd: browser profile saved", "sandbox_id", ss.claim.ID, "profile_id", ss.profile.ProfileID, "bytes", done.GetBytes())
		}
	}
	answer := &scheddpb.SandboxRunPersistRecorded{RequestId: done.GetRequestId(), Recorded: recorded}
	if err := send(&scheddpb.SandboxRunRequest{Frame: &scheddpb.SandboxRunRequest_PersistRecorded{PersistRecorded: answer}}); err != nil {
		s.log.Warn("agentd: send profile save record failed", "sandbox_id", ss.claim.ID, "err", err)
	}
	return true
}

// deleteSealedArchive deletes an archive vmmd wrote through crashcrypt:
// its encrypted twin, and a plaintext key should one exist.
func deleteSealedArchive(ctx context.Context, backend storage.StorageBackend, key string) error {
	var errs []error
	for _, k := range []string{key + crashcrypt.Suffix, key} {
		if err := backend.Delete(ctx, k); err != nil && !errors.Is(err, storage.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// sweepBrowserProfiles deletes replaced generations, unused reservations,
// and profiles asked to be deleted or idle that no live session holds. An
// archive that cannot be deleted keeps its row for the next sweep.
func (s *Sandboxes) sweepBrowserProfiles(ctx context.Context) error {
	store := s.profileStore()
	if store == nil || s.scfg.Workspaces == nil {
		return nil
	}
	var errs []error
	// A profile is warned about first and deleted only once that notice is
	// SandboxBrowserProfileExpiryNoticeDays old (§2 amendment 1).
	if _, err := store.WarnIdleBrowserProfiles(ctx); err != nil {
		errs = append(errs, err)
	}
	if _, err := store.MarkIdleBrowserProfiles(ctx); err != nil {
		errs = append(errs, err)
	}
	saves, err := store.SweepableBrowserProfileSaves(ctx, time.Duration(api.SandboxSnapshotPendingSec)*time.Second, snapshotSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, sv := range saves {
		if err := deleteSealedArchive(ctx, s.scfg.Workspaces, sv.StorageKey); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := store.DropBrowserProfileSave(ctx, sv.ID); err != nil {
			errs = append(errs, err)
		}
	}
	profiles, err := store.SweepableBrowserProfiles(ctx, snapshotSweepBatch)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, p := range profiles {
		if p.StorageKey != "" {
			if err := deleteSealedArchive(ctx, s.scfg.Workspaces, p.StorageKey); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := store.DeleteSweptBrowserProfile(ctx, p.ID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
