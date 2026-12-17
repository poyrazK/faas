package builderd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDependencySeedSurvivesSiblingChange(t *testing.T) {
	drive := t.TempDir()
	ownKey, firstKey, otherKey, family := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64)
	own, _ := dependencyCachePath(drive, ownKey)
	first, _ := dependencyCachePath(drive, firstKey)
	other, _ := dependencyCachePath(drive, otherKey)
	writeCacheFixture(t, first, "shared dependencies")
	recordDependencyCacheFamily(drive, family, firstKey)
	seed, err := stageBuildDependencyCache(drive, own, family, ownKey, t.TempDir(), 1024)
	if err != nil || seed == nil {
		t.Fatalf("expected a sibling seed: %v", err)
	}
	// The owner finishes an unchanged build and refreshes its TTL while
	// this service is still using the imported generation.
	refreshed := seed.info.ModTime().Add(time.Minute)
	owner := BuildHandle{DependencyCacheKey: firstKey}
	if err := owner.refreshDependencyCache(drive, first, refreshed); err != nil {
		t.Fatal(err)
	}
	// A third service updates the family before the unchanged build finishes.
	writeCacheFixture(t, other, "different dependencies")
	recordDependencyCacheFamily(drive, family, otherKey)
	importer := BuildHandle{DependencyCacheKey: ownKey, dependencySeed: seed}
	if err := importer.refreshDependencyCache(drive, own, refreshed); err != nil {
		t.Fatal(err)
	}
	assertCacheFixture(t, own, "shared dependencies")
	before, err := diskBytes(first, other)
	if err != nil {
		t.Fatal(err)
	}
	if after, err := diskBytes(first, other, own); err != nil || before != after {
		t.Fatalf("payload duplicated: before=%d after=%d err=%v", before, after, err)
	}
	// Sweeping the original leaves this app's immutable links usable.
	old := time.Now().Add(-devDependencyCacheTTL - time.Hour)
	if err := os.Chtimes(first, old, old); err != nil {
		t.Fatal(err)
	}
	if err := sweepDependencyCaches(drive, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatalf("old generation still present: %v", err)
	}
	dst := t.TempDir()
	if seed, err := stageBuildDependencyCache(drive, own, family, ownKey, dst, 1024); err != nil || seed != nil {
		t.Fatalf("expected app-local import, got %v err=%v", seed, err)
	}
	assertCacheFixture(t, dst, "shared dependencies")
}

func TestDependencySeedRetentionDoesNotReplaceOrTrustChangedGenerations(t *testing.T) {
	for _, scenario := range []string{"newer publish", "rotated sibling", "replaced index", "oversize", "link", "ineligible"} {
		t.Run(scenario, func(t *testing.T) {
			drive := t.TempDir()
			ownKey, firstKey, family := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("d", 64)
			own, _ := dependencyCachePath(drive, ownKey)
			first, _ := dependencyCachePath(drive, firstKey)
			writeCacheFixture(t, first, "first")
			recordDependencyCacheFamily(drive, family, firstKey)
			if scenario == "ineligible" {
				if seed, err := stageBuildDependencyCache(drive, own, "", ownKey, t.TempDir(), 1024); err == nil || seed != nil {
					t.Fatal("ineligible build imported a sibling cache")
				}
				return
			}
			seed, err := stageBuildDependencyCache(drive, own, family, ownKey, t.TempDir(), 1024)
			if err != nil || seed == nil {
				t.Fatalf("stage: %v", err)
			}
			limit := int64(1024)
			switch scenario {
			case "newer publish":
				writeCacheFixture(t, own, "newer")
			case "rotated sibling":
				if err := os.Rename(first, first+".previous"); err != nil {
					t.Fatal(err)
				}
				writeCacheFixture(t, first, "other")
			case "replaced index":
				index := filepath.Join(first, "index.json")
				if err := os.Rename(index, index+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(index, []byte("other"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				limit = 1
			case "link":
				if err := os.Symlink(first, filepath.Join(first, "blobs", "unexpected")); err != nil {
					t.Fatal(err)
				}
			}
			if kept, err := seed.retain(own, limit); kept || (err != nil) != (scenario == "oversize" || scenario == "link") {
				t.Fatalf("unexpected retention: kept=%t err=%v", kept, err)
			}
			if scenario == "newer publish" {
				assertCacheFixture(t, own, "newer")
			} else if _, err := os.Lstat(own); !os.IsNotExist(err) {
				t.Fatalf("partially published: %v", err)
			}
		})
	}
}
