package objectstorage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func poolBackend(id string, ceiling int64) BackendConfig {
	b := testBackend()
	b.ID, b.Namespace, b.MaxBuckets = id, "project-"+id, ceiling
	return b
}

// adr: 20261029174627
func TestRegistryPools(t *testing.T) {
	a, b := poolBackend("ovh-a", 950), poolBackend("ovh-b", 950)
	pooled := Config{DefaultRegion: "us-east-1", Pools: map[string][]string{"us-east-1": {"ovh-a", "ovh-b"}}, Backends: []BackendConfig{a, b}}
	r, err := NewRegistry(pooled, testCredentials, map[string]Factory{"s3": NewS3})
	if err != nil {
		t.Fatal(err)
	}
	placements, err := r.Placements("us-east-1")
	if err != nil || len(placements) != 2 || placements[0].ID != "ovh-a" || placements[1].ID != "ovh-b" || placements[1].MaxBuckets != 950 {
		t.Fatalf("placements = %+v, %v", placements, err)
	}
	if def, err := r.Default("us-east-1"); err != nil || def.ID != "ovh-a" || !r.PlacementLimited("us-east-1") {
		t.Fatalf("pool default = %+v, %v", def, err)
	}
	if placements[0].Fingerprint == placements[1].Fingerprint {
		t.Fatal("two provider projects share a placement fingerprint")
	}
	single := Config{DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh-a"}, Backends: []BackendConfig{poolBackend("ovh-a", 0)}}
	if r, err = NewRegistry(single, testCredentials, map[string]Factory{"s3": NewS3}); err != nil || r.PlacementLimited("us-east-1") {
		t.Fatal("a lone default without a ceiling needs no placement check", err)
	}
	if got, _ := r.Placements("us-east-1"); len(got) != 1 || got[0].ID != "ovh-a" {
		t.Fatalf("default-only placements = %+v", got)
	}
	single.Backends[0].MaxBuckets = 10
	if r, err = NewRegistry(single, testCredentials, map[string]Factory{"s3": NewS3}); err != nil || !r.PlacementLimited("us-east-1") {
		t.Fatal("a lone default with a ceiling needs the placement check", err)
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"empty pool", func(c *Config) { c.Pools["us-east-1"] = nil }, "is empty"},
		{"unknown backend", func(c *Config) { c.Pools["us-east-1"] = []string{"ovh-a", "ovh-c"} }, "missing, repeated or other-region"},
		{"repeated backend", func(c *Config) { c.Pools["us-east-1"] = []string{"ovh-a", "ovh-a"} }, "missing, repeated or other-region"},
		{"default is not the pool's first", func(c *Config) { c.Defaults = map[string]string{"us-east-1": "ovh-b"} }, "pool's first backend"},
		{"pool backend without a ceiling", func(c *Config) { c.Backends[1].MaxBuckets = 0 }, "needs max_buckets"},
		{"negative ceiling", func(c *Config) { c.Backends[0].MaxBuckets = -1 }, "invalid max_buckets"},
		{"ceiling above the bound", func(c *Config) { c.Backends[0].MaxBuckets = api.MaxObjectStorageBackendBuckets + 1 }, "invalid max_buckets"},
		{"other region", func(c *Config) { c.Backends[1].Region = "eu-west-1" }, "missing, repeated or other-region"},
		{"different Object Lock", func(c *Config) { c.Backends[1].ObjectLock.Enabled = true }, "same features"},
		{"different encryption", func(c *Config) { c.Backends[1].Encryption.Algorithms = []string{"AES256"} }, "same features"},
		{"different origins", func(c *Config) { c.Backends[1].AllowedOrigins = []string{"https://gregale.dev"} }, "same features"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pooled
			c.Pools = map[string][]string{"us-east-1": {"ovh-a", "ovh-b"}}
			c.Backends = []BackendConfig{poolBackend("ovh-a", 950), poolBackend("ovh-b", 950)}
			tc.mutate(&c)
			if _, err := NewRegistry(c, testCredentials, map[string]Factory{"s3": NewS3}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("registry error = %v; want %q", err, tc.want)
			}
		})
	}
	same := pooled
	same.Defaults = map[string]string{"us-east-1": "ovh-a"}
	if _, err := NewRegistry(same, testCredentials, map[string]Factory{"s3": NewS3}); err != nil {
		t.Fatal("a default naming the pool's first backend was refused", err)
	}
}

