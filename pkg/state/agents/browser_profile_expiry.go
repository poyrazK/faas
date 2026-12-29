package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ProfileExpiryNotice is a browser or desktop profile that is deleted at
// ExpiresAt unless somebody uses it, claimed to be emailed about
// (ADR-20261128180713 §2 amendment 1).
type ProfileExpiryNotice struct {
	ID string
	// OwnerID is an account, or an organization when OrgOwned.
	OwnerID   string
	OwnerPlan string
	OrgOwned  bool
	Name      string
	Kind      string
	Bytes     int64
	NoticeAt  time.Time
	// LastUsedAt is when a session last started with it.
	LastUsedAt time.Time
	ExpiresAt  time.Time
	// Current is false for a profile used, held or deleted since its notice:
	// there is nothing left to warn about.
	Current bool
}

// profileExpiresAt is when an unused profile is deleted: at the end of its
// plan's idle days, and never less than the notice period after its notice.
// One not warned about yet gets its notice now at the earliest.
func profileExpiresAt(plan string, lastUsed, notice, now time.Time) time.Time {
	idle := time.Duration(api.SandboxBrowserProfileKeepDays()[api.Plan(plan).PlanIndex()]) * 24 * time.Hour
	period := time.Duration(api.SandboxBrowserProfileExpiryNoticeDays) * 24 * time.Hour
	if notice.Before(lastUsed.Add(idle - period)) {
		notice = now
	}
	at := lastUsed.Add(idle)
	if warned := notice.Add(period); warned.After(at) {
		at = warned
	}
	return at.UTC()
}

// WarnIdleBrowserProfiles starts the notice period of profiles close to
// their plan's idle days, and reports how many.
func (s *Store) WarnIdleBrowserProfiles(ctx context.Context) (int64, error) {
	days := api.SandboxBrowserProfileKeepDays()
	n, err := s.q.WarnIdleSandboxBrowserProfiles(ctx, s.pool, sqlc.WarnIdleSandboxBrowserProfilesParams{IdleDaysFree: int32(days[0]),
		IdleDaysHobby: int32(days[1]), IdleDaysPro: int32(days[2]), IdleDaysScale: int32(days[3]),
		NoticeDays: int32(api.SandboxBrowserProfileExpiryNoticeDays)})
	if err != nil {
		return 0, fmt.Errorf("warn idle browser profiles: %w", err)
	}
	return n, nil
}

// ClaimProfileExpiryNotices claims every notice due an email of at most
// owners owners not emailed within digest. An unfinished claim is due again
// after lease.
func (s *Store) ClaimProfileExpiryNotices(ctx context.Context, owners int, digest, lease time.Duration) ([]ProfileExpiryNotice, error) {
	rows, err := s.q.ClaimSandboxProfileExpiryNotices(ctx, s.pool, sqlc.ClaimSandboxProfileExpiryNoticesParams{MaxOwners: int32(owners),
		DigestSeconds: digest.Seconds(), LeaseSeconds: lease.Seconds()})
	if err != nil {
		return nil, fmt.Errorf("claim sandbox profile expiry notices: %w", err)
	}
	out := make([]ProfileExpiryNotice, 0, len(rows))
	for _, r := range rows {
		out = append(out, ProfileExpiryNotice{ID: r.ID, OwnerID: r.OwnerID, OwnerPlan: r.OwnerPlan, OrgOwned: r.OrgOwned, Name: r.Name,
			Kind: r.Kind, Bytes: r.Bytes, NoticeAt: r.ExpiryNoticeAt.Time.UTC(), LastUsedAt: r.LastUsedAt.Time.UTC(), Current: r.Current,
			ExpiresAt: profileExpiresAt(r.OwnerPlan, r.LastUsedAt.Time, r.ExpiryNoticeAt.Time, time.Now())})
	}
	return out, nil
}

// FinishProfileExpiryNotices ends claimed notices; sent also records that
// an email named them.
func (s *Store) FinishProfileExpiryNotices(ctx context.Context, ids []string, sent bool) error {
	if len(ids) == 0 {
		return nil
	}
	if err := s.q.FinishSandboxProfileExpiryNotices(ctx, s.pool, sqlc.FinishSandboxProfileExpiryNoticesParams{ProfileIds: ids, Sent: sent}); err != nil {
		return fmt.Errorf("finish sandbox profile expiry notices: %w", err)
	}
	return nil
}
