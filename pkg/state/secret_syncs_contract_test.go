// adr: 20261218082208
package state_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

type secretSyncTestStore = contractTestStore

func TestMemSecretSyncs(t *testing.T) { testSecretSyncs(t, state.NewMemStore()) }

func TestPgSecretSyncs(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretSyncs(t, store)
}

// A sync is created under the owner's limit, leased to one runner at a time,
// records its runs (failing_since kept across failures, cleared on success)
// and owns keys in its target exclusively; deleting it releases them.
func testSecretSyncs(t *testing.T, store secretSyncTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	newSync := func() state.SecretSync {
		return state.SecretSync{AccountID: f.account.ID, Provider: state.SecretSyncProviderDoppler, SourceRef: "doppler:shop/prd",
			TargetKind: state.SecretSyncTargetApp, AppID: f.app.ID, Scope: "production", OnlyKeys: []string{},
			TokenSealed: []byte("sealed"), IntervalSeconds: 300}
	}
	a, err := store.CreateSecretSync(ctx, newSync(), 2)
	if err != nil || a.ID == "" || a.Status != state.SecretSyncActive {
		t.Fatalf("create = %+v, %v", a, err)
	}
	if _, err := store.CreateSecretSync(ctx, newSync(), 1); !errors.Is(err, state.ErrSecretSyncLimit) {
		t.Fatalf("create over the limit = %v", err)
	}
	if _, err := store.CreateSecretSync(ctx, newSync(), 0); !errors.Is(err, state.ErrSecretSyncLimit) {
		t.Fatalf("create on a plan without syncs = %v, want the limit error", err)
	}
	bad := newSync()
	bad.ProjectEnvironmentID = f.app.ID // two targets
	if _, err := store.CreateSecretSync(ctx, bad, 2); err == nil {
		t.Fatal("a sync with two targets was created")
	}
	if got, err := store.GetSecretSync(ctx, f.account.ID, a.ID); err != nil || string(got.TokenSealed) != "sealed" || got.Target() != "app:"+f.app.ID+":production" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := store.GetSecretSync(ctx, "00000000-0000-0000-0000-000000000000", a.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("get by another owner = %v", err)
	}

	// Whole seconds, so Postgres microseconds and MemStore nanoseconds agree.
	now := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	claimed, err := store.ClaimDueSecretSyncs(ctx, "runner-1", now, time.Minute, 10)
	if err != nil || len(claimed) != 1 || claimed[0].ID != a.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	if again, err := store.ClaimDueSecretSyncs(ctx, "runner-2", now, time.Minute, 10); err != nil || len(again) != 0 {
		t.Fatalf("second claim under a held lease = %+v, %v", again, err)
	}
	if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "runner-2", Status: state.SecretSyncActive, At: now, NextRunAt: now}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("record by a runner without the lease = %v", err)
	}
	fail := func(at time.Time) {
		t.Helper()
		if _, err := store.ClaimDueSecretSyncs(ctx, "runner-1", at, time.Minute, 10); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "runner-1", Status: state.SecretSyncFailing,
			ErrorCode: "provider_unavailable", ChangedKeys: []string{}, At: at, NextRunAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	// The first claim above still holds runner-1's lease; record it as a failure.
	if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "runner-1", Status: state.SecretSyncFailing,
		ErrorCode: "provider_unavailable", ChangedKeys: []string{}, At: now, NextRunAt: now}); err != nil {
		t.Fatal(err)
	}
	fail(now.Add(time.Minute))
	got, _ := store.GetSecretSync(ctx, f.account.ID, a.ID)
	if got.Status != state.SecretSyncFailing || !got.FailingSince.Equal(now) || got.LastErrorCode != "provider_unavailable" {
		t.Fatalf("after two failures = status %s since %v code %q", got.Status, got.FailingSince, got.LastErrorCode)
	}
	digest := strings.Repeat("a", 64)
	at := now.Add(2 * time.Minute)
	if _, err := store.ClaimDueSecretSyncs(ctx, "runner-1", at, time.Minute, 10); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "runner-1", Status: state.SecretSyncActive,
		AppliedDigest: digest, ChangedKeys: []string{"A"}, Succeeded: true, At: at, NextRunAt: at.Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	got, _ = store.GetSecretSync(ctx, f.account.ID, a.ID)
	if got.Status != state.SecretSyncActive || !got.FailingSince.IsZero() || got.AppliedDigest != digest || got.LastSuccessAt.IsZero() || !reflect.DeepEqual(got.LastChangedKeys, []string{"A"}) {
		t.Fatalf("after success = %+v", got)
	}
	if due, _ := store.ClaimDueSecretSyncs(ctx, "runner-1", at, time.Minute, 10); len(due) != 0 {
		t.Fatalf("a sync not yet due was claimed: %+v", due)
	}
	if err := store.MarkSecretSyncDue(ctx, f.account.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if due, _ := store.ClaimDueSecretSyncs(ctx, "runner-1", time.Now().UTC().Add(time.Second), time.Minute, 10); len(due) != 1 {
		t.Fatalf("a sync marked due was not claimed: %+v", due)
	}

	// Finish the scheduled run claimed above, then a run asked for by hand
	// leases the sync; a second lease is refused until it is recorded.
	if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "runner-1", Status: state.SecretSyncActive,
		ChangedKeys: []string{}, Succeeded: true, At: time.Now().UTC(), NextRunAt: time.Now().UTC().Add(5 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ClaimSecretSync(ctx, f.account.ID, a.ID, "api-1", time.Now().UTC(), time.Minute); err != nil {
		t.Fatalf("claim by hand = %v", err)
	}
	if _, err := store.ClaimSecretSync(ctx, f.account.ID, a.ID, "api-2", time.Now().UTC(), time.Minute); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("second claim by hand = %v, want conflict", err)
	}
	if _, err := store.ClaimSecretSync(ctx, "00000000-0000-0000-0000-000000000000", a.ID, "api-1", time.Now().UTC(), time.Minute); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("claim of another owner's sync = %v", err)
	}
	if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: a.ID, LeaseOwner: "api-1", Status: state.SecretSyncActive,
		ChangedKeys: []string{}, Succeeded: true, At: time.Now().UTC(), NextRunAt: time.Now().UTC().Add(5 * time.Minute)}); err != nil {
		t.Fatalf("record a hand run = %v", err)
	}

	b, err := store.CreateSecretSync(ctx, newSync(), 2)
	if err != nil {
		t.Fatal(err)
	}
	target := a.Target()
	if err := store.ClaimSecretSyncKeys(ctx, a.ID, target, []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if err := store.ClaimSecretSyncKeys(ctx, a.ID, target, []string{"A"}); err != nil {
		t.Fatalf("re-claiming an owned key = %v", err)
	}
	if err := store.ClaimSecretSyncKeys(ctx, b.ID, target, []string{"C", "B"}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("claiming another sync's key = %v", err)
	}
	if keys, _ := store.ListSecretSyncKeys(ctx, b.ID); len(keys) != 0 {
		t.Fatalf("a refused claim kept keys: %v", keys)
	}
	want := []state.SecretSyncKeyOwner{{Key: "A", SyncID: a.ID, Source: "doppler:shop/prd"}, {Key: "B", SyncID: a.ID, Source: "doppler:shop/prd"}}
	if owners, err := store.SecretSyncKeyOwners(ctx, target); err != nil || !reflect.DeepEqual(owners, want) {
		t.Fatalf("owners = %+v, %v", owners, err)
	}
	if err := store.ReleaseSecretSyncKeys(ctx, a.ID, []string{"B"}); err != nil {
		t.Fatal(err)
	}
	if keys, _ := store.ListSecretSyncKeys(ctx, a.ID); !reflect.DeepEqual(keys, []string{"A"}) {
		t.Fatalf("keys after release = %v", keys)
	}
	if err := store.DeleteSecretSync(ctx, f.account.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if owners, err := store.SecretSyncKeyOwners(ctx, target); err != nil || len(owners) != 0 {
		t.Fatalf("a deleted sync still owns keys: %+v, %v", owners, err)
	}
	if err := store.DeleteSecretSync(ctx, f.account.ID, a.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("delete twice = %v", err)
	}
	if list, _ := store.ListSecretSyncs(ctx, f.account.ID); len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("list = %+v", list)
	}
}

