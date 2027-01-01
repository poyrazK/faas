package managedpostgres

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

// mixedCapsRegistry resolves one backend that takes storage limits and
// restore windows (Neon) and one that takes neither (native, ADR-1027).
func mixedCapsRegistry(t *testing.T, limited Provider) *Registry {
	t.Helper()
	backend := func(id, driver string) BackendConfig {
		return BackendConfig{ID: id, Driver: driver, Region: "us-east-1", Namespace: "account-" + id,
			Settings: map[string]string{"endpoint": "https://" + id + ".example.test"}, SecretEnv: map[string]string{"api-key": "TEST_DATABASE_API_KEY"}}
	}
	registry, err := NewRegistry(Config{
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "limited"}, MaxDatabasesPerAccount: 5,
		Backends: []BackendConfig{backend("limited", "limited"), backend("native", "native")},
	}, func(string) string { return "secret" }, map[string]Factory{
		"limited": func(BackendConfig, func(string) string) (Provider, error) { return limited, nil },
		"native": func(BackendConfig, func(string) string) (Provider, error) {
			return &fakeProvider{capabilities: testCapabilities()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func mixedCapsDatabase(t *testing.T, registry *Registry, backendID, id, subject string) Database {
	t.Helper()
	for _, backend := range registry.backends {
		if backend.ID == backendID {
			return Database{ID: id, AccountID: subject, BackendID: backend.ID, BackendFingerprint: backend.Fingerprint,
				ProviderResourceID: id, State: StateReady, Spec: testSpec()}
		}
	}
	t.Fatalf("no backend %q", backendID)
	return Database{}
}

// One database on a provider without a storage limit used to skip its whole
// subject, which lifted the pool from every other database it had.
func TestStoragePoolCountsDatabasesWithoutAProviderLimit(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		pool, native         int64
		limited              bool
		want                 int64
		unsupported, blocked int
	}{
		{name: "the native volume leaves less to grow by", pool: 1024 * mib, native: 300 * mib, limited: true, want: 724 * mib},
		{name: "native volumes filling the pool stop growth, not reads", pool: 1024 * mib, native: 1024 * mib, limited: true, want: 100 * mib, blocked: 1},
		{name: "only native databases: nothing to limit", pool: 1024 * mib, native: 2048 * mib, unsupported: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &storageCapTestProvider{
				capTestProvider: &capTestProvider{fakeProvider: &fakeProvider{capabilities: testCapabilities()}},
				storage:         map[string]StorageCapObservation{"neon": {Scope: "p", SizeBytes: 100 * mib, LimitBytes: 1024 * mib}},
				storageSet:      map[string]int64{},
			}
			registry := mixedCapsRegistry(t, provider)
			native := mixedCapsDatabase(t, registry, "native", "native", "acct")
			native.Spec.StorageLimitBytes = tc.native
			databases := []Database{native}
			if tc.limited {
				neon := mixedCapsDatabase(t, registry, "limited", "neon", "acct")
				neon.Spec.StorageLimitBytes = 1024 * mib
				databases = append(databases, neon)
			}
			enforcer := &CapEnforcer{registry: registry, storageMode: CapEnforcementOn, logger: slog.New(slog.DiscardHandler)}
			var summary CapSweepSummary
			if err := enforcer.enforceStoragePool(context.Background(), "acct", databases, CapLimits{StoragePool: tc.pool}, &summary); err != nil {
				t.Fatal(err)
			}
			if got := provider.storageSet["neon"]; got != tc.want {
				t.Errorf("limit = %d MiB, want %d MiB", got/mib, tc.want/mib)
			}
			if summary.StorageUnsupported != tc.unsupported || summary.StorageBlockedAccounts != tc.blocked {
				t.Errorf("summary %+v", summary)
			}
		})
	}
}

// The restore history limit had the same early return.
func TestHistoryLimitReachesDatabasesBesideANativeOne(t *testing.T) {
	pool := int64(1 << 30)
	for _, limited := range []bool{true, false} {
		provider := &historyTestProvider{
			capTestProvider: &capTestProvider{fakeProvider: &fakeProvider{capabilities: testCapabilities()}},
			retention:       map[string]HistoryRetentionObservation{"neon": {Scope: "p", Seconds: weekSeconds}},
			set:             map[string]int64{},
		}
		registry := mixedCapsRegistry(t, provider)
		native := mixedCapsDatabase(t, registry, "native", "native", "acct")
		native.Spec.RestoreWindowSeconds = weekSeconds
		databases := []Database{native}
		if limited {
			neon := mixedCapsDatabase(t, registry, "limited", "neon", "acct")
			neon.Spec.RestoreWindowSeconds = weekSeconds
			databases = append(databases, neon)
		}
		enforcer := &CapEnforcer{registry: registry, historyMode: CapEnforcementOn, logger: slog.New(slog.DiscardHandler), now: time.Now,
			store: &historyTestStore{capTestStore: &capTestStore{}, history: map[string]int64{"acct": HistoryLimitByteSeconds(pool)}}}
		var summary CapSweepSummary
		if err := enforcer.enforceHistoryLimit(context.Background(), "acct", databases, CapLimits{StorageAllowance: pool}, &summary); err != nil {
			t.Fatal(err)
		}
		if limited && (provider.set["neon"] != historyLimitedSeconds || len(provider.set) != 1 || summary.HistoryUnsupported != 0) {
			t.Errorf("windows written %v; summary %+v", provider.set, summary)
		}
		if !limited && (len(provider.set) != 0 || summary.HistoryUnsupported != 1) {
			t.Errorf("only native: windows written %v; summary %+v", provider.set, summary)
		}
	}
}
