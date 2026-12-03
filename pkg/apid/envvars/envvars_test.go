package envvars_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/state"
)

// kindStore holds one scope's plain and sealed keys.
type kindStore struct {
	plain   map[string]string
	sealed  map[string]*state.AppSecret
	count   int
	readErr error
}

func (f kindStore) GetAppSecretInScope(_ context.Context, _, _, _, key string) (*state.AppSecret, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	if s, ok := f.sealed[key]; ok {
		return s, nil
	}
	return nil, state.ErrNotFound
}

func (f kindStore) ListAppEnvInScope(context.Context, string, string, string) ([]state.AppEnv, error) {
	if f.readErr != nil {
		return nil, f.readErr
	}
	var out []state.AppEnv
	for k, v := range f.plain {
		out = append(out, state.AppEnv{Key: k, Value: v})
	}
	return out, nil
}

func (f kindStore) CountAppSecrets(context.Context, string, string) (int, error) { return f.count, nil }

// One kind per key (ADR-20261128195037 §1.3): writing the other kind is a
// 409 unless replace_kind; a sealed value a managed resource owns does not
// count as the other kind.
func TestKindCheck(t *testing.T) {
	store := kindStore{
		plain: map[string]string{"LOG_LEVEL": "info"},
		sealed: map[string]*state.AppSecret{
			"API_TOKEN":    {Key: "API_TOKEN"},
			"DATABASE_URL": {Key: "DATABASE_URL", ManagedPostgresBindingID: "pgb-1"},
		},
	}
	app := state.App{ID: "app", AccountID: "acct"}
	tests := []struct {
		name         string
		store        kindStore
		key          string
		plain        bool
		replaceKind  bool
		wantReplace  bool
		wantStatus   int
		wantConflict bool
	}{
		{name: "new plain key", store: store, key: "REGION", plain: true},
		{name: "plain over sealed refused", store: store, key: "API_TOKEN", plain: true, wantConflict: true},
		{name: "plain over sealed replaces", store: store, key: "API_TOKEN", plain: true, replaceKind: true, wantReplace: true},
		{name: "plain over managed sealed", store: store, key: "DATABASE_URL", plain: true},
		{name: "sealed over plain refused", store: store, key: "LOG_LEVEL", wantConflict: true},
		{name: "sealed over plain replaces", store: store, key: "LOG_LEVEL", replaceKind: true, wantReplace: true},
		{name: "read failure", store: kindStore{readErr: errors.New("down")}, key: "X", plain: true, wantStatus: http.StatusServiceUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			replace, prob := envvars.KindCheck(t.Context(), tt.store, app, "staging", tt.key, tt.plain, tt.replaceKind)
			switch {
			case tt.wantConflict:
				if prob == nil || prob.Status != http.StatusConflict {
					t.Fatalf("problem = %+v, want 409", prob)
				}
			case tt.wantStatus != 0:
				if prob == nil || prob.Status != tt.wantStatus {
					t.Fatalf("problem = %+v, want %d", prob, tt.wantStatus)
				}
			case prob != nil:
				t.Fatalf("unexpected problem %+v", prob)
			}
			if replace != tt.wantReplace {
				t.Fatalf("replace = %v, want %v", replace, tt.wantReplace)
			}
		})
	}
	if prob := envvars.BatchKindCheck(t.Context(), store, app, "staging", api.EnvBatchRequest{Values: map[string]string{"REGION": "us", "API_TOKEN": "x"}}); prob == nil || prob.Status != http.StatusConflict {
		t.Fatalf("batch over a sealed key = %+v, want 409", prob)
	}
}

func TestRestoreSecretQuota(t *testing.T) {
	acct := state.Account{ID: "acct", Plan: api.PlanFree}
	max := api.MustLimitsFor(api.PlanFree).SecretCountMax
	restore := state.ConfigRestore{Secrets: []state.ConfigGuardSecret{{Key: "A", Existed: true}, {Key: "B", Existed: true}}}
	if prob := envvars.RestoreSecretQuota(t.Context(), kindStore{count: max - 2}, acct, state.App{ID: "app"}, restore, nil); prob != nil {
		t.Fatalf("within quota: %+v", prob)
	}
	if prob := envvars.RestoreSecretQuota(t.Context(), kindStore{count: max - 1}, acct, state.App{ID: "app"}, restore, nil); prob == nil {
		t.Fatal("restore past the plan's secret count accepted")
	}
	// Restoring keys that exist now adds nothing.
	current := map[string]state.ConfigSecretFingerprint{"A": {}, "B": {}}
	if prob := envvars.RestoreSecretQuota(t.Context(), kindStore{count: max}, acct, state.App{ID: "app"}, restore, current); prob != nil {
		t.Fatalf("restore of existing keys: %+v", prob)
	}
}

