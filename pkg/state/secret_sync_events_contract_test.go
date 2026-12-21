// adr: 20261218082208
package state_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMemSecretSyncEvents(t *testing.T) { testSecretSyncEvents(t, state.NewMemStore()) }

func TestPgSecretSyncEvents(t *testing.T) {
	store, _, _ := pgWithPool(t)
	testSecretSyncEvents(t, store)
}

// A recorded run publishes gregale.secrets in its transaction: applied when
// it changed keys, failed when the sync starts failing or the code changes;
// a retry that fails the same way, or an unchanged run, publishes nothing.
func testSecretSyncEvents(t *testing.T, store secretSyncTestStore) {
	f := seedRuntimeAppEnv(t, store)
	ctx := t.Context()
	subs, ok := any(store).(state.EventSubscriptionStore)
	if !ok {
		t.Skip("store keeps no event subscriptions")
	}
	if _, _, err := subs.UpsertEventSubscription(ctx, f.account.ID, f.app.ID, api.SecretEventSource, "secret.*", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	sync, err := store.CreateSecretSync(ctx, state.SecretSync{AccountID: f.account.ID, Provider: state.SecretSyncProviderDoppler,
		SourceRef: "doppler:shop/prd", TargetKind: state.SecretSyncTargetApp, AppID: f.app.ID, Scope: "production",
		OnlyKeys: []string{}, TokenSealed: []byte("sealed"), IntervalSeconds: 300}, 5)
	if err != nil {
		t.Fatal(err)
	}
	record := func(status, code string, changed []string) {
		t.Helper()
		now := time.Now().UTC()
		if _, err := store.ClaimSecretSync(ctx, f.account.ID, sync.ID, "api-1", now, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordSecretSyncRun(ctx, state.SecretSyncRun{SyncID: sync.ID, LeaseOwner: "api-1", Status: status,
			ErrorCode: code, ChangedKeys: changed, Succeeded: code == "", At: now, NextRunAt: now.Add(5 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	record(state.SecretSyncActive, "", []string{"A", "B"})
	record(state.SecretSyncActive, "", []string{})
	record(state.SecretSyncFailing, "provider_unavailable", []string{})
	record(state.SecretSyncFailing, "provider_unavailable", []string{})
	record(state.SecretSyncDisabled, "provider_auth_failed", []string{})

	got := takeSecretSyncEvents(t, store)
	want := []api.SecretSyncPlatformEvent{
		{SyncID: sync.ID, Source: "doppler:shop/prd", AppID: f.app.ID, Environment: "production", Status: "active", ChangedKeys: []string{"A", "B"}},
		{SyncID: sync.ID, Source: "doppler:shop/prd", AppID: f.app.ID, Environment: "production", Status: "failing", ErrorCode: "provider_unavailable"},
		{SyncID: sync.ID, Source: "doppler:shop/prd", AppID: f.app.ID, Environment: "production", Status: "disabled", ErrorCode: "provider_auth_failed"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events:\n%+v\nwant:\n%+v", got, want)
	}
}

// takeSecretSyncEvents claims every due published gregale.secrets event, in
// publication order.
func takeSecretSyncEvents(t *testing.T, store any) []api.SecretSyncPlatformEvent {
	t.Helper()
	works, ok := store.(state.PublishedEventWorkStore)
	if !ok {
		t.Fatal("store keeps no published events")
	}
	type stamped struct {
		at   time.Time
		data api.SecretSyncPlatformEvent
	}
	var all []stamped
	for {
		work, err := works.ClaimDuePublishedEvent(t.Context(), time.Now().Add(24*time.Hour))
		if errors.Is(err, state.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var envelope eventcontract.Envelope
		if err := json.Unmarshal(work.Payload, &envelope); err != nil {
			t.Fatal(err)
		}
		if err := works.FinishPublishedEvent(t.Context(), work.ID, work.ClaimToken, nil); err != nil {
			t.Fatal(err)
		}
		if envelope.Source != api.SecretEventSource {
			continue
		}
		var data api.SecretSyncPlatformEvent
		if err := json.Unmarshal(envelope.Data, &data); err != nil {
			t.Fatal(err)
		}
		wantType := api.SecretEventSyncFailed
		if data.ErrorCode == "" {
			wantType = api.SecretEventSyncApplied
		}
		if envelope.Type != wantType {
			t.Fatalf("event type %q for %+v", envelope.Type, data)
		}
		all = append(all, stamped{envelope.Time, data})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
	out := []api.SecretSyncPlatformEvent{}
	for _, e := range all {
		out = append(out, e.data)
	}
	return out
}
