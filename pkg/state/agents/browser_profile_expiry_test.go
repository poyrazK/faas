// adr: 20261128180713 §2 amendment 1 — an unused profile is deleted only
// after a notice its owner had the whole notice period to act on; using it
// takes the notice back; one email a day lists all of an owner's profiles.
package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

const profileNoticeDays = 7

func closeProfileSession(t *testing.T, pool *pgxpool.Pool, id string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE sandbox_sessions SET state='closed', closed_at=now() WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
}

func execProfile(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

func warnProfiles(t *testing.T, s *agents.Store, want int64) {
	t.Helper()
	if n, err := s.WarnIdleBrowserProfiles(context.Background()); err != nil || n != want {
		t.Fatalf("profiles warned about %d, %v; want %d", n, err, want)
	}
}

func markProfiles(t *testing.T, s *agents.Store, want int64) {
	t.Helper()
	if n, err := s.MarkIdleBrowserProfiles(context.Background()); err != nil || n != want {
		t.Fatalf("profiles marked %d, %v; want %d", n, err, want)
	}
}

func TestIdleBrowserProfilesAreWarnedBeforeDeletion(t *testing.T) {
	pool, s := agentdFixture(t) // The account's plan keeps profiles 90 days.
	ctx := context.Background()
	sb, err := profileSession(t, s, "old", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	expires := func() time.Time {
		t.Helper()
		list, err := s.BrowserProfiles(ctx, account, 10)
		if err != nil || len(list) != 1 {
			t.Fatalf("profiles %+v, %v", list, err)
		}
		return list[0].ExpiresAt
	}
	near := func(got time.Time, days int) {
		t.Helper()
		if d := time.Until(got) - time.Duration(days)*24*time.Hour; d.Abs() > time.Minute {
			t.Fatalf("expires %v; want in %d days", got, days)
		}
	}
	// Long overdue, but a session holds it: no notice, no date.
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '100 days'`)
	warnProfiles(t, s, 0)
	markProfiles(t, s, 0)
	if got := expires(); !got.IsZero() {
		t.Fatalf("a held profile expires %v", got)
	}
	// Released, it still gets the whole notice period.
	closeProfileSession(t, pool, sb.ID)
	near(expires(), profileNoticeDays)
	warnProfiles(t, s, 1)
	warnProfiles(t, s, 0)
	markProfiles(t, s, 0)
	near(expires(), profileNoticeDays)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET expiry_notice_at=now()-interval '6 days 23 hours'`)
	markProfiles(t, s, 0)

	// Using it takes the notice back; the next one starts over.
	used, err := profileSession(t, s, "old", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	closeProfileSession(t, pool, used.ID)
	near(expires(), 90)
	warnProfiles(t, s, 0)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '82 days'`)
	warnProfiles(t, s, 0)
	near(expires(), 8)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '83 days 1 hour'`)
	warnProfiles(t, s, 1)
	markProfiles(t, s, 0)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=last_used_at-interval '7 days', expiry_notice_at=expiry_notice_at-interval '7 days'`)
	markProfiles(t, s, 1)
}

// A plan change moves the end date: a notice given under the shorter plan
// does not count once the longer plan's own notice period comes.
func TestProfileNoticeFollowsThePlan(t *testing.T) {
	pool, s := agentdFixture(t)
	sb, err := profileSession(t, s, "shop", agents.BrowserProfileReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	closeProfileSession(t, pool, sb.ID)
	execProfile(t, pool, `UPDATE accounts SET plan='hobby'`)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '25 days'`)
	warnProfiles(t, s, 1)
	execProfile(t, pool, `UPDATE accounts SET plan='pro'`)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=last_used_at-interval '70 days', expiry_notice_at=expiry_notice_at-interval '70 days'`)
	markProfiles(t, s, 0)
	warnProfiles(t, s, 1)
	markProfiles(t, s, 0)
}

func TestProfileExpiryNoticeClaims(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	claim := func() []agents.ProfileExpiryNotice {
		t.Helper()
		got, err := s.ClaimProfileExpiryNotices(ctx, 10, 20*time.Hour, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, name := range []string{"shop", "bank"} {
		sb, err := profileSession(t, s, name, agents.BrowserProfileReadOnly)
		if err != nil {
			t.Fatal(err)
		}
		closeProfileSession(t, pool, sb.ID)
	}
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '85 days'`)
	// Never saved: warned about for the deletion's sake, not emailed.
	warnProfiles(t, s, 2)
	if got := claim(); len(got) != 0 {
		t.Fatalf("empty profiles to email about %+v", got)
	}
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET expiry_notice_at=NULL, generation=1, storage_key='k-'||name, sealed_key='\x01', sha256=repeat('a',64)`)
	warnProfiles(t, s, 2)
	got := claim()
	if len(got) != 2 || got[0].OwnerID != account || got[0].OrgOwned || !got[0].Current || got[0].OwnerPlan != "pro" ||
		time.Until(got[0].ExpiresAt) < 6*24*time.Hour+23*time.Hour {
		t.Fatalf("notices %+v", got)
	}
	if again := claim(); len(again) != 0 {
		t.Fatalf("a claim still held was given out again: %+v", again)
	}
	// A claim that ran out is due again; a profile used since is not current.
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET expiry_mail_after=now()-interval '1 second'`)
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now() WHERE name='bank'`)
	ids := map[string]string{}
	for _, n := range claim() {
		if n.Current != (n.Name == "shop") {
			t.Fatalf("notice %+v", n)
		}
		ids[n.Name] = n.ID
	}
	if len(ids) != 2 {
		t.Fatalf("notices due again %v", ids)
	}
	if err := s.FinishProfileExpiryNotices(ctx, []string{ids["bank"]}, false); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishProfileExpiryNotices(ctx, []string{ids["shop"]}, true); err != nil {
		t.Fatal(err)
	}
	// The day's email went out, so the next notice waits for tomorrow's.
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET last_used_at=now()-interval '85 days', expiry_notice_at=NULL WHERE name='bank'`)
	warnProfiles(t, s, 1)
	if got := claim(); len(got) != 0 {
		t.Fatalf("a second email the same day %+v", got)
	}
	execProfile(t, pool, `UPDATE sandbox_browser_profiles SET expiry_mailed_at=now()-interval '21 hours' WHERE name='shop'`)
	if got := claim(); len(got) != 1 || got[0].Name != "bank" {
		t.Fatalf("the next day's notices %+v", got)
	}
}