func TestMemSecretSyncWebhookSecret(t *testing.T) {
	testSecretSyncWebhookSecret(t, state.NewMemStore())
}

func TestPgSecretSyncWebhookSecret(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretSyncWebhookSecret(t, store)
}

// A sync's webhook secret is set by its owner only and read back by id
// alone, for the unauthenticated provider webhook.
func testSecretSyncWebhookSecret(t *testing.T, store secretSyncTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	sync, err := store.CreateSecretSync(ctx, state.SecretSync{AccountID: f.account.ID, Provider: state.SecretSyncProviderDoppler,
		SourceRef: "doppler:shop/prd", TargetKind: state.SecretSyncTargetApp, AppID: f.app.ID, Scope: "production",
		OnlyKeys: []string{}, TokenSealed: []byte("sealed"), IntervalSeconds: 300}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetSecretSyncByID(ctx, sync.ID); err != nil || got.AccountID != f.account.ID || len(got.WebhookSecretSealed) != 0 {
		t.Fatalf("by id before a secret = %+v, %v", got, err)
	}
	if err := store.SetSecretSyncWebhookSecret(ctx, "00000000-0000-0000-0000-000000000000", sync.ID, []byte("whsec")); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("set by another owner = %v", err)
	}
	if err := store.SetSecretSyncWebhookSecret(ctx, f.account.ID, sync.ID, nil); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("set empty = %v", err)
	}
	if err := store.SetSecretSyncWebhookSecret(ctx, f.account.ID, sync.ID, []byte("whsec")); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetSecretSyncByID(ctx, sync.ID); err != nil || string(got.WebhookSecretSealed) != "whsec" {
		t.Fatalf("by id = %+v, %v", got, err)
	}
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if _, err := store.GetSecretSyncByID(ctx, id); !errors.Is(err, state.ErrNotFound) {
			t.Fatalf("by unknown id %q = %v", id, err)
		}
	}
}
