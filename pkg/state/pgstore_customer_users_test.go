package state_test

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgCustomer360Users(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	other, err := s.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, Slug: "u-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, tenant, account.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	minute := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	rule := uuid.NewString()
	record := func(appID, hash string, at time.Time, requests, errs int64) {
		t.Helper()
		if _, err := s.RecordAPIConsumerUsage(ctx, state.APIConsumerUsageEvent{EventID: uuid.NewString(), AccountID: account.ID,
			AppID: appID, ConsumerKey: state.AnonymousConsumerKey, PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: rule,
			SubjectHash: hash, WindowStart: at, RequestCount: requests, ErrorCount: errs, BillableUnits: requests}); err != nil {
			t.Fatal(err)
		}
	}
	alice, bob, carol := api.SubjectHash("alice"), api.SubjectHash("bob"), api.SubjectHash("carol")
	record(app.ID, alice, minute, 3, 1)
	record(app.ID, alice, minute, 2, 0) // same minute adds up
	record(app.ID, bob, minute.Add(time.Minute), 4, 0)
	record(other.ID, alice, minute.Add(2*time.Minute), 1, 0)
	record(app.ID, carol, minute.Add(-3*time.Hour), 1, 1) // outside the window
	record(app.ID, "not-a-hash", minute, 9, 9)            // dropped, never an error
	record(app.ID, "", minute, 9, 0)                      // no sub: no user

	// The key is created once and the stored digest is neither the sub nor
	// its hash.
	var keys int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_subject_keys WHERE account_id=$1`, account.ID).Scan(&keys); err != nil || keys != 1 {
		t.Fatalf("keys = %d, %v", keys, err)
	}
	var digests [][]byte
	rows, err := pool.Query(ctx, `SELECT DISTINCT subject_digest FROM platform_tenant_user_minutes WHERE account_id=$1`, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var d []byte
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		digests = append(digests, d)
	}
	rows.Close()
	if len(digests) != 3 {
		t.Fatalf("digests = %d, want 3 (alice, bob, carol)", len(digests))
	}
	for _, d := range digests {
		for _, raw := range []string{"alice", alice} {
			if bytes.Contains(d, []byte(raw)) {
				t.Fatalf("digest holds %q", raw)
			}
		}
	}

	since, until := minute, minute.Add(time.Hour)
	users, err := s.Customer360TenantUsers(ctx, account.ID, tenant, since, until)
	if err != nil || len(users) != 2 {
		t.Fatalf("users = %+v, %v", users, err)
	}
	for _, u := range users {
		want := state.Customer360AppUsers{AppID: app.ID, Users: 2, AffectedUsers: 1}
		if u.AppID == other.ID {
			want = state.Customer360AppUsers{AppID: other.ID, Users: 1}
		}
		if u != want {
			t.Fatalf("users = %+v, want %+v", u, want)
		}
	}

	activity, err := s.Customer360UserActivity(ctx, account.ID, tenant, alice, since, until)
	if err != nil || len(activity) != 2 {
		t.Fatalf("alice = %+v, %v", activity, err)
	}
	for _, a := range activity {
		if (a.AppID == app.ID && (a.Requests != 5 || a.Errors != 1 || !a.LastSeen.Equal(minute))) ||
			(a.AppID == other.ID && (a.Requests != 1 || !a.LastSeen.Equal(minute.Add(2*time.Minute)))) {
			t.Fatalf("alice = %+v", activity)
		}
	}
	if got, err := s.Customer360UserActivity(ctx, account.ID, tenant, api.SubjectHash("nobody"), since, until); err != nil || len(got) != 0 {
		t.Fatalf("unknown user = %+v, %v", got, err)
	}
	// Another account has no key: nothing matches, nothing is created.
	stranger, _ := seedPgAccountAndApp(t, s, ctx)
	if got, err := s.Customer360UserActivity(ctx, stranger.ID, tenant, alice, since, until); err != nil || len(got) != 0 {
		t.Fatalf("stranger = %+v, %v", got, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM account_subject_keys WHERE account_id=$1`, stranger.ID).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("stranger keys = %d, %v", keys, err)
	}
	if _, err := s.Customer360UserActivity(ctx, account.ID, tenant, "ALICE", since, until); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("bad hash err = %v", err)
	}
}

// testSubjectKeySealer stands in for apid's account-domain sealer: it marks
// and masks the key, so a test can tell a sealed key from a raw one.
type testSubjectKeySealer struct{}

const testSubjectKeyPrefix = "test-sealed:"

func (testSubjectKeySealer) SealSubjectKey(key []byte) ([]byte, error) {
	out := []byte(testSubjectKeyPrefix)
	for _, b := range key {
		out = append(out, b^0x5a)
	}
	return out, nil
}