// adr: 20261220081023
func TestRegistryVersionedPools(t *testing.T) {
	plain := poolBackend("ovh", 0)
	plain.Versioning = BackendVersioningUnsupported
	versioned := poolBackend("ovh-versioned", 0)
	versioned.Namespace = plain.Namespace // one provider project
	versioned.Versioning = BackendVersioningAlways
	versioned.ObjectLock = ObjectLockConfig{Enabled: true, CreationOnly: true}
	config := func() Config {
		return Config{DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh"}, VersionedPools: map[string][]string{"us-east-1": {"ovh-versioned"}}, Backends: []BackendConfig{plain, versioned}}
	}
	r, err := NewRegistry(config(), testCredentials, map[string]Factory{"s3": NewS3})
	if err != nil {
		t.Fatal(err)
	}
	placements, err := r.Placements("us-east-1")
	if err != nil || len(placements) != 1 || placements[0].ID != "ovh" || placements[0].AlwaysVersioned() {
		t.Fatalf("ordinary placements = %+v, %v", placements, err)
	}
	got := r.VersionedPlacements("us-east-1")
	if len(got) != 1 || got[0].ID != "ovh-versioned" || !got[0].AlwaysVersioned() || !got[0].ObjectLock.Enabled {
		t.Fatalf("versioned placements = %+v", got)
	}
	if got[0].Fingerprint == placements[0].Fingerprint {
		t.Fatal("an always-versioned backend shares its project's unversioned fingerprint")
	}
	if len(r.VersionedPlacements("eu-west-1")) != 0 {
		t.Fatal("a region without a versioned pool has versioned placements")
	}
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"always backend as a default", func(c *Config) { c.Defaults["us-east-1"] = "ovh-versioned" }, "may not be a default"},
		{"always backend in a pool", func(c *Config) {
			c.Backends[0].MaxBuckets, c.Backends[1].MaxBuckets = 10, 10
			c.Backends[1].ObjectLock = ObjectLockConfig{}
			c.Pools = map[string][]string{"us-east-1": {"ovh", "ovh-versioned"}}
		}, "may not be a default or in an ordinary pool"},
		{"ordinary backend in a versioned pool", func(c *Config) { c.Backends[1].Versioning = "" }, `needs versioning "always"`},
		{"versioned pool without a default", func(c *Config) { c.VersionedPools = map[string][]string{"eu-west-1": {"ovh-versioned"}} }, "has no default backend"},
		{"unknown backend", func(c *Config) { c.VersionedPools["us-east-1"] = []string{"ovh-other"} }, "missing, repeated or other-region"},
		{"always on another driver", func(c *Config) { c.Backends[1].Driver = "gcs" }, "requires an S3 backend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config()
			c.Backends = []BackendConfig{plain, versioned}
			tc.mutate(&c)
			if _, err := NewRegistry(c, testCredentials, map[string]Factory{"s3": NewS3}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("registry error = %v; want %q", err, tc.want)
			}
		})
	}
}

