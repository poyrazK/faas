// adr: 20261218082208
package secretsync_test

import (
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/secretimport"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/state"
)

// fakeHost keeps the target scope's secrets in a map and reads the source
// from source/fetchErr. The store is a real MemStore held in a field.
type fakeHost struct {
	mem      *state.MemStore
	secrets  map[string]string // the app's default scope
	source   []secretimport.Pair
	fetchErr error
	applied  []secretsync.AppChange
	applyErr error
	restarts int
	audits   []string
	fetches  int
	// shared is a secret group target's keys; sharedMax its key limit.
	shared         map[string]string
	sharedMax      int
	sharedRestarts int
	// onRead runs when a request reads the source; scope is the answer for a
	// request that names none.
	onRead func()
	scope  string
	// scopeErr fails the scope lookup of a request that names none.
	scopeErr func(context.Context) *api.Problem
}

func (h *fakeHost) Store() secretsync.Store { return h.mem }
func (h *fakeHost) Log() *slog.Logger       { return slog.New(slog.NewTextHandler(io.Discard, nil)) }
func (h *fakeHost) Audit(_ context.Context, kind string, _ *string, _ map[string]any) {
	h.audits = append(h.audits, kind)
}
func (h *fakeHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	app, err := h.mem.AppBySlug(r.Context(), slug)
	if err != nil || app.AccountID != acct.ID {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found", "no such app"))
		return app, false
	}
	return app, true
}
func (h *fakeHost) AppScope(ctx context.Context, _ state.App, scope string) (string, *api.Problem) {
	if h.scopeErr != nil {
		if prob := h.scopeErr(ctx); prob != nil {
			return "", prob
		}
	}
	if scope == "" {
		return cmp.Or(h.scope, "default"), nil
	}
	return scope, nil
}
func (h *fakeHost) ConfigProblem(context.Context, state.App, string) *api.Problem { return nil }
func (h *fakeHost) SealToken(ownerID, token string) ([]byte, error) {
	return []byte(ownerID + "|" + token), nil
}
func (h *fakeHost) SealWebhookSecret(ownerID, secret string) ([]byte, error) {
	return []byte("wh|" + ownerID + "|" + secret), nil
}
func (h *fakeHost) OpenWebhookSecret(ownerID string, sealed []byte) (string, error) {
	kind, rest, _ := strings.Cut(string(sealed), "|")
	owner, secret, ok := strings.Cut(rest, "|")
	if kind != "wh" || !ok || owner != ownerID {
		return "", errors.New("webhook secret unavailable")
	}
	return secret, nil
}
func (h *fakeHost) WebhookURL(syncID string) string {
	return "https://api.example.test/v1/secret-syncs/" + syncID + "/webhook"
}
func (h *fakeHost) OpenToken(ownerID string, sealed []byte) (string, error) {
	owner, token, ok := cut(string(sealed))
	if !ok || owner != ownerID {
		return "", errors.New("token unavailable")
	}
	return token, nil
}
func (h *fakeHost) Fetch(_ context.Context, _, _, token string) ([]secretimport.Pair, error) {
	if h.onRead != nil {
		h.onRead()
	}
	h.fetches++
	if token != "dp.st.good" && token != "ops_good" {
		return nil, &core.FetchError{Code: core.CodeProviderAuthFailed, Err: errors.New("refused")}
	}
	return slices.Clone(h.source), h.fetchErr
}
func (h *fakeHost) DigestKey() []byte                  { return []byte("digest-key") }
func (h *fakeHost) Fingerprint(_, value string) string { return "fp:" + value }
func (h *fakeHost) AppSecrets(context.Context, state.App, string) ([]secretsync.AppSecret, error) {
	out := []secretsync.AppSecret{}
	for _, k := range slices.Sorted(maps.Keys(h.secrets)) {
		out = append(out, secretsync.AppSecret{Key: k, Fingerprint: "fp:" + h.secrets[k]})
	}
	return out, nil
}
func (h *fakeHost) CountAppSecrets(context.Context, state.App) (int, error) {
	return len(h.secrets), nil
}
func (h *fakeHost) ApplyApp(_ context.Context, c secretsync.AppChange) error {
	if h.applyErr != nil {
		return h.applyErr
	}
	h.applied = append(h.applied, c)
	for _, p := range c.Writes {
		h.secrets[p.Key] = p.Value
	}
	for _, k := range c.Removes {
		delete(h.secrets, k)
	}
	return nil
}
func (h *fakeHost) RestartApp(context.Context, state.Account, state.App, string) error {
	h.restarts++
	return nil
}
func (h *fakeHost) Interval() time.Duration { return 5 * time.Minute }
func (h *fakeHost) ResolveShared(w http.ResponseWriter, _ *http.Request, acct state.Account, target api.SecretSyncTarget) (state.SecretSync, bool) {
	if target.Kind != api.SecretSyncTargetSecretGroup || target.Group != "payments" {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Secret group not found", "no such group"))
		return state.SecretSync{}, false
	}
	return state.SecretSync{AccountID: acct.ID, TargetKind: state.SecretSyncTargetSecretGroup, SecretGroupID: fakeGroupID}, true
}
func (h *fakeHost) SharedSecrets(context.Context, state.Account, state.SecretSync) (secretsync.SharedSecrets, error) {
	out := secretsync.SharedSecrets{Max: h.sharedMax, Label: "group payments"}
	for _, k := range slices.Sorted(maps.Keys(h.shared)) {
		out.Secrets = append(out.Secrets, secretsync.AppSecret{Key: k, Fingerprint: "fp:" + h.shared[k]})
	}
	return out, nil
}
func (h *fakeHost) ApplyShared(_ context.Context, c secretsync.SharedChange) error {
	for _, p := range c.Writes {
		h.shared[p.Key] = p.Value
	}
	for _, k := range c.Removes {
		delete(h.shared, k)
	}
	return nil
}
func (h *fakeHost) RestartShared(context.Context, state.Account, state.SecretSync) error {
	h.sharedRestarts++
	return nil
}
func (h *fakeHost) SharedLabel(context.Context, state.SecretSync) api.SecretSyncTarget {
	return api.SecretSyncTarget{Kind: api.SecretSyncTargetSecretGroup, Group: "payments"}
}