func (testSubjectKeySealer) OpenSubjectKey(sealed []byte) ([]byte, error) {
	rest, ok := bytes.CutPrefix(sealed, []byte(testSubjectKeyPrefix))
	if !ok {
		return nil, errors.New("not sealed by testSubjectKeySealer")
	}
	out := make([]byte, 0, len(rest))
	for _, b := range rest {
		out = append(out, b^0x5a)
	}
	return out, nil
}

// adr: 20261209093623 — the digest key is stored sealed; a store without a
// sealer still bills usage but counts no users and digests nothing.
func TestPgSubjectKeySealed(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, tenant, account.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	minute := time.Now().UTC().Truncate(time.Minute).Add(-time.Hour)
	record := func(store *state.PgStore) {
		t.Helper()
		if _, err := store.RecordAPIConsumerUsage(ctx, state.APIConsumerUsageEvent{EventID: uuid.NewString(), AccountID: account.ID,
			AppID: app.ID, ConsumerKey: state.AnonymousConsumerKey, PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: uuid.NewString(),
			SubjectHash: api.SubjectHash("alice"), WindowStart: minute, RequestCount: 1, BillableUnits: 1}); err != nil {
			t.Fatal(err)
		}
	}
	unsealed := state.NewPgStore(pool)
	record(unsealed)
	var users, keys int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM platform_tenant_user_minutes WHERE account_id=$1),
		(SELECT count(*) FROM account_subject_keys WHERE account_id=$1)`, account.ID).Scan(&users, &keys); err != nil || users != 0 || keys != 0 {
		t.Fatalf("without a sealer: users %d keys %d, %v", users, keys, err)
	}
	if _, err := unsealed.SubjectDigest(ctx, account.ID, api.SubjectHash("alice")); !errors.Is(err, state.ErrSubjectKeyUnavailable) {
		t.Fatalf("SubjectDigest without a sealer = %v", err)
	}

	record(s)
	var sealed []byte
	if err := pool.QueryRow(ctx, `SELECT key_sealed FROM account_subject_keys WHERE account_id=$1`, account.ID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(sealed, []byte(testSubjectKeyPrefix)) {
		t.Fatalf("stored key is not sealed: %x", sealed)
	}
	// Another apid opens the same key, so digests match across processes.
	other := state.NewPgStore(pool)
	other.SetSubjectKeySealer(testSubjectKeySealer{})
	a, err := s.SubjectDigest(ctx, account.ID, api.SubjectHash("alice"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := other.SubjectDigest(ctx, account.ID, api.SubjectHash("alice"))
	if err != nil || !bytes.Equal(a, b) {
		t.Fatalf("digests differ across stores: %x %x %v", a, b, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM platform_tenant_user_minutes WHERE account_id=$1`, account.ID).Scan(&users); err != nil || users != 1 {
		t.Fatalf("with a sealer: users %d, %v", users, err)
	}
}

func TestPgSubjectKeyNotCachedFromRolledBackTx(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	account, app := seedPgAccountAndApp(t, s, ctx)
	tenant := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO platform_tenants(id,account_id,external_ref,name) VALUES($1,$2,$3,$3)`, tenant, account.ID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	event := state.APIConsumerUsageEvent{EventID: uuid.NewString(), AccountID: account.ID, AppID: app.ID,
		ConsumerKey: state.AnonymousConsumerKey, PlatformTenantID: tenant, PlatformTenantJWTAuthorizationRuleID: uuid.NewString(),
		SubjectHash: api.SubjectHash("alice"), WindowStart: time.Now().UTC().Truncate(time.Minute), RequestCount: 1, BillableUnits: 1}
	lost, err := s.SubjectDigestInRolledBackTx(ctx, event)
	if err != nil || lost == nil {
		t.Fatalf("digest in tx = %x, %v", lost, err)
	}
	if s.SubjectKeyCached(account.ID) {
		t.Fatal("a key from a rolled-back transaction was cached")
	}
	if _, err := s.RecordAPIConsumerUsage(ctx, event); err != nil {
		t.Fatal(err)
	}
	if !s.SubjectKeyCached(account.ID) {
		t.Fatal("committed key was not cached")
	}
	kept, err := s.SubjectDigest(ctx, account.ID, api.SubjectHash("alice"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(kept, lost) {
		t.Fatal("digest still uses the rolled-back key")
	}
	var stored []byte
	if err := pool.QueryRow(ctx, `SELECT subject_digest FROM platform_tenant_user_minutes WHERE account_id=$1`, account.ID).Scan(&stored); err != nil || !bytes.Equal(stored, kept) {
		t.Fatalf("stored digest %x, want %x (%v)", stored, kept, err)
	}
}