// The production registry the versioned backend runbook adds
// (docs/runbooks/ObjectStorageVersionedBackend.md) loads, keeps the existing
// backend's fingerprint, and sends versioned buckets to the new backend.
//
// adr: 20261220081023
func TestRunbookVersionedBackendRegistryLoads(t *testing.T) {
	env := func(name string) string {
		if name == "FAAS_OBJECT_STORAGE_CONFIG" {
			return "testdata/versioned-backend-production.json"
		}
		return "value"
	}
	for _, gateway := range []bool{false, true} {
		load := Load
		if gateway {
			load = LoadGateway
		}
		r, err := load(env)
		if err != nil {
			t.Fatalf("gateway=%v: %v", gateway, err)
		}
		plain, err := r.Default("us-east-1")
		if err != nil || plain.ID != "ovh-bhs-prod-v1" || plain.MaxBuckets != 750 {
			t.Fatalf("default = %+v, %v", plain, err)
		}
		versioned := r.VersionedPlacements("us-east-1")
		if len(versioned) != 1 || versioned[0].ID != "ovh-bhs-prod-versioned-v1" || !versioned[0].AlwaysVersioned() || !versioned[0].ObjectLock.Enabled || !versioned[0].ObjectLock.CreationOnly || versioned[0].MaxBuckets != 200 {
			t.Fatalf("versioned placements = %+v", versioned)
		}
		if plain.MaxBuckets+versioned[0].MaxBuckets >= 1000 {
			t.Fatal("the two backends' max_buckets reach the project's 1,000-bucket quota")
		}
		// Adding the versioned backend must not fence the existing buckets.
		// Its fingerprint is the established S3 identity, byte for byte.
		sum := sha256.Sum256([]byte("https://s3.bhs.io.cloud.ovh.net\x00bhs\x00<project>\x00s3\x00us-east-1"))
		if plain.Fingerprint != hex.EncodeToString(sum[:]) || versioned[0].Fingerprint == plain.Fingerprint {
			t.Fatal("the existing backend's fingerprint changed, or the versioned backend shares it")
		}
	}
}

// A bucket of an always-versioned backend never has its versioning
// suspended, whichever caller asks: the shared service refuses before any
// intent is recorded, and the adapter refuses the provider call.
//
// adr: 20261220081023
func TestAlwaysVersionedBackendRefusesSuspension(t *testing.T) {
	c := testBackend()
	c.Versioning = BackendVersioningAlways
	p, err := NewS3(c, testCredentials)
	if err != nil {
		t.Fatal(err)
	}
	if !VersioningPermanent(p) {
		t.Fatal("an always-versioned S3 backend does not report permanent versioning")
	}
	if err := p.(*S3).PutBucketVersioning(t.Context(), "bucket", "Suspended"); !errors.Is(err, ErrVersioningPermanent) {
		t.Fatalf("PutBucketVersioning Suspended = %v", err)
	}
	svc := BucketVersioningService{Provider: p.(*S3)}
	if _, err := svc.Request(t.Context(), state.ObjectBucket{ID: "bucket"}, "Suspended"); !errors.Is(err, ErrVersioningPermanent) {
		t.Fatalf("Request Suspended = %v", err)
	}
	plain, err := NewS3(testBackend(), testCredentials)
	if err != nil || VersioningPermanent(plain) {
		t.Fatal("an ordinary S3 backend reports permanent versioning", err)
	}
}

// adr: 20261220081023
func TestCanProvisionVersionedNeedsAccountedBackends(t *testing.T) {
	plain := poolBackend("ovh", 0)
	plain.UsageReportsPath = "/var/lib/faas/usage/ovh"
	versioned := poolBackend("ovh-versioned", 0)
	versioned.Versioning = BackendVersioningAlways
	c := Config{DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "ovh"}, VersionedPools: map[string][]string{"us-east-1": {"ovh-versioned"}}, Backends: []BackendConfig{plain, versioned},
		Accounting: &api.ObjectStoragePolicy{MaxMonthlyCostMillicents: 1, MaxAccountBytes: 1, MaxBucketBytes: 1, MaxAccountKeys: 1, MaxMonthlyRequests: 1, MaxMonthlyEgressBytes: 1, MaxMonthlyAuthorizations: 1, MaxReportAgeSeconds: 60}}
	r, err := NewRegistry(c, testCredentials, map[string]Factory{"s3": NewS3})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Accounting.Valid() || r.Accounting.GatewaySafety() {
		t.Fatal("the fixture is not a valid provider-report policy")
	}
	if !r.CanProvision("us-east-1") || r.CanProvisionVersioned("us-east-1") {
		t.Fatal("a versioned backend without usage reports may receive buckets")
	}
}