const fakeGroupID = "00000000-0000-4000-8000-00000000a001"

func cut(s string) (string, string, bool) {
	for i := range s {
		if s[i] == '|' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

func pairs(kv ...string) []secretimport.Pair {
	out := []secretimport.Pair{}
	for i := 0; i < len(kv); i += 2 {
		out = append(out, secretimport.Pair{Key: kv[i], Value: kv[i+1]})
	}
	return out
}

type fixture struct {
	host    *fakeHost
	runner  secretsync.Runner
	account state.Account
	app     state.App
	now     time.Time
}

func newFixture(t *testing.T, plan api.Plan) *fixture {
	t.Helper()
	ctx := t.Context()
	mem := state.NewMemStore()
	account, err := mem.CreateAccount(ctx, "sync-owner@example.com", plan)
	if err != nil {
		t.Fatal(err)
	}
	app, err := mem.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "shop", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{host: &fakeHost{mem: mem, secrets: map[string]string{}}, account: account, app: app,
		now: time.Now().UTC().Truncate(time.Second)}
	f.runner = secretsync.Runner{Host: f.host, Owner: "test-runner", Now: func() time.Time { return f.now }}
	return f
}

// create saves a sync over the app's default scope, as the API does after
// its preview.
func (f *fixture) create(t *testing.T, restart bool) state.SecretSync {
	t.Helper()
	sync, err := f.host.mem.CreateSecretSync(t.Context(), state.SecretSync{AccountID: f.account.ID, Provider: state.SecretSyncProviderDoppler,
		SourceRef: "doppler:shop/prd", TargetKind: state.SecretSyncTargetApp, AppID: f.app.ID, Scope: "default",
		OnlyKeys: []string{}, TokenSealed: []byte(f.account.ID + "|dp.st.good"), IntervalSeconds: 300, RestartOnChange: restart}, 10)
	if err != nil {
		t.Fatal(err)
	}
	return sync
}

// tick advances the clock past the next run and runs due syncs.
func (f *fixture) tick(t *testing.T) {
	t.Helper()
	f.now = f.now.Add(2 * time.Hour)
	if _, err := f.runner.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) get(t *testing.T, id string) state.SecretSync {
	t.Helper()
	sync, err := f.host.mem.GetSecretSync(t.Context(), f.account.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return sync
}

func (f *fixture) owned(t *testing.T, id string) []string {
	t.Helper()
	keys, err := f.host.mem.ListSecretSyncKeys(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// TestRunnerMirrorsTheSource: new keys are created and owned, changed ones
// updated, removed ones revoked; a key the sync did not create is never
// touched; an unchanged source writes nothing.
func TestRunnerMirrorsTheSource(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	f.host.secrets["HAND_SET"] = "mine"
	sync := f.create(t, true)

	f.host.source = pairs("A", "1", "B", "2", "C", "3", "HAND_SET", "theirs")
	f.tick(t)
	want := map[string]string{"A": "1", "B": "2", "C": "3", "HAND_SET": "mine"}
	if !reflect.DeepEqual(f.host.secrets, want) || !reflect.DeepEqual(f.owned(t, sync.ID), []string{"A", "B", "C"}) {
		t.Fatalf("first run: secrets %v owned %v", f.host.secrets, f.owned(t, sync.ID))
	}
	got := f.get(t, sync.ID)
	if got.Status != state.SecretSyncActive || got.AppliedDigest == "" || !reflect.DeepEqual(got.LastChangedKeys, []string{"A", "B", "C"}) || f.host.restarts != 1 {
		t.Fatalf("after first run: %+v restarts %d", got, f.host.restarts)
	}
	if f.host.applied[0].Actor != "sync:"+sync.ID {
		t.Fatalf("actor = %q", f.host.applied[0].Actor)
	}

	f.host.source = pairs("A", "1", "B", "two", "HAND_SET", "theirs")
	f.tick(t)
	want = map[string]string{"A": "1", "B": "two", "HAND_SET": "mine"}
	if !reflect.DeepEqual(f.host.secrets, want) || !reflect.DeepEqual(f.owned(t, sync.ID), []string{"A", "B"}) {
		t.Fatalf("second run: secrets %v owned %v", f.host.secrets, f.owned(t, sync.ID))
	}
	if got := f.get(t, sync.ID); !reflect.DeepEqual(got.LastChangedKeys, []string{"B", "C"}) {
		t.Fatalf("changed keys = %v", got.LastChangedKeys)
	}

	applied := len(f.host.applied)
	f.tick(t)
	if len(f.host.applied) != applied || f.host.restarts != 2 {
		t.Fatalf("an unchanged source wrote: %d applies, %d restarts", len(f.host.applied)-applied, f.host.restarts)
	}
	if got := f.get(t, sync.ID); got.Status != state.SecretSyncActive || len(got.LastChangedKeys) != 0 {
		t.Fatalf("after unchanged run: %+v", got)
	}
}

// TestRunnerPausesALargeRemovalUntilConfirmed: a run that would remove every
// owned key is held; confirm_removals applies it once.
func TestRunnerPausesALargeRemovalUntilConfirmed(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	sync := f.create(t, false)
	f.host.source = pairs("A", "1", "B", "2")
	f.tick(t)

	f.host.source = pairs("Z", "26")
	f.tick(t)
	got := f.get(t, sync.ID)
	if got.Status != state.SecretSyncPausedLargeRemoval || f.host.secrets["A"] != "1" || f.host.secrets["Z"] != "" {
		t.Fatalf("paused run wrote: status %s secrets %v", got.Status, f.host.secrets)
	}

	leased, err := f.host.mem.ClaimSecretSync(t.Context(), f.account.ID, sync.ID, f.runner.Owner, f.now, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	out := f.runner.Run(t.Context(), leased, secretsync.RunOptions{ConfirmRemovals: true})
	if out.Status != state.SecretSyncActive || !reflect.DeepEqual(f.host.secrets, map[string]string{"Z": "26"}) {
		t.Fatalf("confirmed run: %+v secrets %v", out, f.host.secrets)
	}
	if !slices.Contains(f.host.audits, "secret.sync.paused") {
		t.Fatalf("audits = %v", f.host.audits)
	}
}

// TestRunnerFailureKeepsTheTarget: a failed read writes nothing, backs off,
// and a token refused for over an hour disables the sync until set again.
func TestRunnerFailureKeepsTheTarget(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	sync := f.create(t, false)
	f.host.source = pairs("A", "1")
	f.tick(t)

	f.host.fetchErr = &core.FetchError{Code: core.CodeProviderUnavailable, Err: errors.New("down")}
	f.tick(t)
	got := f.get(t, sync.ID)
	if got.Status != state.SecretSyncFailing || got.LastErrorCode != core.CodeProviderUnavailable || f.host.secrets["A"] != "1" {
		t.Fatalf("failed run: %+v secrets %v", got, f.host.secrets)
	}
	if wait := got.NextRunAt.Sub(f.now); wait < 5*time.Minute || wait > time.Hour {
		t.Fatalf("backoff = %v", wait)
	}

	// A revoked token: failing for over an hour disables the sync.
	f.host.fetchErr = nil
	if err := f.host.mem.SetSecretSyncToken(t.Context(), f.account.ID, sync.ID, []byte(f.account.ID+"|dp.st.revoked")); err != nil {
		t.Fatal(err)
	}
	f.tick(t)
	if got := f.get(t, sync.ID); got.Status != state.SecretSyncDisabled || got.LastErrorCode != core.CodeProviderAuthFailed {
		t.Fatalf("after an hour of refused token: %+v", got)
	}
	fetches := f.host.fetches
	f.tick(t)
	if f.host.fetches != fetches {
		t.Fatal("a disabled sync was read again")
	}
	failures := 0
	for _, a := range f.host.audits {
		if a == "secret.sync.failed" {
			failures++
		}
	}
	if failures != 2 { // unavailable, then disabled
		t.Fatalf("failed audits = %d (%v); want one per change of state", failures, f.host.audits)
	}
}

// TestRunnerRefusesARunOverTheSecretLimit: creates that would put the app
// over SecretCountMax fail the run with target_limit and write nothing.
func TestRunnerRefusesARunOverTheSecretLimit(t *testing.T) {
	f := newFixture(t, api.PlanHobby)
	sync := f.create(t, false)
	limit := api.MustLimitsFor(api.PlanHobby).SecretCountMax
	var kv []string
	for i := 0; i <= limit; i++ {
		kv = append(kv, "K"+string(rune('A'+i/26))+string(rune('A'+i%26)), "v")
	}
	f.host.source = pairs(kv...)
	f.tick(t)
	if got := f.get(t, sync.ID); got.Status != state.SecretSyncFailing || got.LastErrorCode != core.CodeTargetLimit || len(f.host.secrets) != 0 {
		t.Fatalf("over the limit: %+v, %d secrets", got, len(f.host.secrets))
	}
}

// TestRunnerReleasesUnwrittenKeysWhenApplyFails: keys claimed for creates
// are released when the write fails, and the digest is not recorded, so the
// next run retries in full.
func TestRunnerReleasesUnwrittenKeysWhenApplyFails(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	sync := f.create(t, false)
	f.host.source = pairs("A", "1")
	f.host.applyErr = errors.New("seal unavailable")
	f.tick(t)
	got := f.get(t, sync.ID)
	if got.Status != state.SecretSyncFailing || got.AppliedDigest != "" || len(f.owned(t, sync.ID)) != 0 {
		t.Fatalf("failed apply: %+v owned %v", got, f.owned(t, sync.ID))
	}
	f.host.applyErr = nil
	f.tick(t)
	if f.host.secrets["A"] != "1" || !reflect.DeepEqual(f.owned(t, sync.ID), []string{"A"}) {
		t.Fatalf("retry: %v owned %v", f.host.secrets, f.owned(t, sync.ID))
	}
}

// TestRunnerAdoptsOnlyWhenAsked: an existing key is skipped and named unless
// the first run adopts it.
func TestRunnerAdoptsOnlyWhenAsked(t *testing.T) {
	for _, adopt := range []bool{false, true} {
		f := newFixture(t, api.PlanPro)
		f.host.secrets["A"] = "old"
		sync := f.create(t, false)
		f.host.source = pairs("A", "new")
		leased, err := f.host.mem.ClaimSecretSync(t.Context(), f.account.ID, sync.ID, f.runner.Owner, f.now, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		out := f.runner.Run(t.Context(), leased, secretsync.RunOptions{Adopt: adopt})
		owned := f.owned(t, sync.ID)
		sort.Strings(owned)
		if adopt && (f.host.secrets["A"] != "new" || !reflect.DeepEqual(owned, []string{"A"})) {
			t.Fatalf("adopt: %v owned %v", f.host.secrets, owned)
		}
		if !adopt && (f.host.secrets["A"] != "old" || len(owned) != 0 || !reflect.DeepEqual(out.Plan.SkippedExisting, []string{"A"})) {
			t.Fatalf("no adopt: %v owned %v plan %+v", f.host.secrets, owned, out.Plan)
		}
	}
}

// A synced key changed in Gregale out of band (an env rollback restores an
// old value) is put back on the next run even though the source did not
// change: the digest covers the target's owned values, not just the source.
func TestRunnerRestoresAnOwnedKeyChangedInTheTarget(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	sync := f.create(t, false)
	f.host.source = pairs("A", "1", "B", "2")
	f.tick(t)
	applied := len(f.host.applied)

	f.tick(t)
	if len(f.host.applied) != applied {
		t.Fatal("an unchanged source and target wrote")
	}

	f.host.secrets["A"] = "rolled-back"
	delete(f.host.secrets, "B")
	f.tick(t)
	want := map[string]string{"A": "1", "B": "2"}
	if !reflect.DeepEqual(f.host.secrets, want) || len(f.host.applied) != applied+1 {
		t.Fatalf("after out-of-band change: secrets %v, %d applies", f.host.secrets, len(f.host.applied)-applied)
	}
	if got := f.get(t, sync.ID); !reflect.DeepEqual(got.LastChangedKeys, []string{"A", "B"}) {
		t.Fatalf("changed keys = %v", got.LastChangedKeys)
	}
}

// TestRunnerSyncsASecretGroup: a group target is written, limited and
// restarted through the shared Host calls, never the app ones; keys it did
// not create stay.
func TestRunnerSyncsASecretGroup(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	f.host.shared, f.host.sharedMax = map[string]string{"HAND": "mine"}, 4
	sync, err := f.host.mem.CreateSecretSync(t.Context(), state.SecretSync{AccountID: f.account.ID, Provider: state.SecretSyncProviderDoppler,
		SourceRef: "doppler:shop/prd", TargetKind: state.SecretSyncTargetSecretGroup, SecretGroupID: fakeGroupID,
		OnlyKeys: []string{}, TokenSealed: []byte(f.account.ID + "|dp.st.good"), IntervalSeconds: 300, RestartOnChange: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	f.host.source = pairs("A", "1", "B", "2", "HAND", "theirs")
	f.tick(t)
	if want := map[string]string{"A": "1", "B": "2", "HAND": "mine"}; !reflect.DeepEqual(f.host.shared, want) || f.host.sharedRestarts != 1 {
		t.Fatalf("first run: shared %v restarts %d", f.host.shared, f.host.sharedRestarts)
	}
	if len(f.host.applied) != 0 || f.host.restarts != 0 || len(f.host.secrets) != 0 {
		t.Fatalf("a group run touched the app: %d applies, %d restarts", len(f.host.applied), f.host.restarts)
	}

	f.host.source = pairs("A", "1", "B", "2", "C", "3", "D", "4")
	f.tick(t)
	if got := f.get(t, sync.ID); got.LastErrorCode != core.CodeTargetLimit {
		t.Fatalf("over the group limit: %+v", got)
	}
	if want := map[string]string{"A": "1", "B": "2", "HAND": "mine"}; !reflect.DeepEqual(f.host.shared, want) {
		t.Fatalf("a refused run wrote: %v", f.host.shared)
	}

	f.host.source = pairs("A", "one")
	f.tick(t)
	if want := map[string]string{"A": "one", "HAND": "mine"}; !reflect.DeepEqual(f.host.shared, want) || !reflect.DeepEqual(f.owned(t, sync.ID), []string{"A"}) {
		t.Fatalf("third run: shared %v owned %v", f.host.shared, f.owned(t, sync.ID))
	}
}

// adr: 20261223170000 — a release start moves a sync without a running lease,
// so a tick leases each sync only for its own run.
func TestTickLeasesOneSyncAtATime(t *testing.T) {
	f := newFixture(t, api.PlanPro)
	f.create(t, false)
	f.create(t, false)
	most := 0
	f.host.onRead = func() {
		// Whoever could still claim a due sync sees the one that waits.
		due, err := f.host.mem.ClaimDueSecretSyncs(t.Context(), "probe", f.now, time.Nanosecond, 10)
		if err != nil {
			t.Error(err)
		}
		most = max(most, len(due))
	}
	f.tick(t)
	if f.host.fetches == 0 || most != 1 {
		t.Fatalf("%d reads; %d syncs were free during the first run, want 1", f.host.fetches, most)
	}
}
