package storage

import "testing"

// Snapshot drive deltas are on unless FAAS_STORAGE_DRIVE_DELTA turns them off
// (ADR-20261115213230 amendment 2): the flag lived in a hand-edited
// storage.env that each compute release rewrote, so prod kept uploading
// whole drives.
func TestWrapWithCacheDriveDeltasDefaultOn(t *testing.T) {
	for _, tc := range []struct {
		env  string
		set  bool
		want bool
	}{
		{set: false, want: true},
		{env: "1", set: true, want: true},
		{env: "0", set: true, want: false},
		{env: "false", set: true, want: false},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv("FAAS_STORAGE_CACHE_DIR", t.TempDir())
			t.Setenv("FAAS_STORAGE_CACHE_MAX_BYTES", "1048576")
			if tc.set {
				t.Setenv("FAAS_STORAGE_DRIVE_DELTA", tc.env)
			} else {
				unsetEnvForTest(t, "FAAS_STORAGE_DRIVE_DELTA")
			}
			parent, err := NewLocalStorageBackend(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			be, err := wrapWithCache(parent, "local")
			if err != nil {
				t.Fatal(err)
			}
			cache, ok := be.(*LocalCacheBackend)
			if !ok {
				t.Fatalf("wrapWithCache returned %T, want *LocalCacheBackend", be)
			}
			if got := cache.DriveDeltas(); got != tc.want {
				t.Fatalf("DriveDeltas() = %v, want %v", got, tc.want)
			}
		})
	}
}