func TestSealedKeyCaseProblem(t *testing.T) {
	exists := func(found bool) func(context.Context) (bool, error) {
		return func(context.Context) (bool, error) { return found, nil }
	}
	tests := []struct {
		name    string
		enabled bool
		exists  bool
		key     string
		refused bool
	}{
		{name: "upper case", key: "API_TOKEN"},
		{name: "new lower case refused", key: "apiToken", refused: true},
		{name: "existing lower case", key: "apiToken", exists: true},
		{name: "flag on", key: "apiToken", enabled: true},
	}
	for _, tt := range tests {
		if prob := envvars.SealedKeyCaseProblem(t.Context(), tt.enabled, exists(tt.exists), tt.key); (prob != nil) != tt.refused {
			t.Fatalf("%s: problem = %+v, refused want %v", tt.name, prob, tt.refused)
		}
	}
}

func TestResponseLayersSealedOverPlain(t *testing.T) {
	resp := envvars.Response("api", "staging", map[string]string{"A": "plain", "B": "plain"}, map[string]string{"B": "sealed", "C": "sealed"})
	if resp.Variables["A"] != "plain" || resp.Variables["B"] != "sealed" || resp.Variables["C"] != "sealed" {
		t.Fatalf("variables = %v", resp.Variables)
	}
	if len(resp.SealedKeys) != 2 || resp.SealedKeys[0] != "B" || resp.SealedKeys[1] != "C" {
		t.Fatalf("sealed keys = %v", resp.SealedKeys)
	}
}

func TestPersonalKey(t *testing.T) {
	admin := []string{api.ScopeAdmin}
	tests := []struct {
		name string
		key  state.APIKey
		want bool
	}{
		{name: "full access", key: state.APIKey{Scopes: admin}, want: true},
		{name: "app key", key: state.APIKey{Scopes: admin, AppID: "app"}},
		{name: "project limited", key: state.APIKey{Scopes: admin, ProjectLimited: true}},
		{name: "tenant key", key: state.APIKey{Scopes: admin, PlatformTenantID: "t"}},
		{name: "hosting site key", key: state.APIKey{Scopes: admin, HostingSiteID: "h"}},
		{name: "read only", key: state.APIKey{Scopes: []string{api.ScopeAppsRead}}},
	}
	for _, tt := range tests {
		if got := envvars.PersonalKey(&tt.key); got != tt.want {
			t.Fatalf("%s: PersonalKey = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestOpenProblem(t *testing.T) {
	if p := envvars.OpenProblem("staging", status.Error(codes.PermissionDenied, "no")); p.Status != http.StatusForbidden {
		t.Fatalf("permission denied = %+v", p)
	}
	if p := envvars.OpenProblem("staging", status.Error(codes.ResourceExhausted, "slow down")); p.Status != http.StatusTooManyRequests {
		t.Fatalf("resource exhausted = %+v", p)
	}
	if p := envvars.OpenProblem("staging", errors.New("dial")); p.Status != http.StatusServiceUnavailable {
		t.Fatalf("other = %+v", p)
	}
}

// sweepStore answers SweepSecretVersions from a queue of batch sizes.
type sweepStore struct {
	batches []int64
	calls   int
	before  time.Time
	err     error
}

func (f *sweepStore) ListAppSecretVersions(context.Context, string, string, string, string) ([]state.SecretVersion, error) {
	return nil, nil
}

func (f *sweepStore) PurgeAppSecretVersions(context.Context, string, string, string, string) (int64, error) {
	return 0, nil
}

func (f *sweepStore) SweepSecretVersions(_ context.Context, before time.Time) (int64, error) {
	f.calls++
	f.before = before
	if f.err != nil {
		return 0, f.err
	}
	n := f.batches[0]
	f.batches = f.batches[1:]
	return n, nil
}

func TestSweepBatchesUntilShort(t *testing.T) {
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	store := &sweepStore{batches: []int64{1000, 1500, 12}}
	envvars.Sweep(t.Context(), store, now, func(string, ...any) { t.Fatal("unexpected warning") })
	if store.calls != 3 || !store.before.Equal(now.Add(-state.SecretVersionRetention)) {
		t.Fatalf("calls %d before %v", store.calls, store.before)
	}
	warned := 0
	envvars.Sweep(t.Context(), &sweepStore{err: errors.New("down")}, now, func(string, ...any) { warned++ })
	if warned != 1 {
		t.Fatalf("warned %d times, want 1", warned)
	}
}
