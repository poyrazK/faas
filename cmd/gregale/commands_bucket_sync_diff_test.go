package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBucketSyncDiffSavedPullPlans(t *testing.T) {
	const endpoint = "https://restore.example.test"
	out, stderr := captureBucketSyncPullCLI(t, "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	cutoff := time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC)
	download := func(name string) bucketSyncEntry {
		return bucketSyncEntry{
			Key: "reports/" + name, Path: name, Action: "would_download",
			Remote: &bucketSyncRemoteObject{ETag: `"planned"`, SizeBytes: 8, VersionID: uuid.NewString(), LastModified: cutoff},
		}
	}
	overwrite, pinned, local := download("overwrite"), download("pinned"), download("local")
	marker, removed, added, stable := download("marker"), download("removed"), download("added"), download("stable")
	overwriteAfter, pinnedAfter, localAfter, markerAfter := overwrite, pinned, local, marker
	overwriteAfter.Remote = &bucketSyncRemoteObject{
		ETag: `"new-etag"`, SizeBytes: overwrite.Remote.SizeBytes, VersionID: overwrite.Remote.VersionID, LastModified: cutoff,
	}
	pinnedAfter.Remote = &bucketSyncRemoteObject{
		ETag: pinned.Remote.ETag, SizeBytes: pinned.Remote.SizeBytes, VersionID: uuid.NewString(), LastModified: cutoff,
	}
	localAfter.Action = "already_present"
	markerAfter.Remote = &bucketSyncRemoteObject{VersionID: uuid.NewString(), LastModified: cutoff, DeleteMarker: true}
	markerAfter.Action = "deleted_at_cutoff"
	before := bucketSyncPlan{
		App: "demo", Bucket: uuid.NewString(), Directory: filepath.Join(t.TempDir(), "restore"),
		Prefix: "reports/", Direction: "pull", AsOf: cutoff,
		Entries: []bucketSyncEntry{stable, removed, pinned, local, overwrite, marker},
	}
	after := before
	after.AsOf = cutoff.In(time.FixedZone("UTC+3", 3*60*60))
	after.Entries = []bucketSyncEntry{localAfter, overwriteAfter, markerAfter, stable, added, pinnedAfter}
	planDir := t.TempDir()
	beforePath, afterPath := filepath.Join(planDir, "before.json"), filepath.Join(planDir, "after.json")
	if err := saveBucketSyncPlan(t.Context(), endpoint, beforePath, &before); err != nil {
		t.Fatal(err)
	}
	if err := saveBucketSyncPlan(t.Context(), endpoint, afterPath, &after); err != nil {
		t.Fatal(err)
	}

	check := func(currentPath string) bucketSyncPlanDiff {
		t.Helper()
		out.Reset()
		stderr.Reset()
		if code := run([]string{"bucket", "sync", "diff", beforePath, currentPath, "--json"}); code != 0 {
			t.Fatalf("plan diff exited %d. stdout %s, stderr %s", code, out, stderr)
		}
		var report bucketSyncPlanDiff
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("invalid report %s (%v)", out, err)
		}
		return report
	}
	report := check(afterPath)
	hash := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", sha256.Sum256(data))
	}
	beforeDigest, afterDigest := hash(beforePath), hash(afterPath)
	if report.BeforePlanSHA256 != beforeDigest || report.AfterPlanSHA256 != afterDigest {
		t.Fatalf("unexpected plan digests %s, %s", report.BeforePlanSHA256, report.AfterPlanSHA256)
	}
	if report.APIBase != endpoint || report.App != before.App || report.Bucket != before.Bucket ||
		report.Directory != before.Directory || report.Prefix != before.Prefix || !report.AsOf.Equal(cutoff) {
		t.Fatalf("wrong restore scope %+v", report)
	}
	want := []struct {
		name    string
		changes []string
		before  bucketSyncEntry
		after   bucketSyncEntry
	}{
		{"added", []string{"added"}, bucketSyncEntry{}, added},
		{"local", []string{"decision_changed"}, local, localAfter},
		{"marker", []string{"revision_changed", "decision_changed"}, marker, markerAfter},
		{"overwrite", []string{"revision_changed"}, overwrite, overwriteAfter},
		{"pinned", []string{"revision_changed"}, pinned, pinnedAfter},
		{"removed", []string{"removed"}, removed, bucketSyncEntry{}},
	}
	if len(report.Entries) != len(want) {
		t.Fatalf("unexpected diff entries %+v", report.Entries)
	}
	assertState := func(name string, got *bucketSyncPlanDiffState, expected bucketSyncEntry) {
		t.Helper()
		if expected.Remote == nil {
			if got != nil {
				t.Errorf("%s expected missing side, got %+v", name, got)
			}
			return
		}
		if got == nil || got.Path != expected.Path || got.Action != expected.Action ||
			got.Remote != *expected.Remote || got.Reason != expected.Reason {
			t.Errorf("%s unexpected side %+v", name, got)
		}
	}
	for i, want := range want {
		row := report.Entries[i]
		if row.Key != before.Prefix+want.name || !slices.Equal(row.Changes, want.changes) {
			t.Errorf("unexpected diff for %s %+v", want.name, row)
		}
		assertState(want.name+" before", row.Before, want.before)
		assertState(want.name+" after", row.After, want.after)
	}
	if unchanged := check(beforePath); unchanged.Entries == nil || len(unchanged.Entries) != 0 {
		t.Fatalf("expected an empty diff %+v", unchanged.Entries)
	}
	out.Reset()
	if code := run([]string{"bucket", "sync", "diff", beforePath, afterPath}); code != 0 ||
		!strings.Contains(out.String(), "revision_changed, decision_changed") ||
		!strings.Contains(out.String(), "already_present") || !strings.Contains(out.String(), "new-etag") ||
		!strings.Contains(out.String(), "Before plan SHA-256 "+beforeDigest) ||
		!strings.Contains(out.String(), "After plan SHA-256 "+afterDigest) {
		t.Fatalf("unexpected text diff, exit %d. stdout %s, stderr %s", code, out, stderr)
	}
	for _, path := range []string{before.Directory, filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("offline diff touched %q (%v)", path, err)
		}
	}

	after.Directory = filepath.Join(filepath.Dir(before.Directory), "other")
	mismatchPath := filepath.Join(planDir, "other.json")
	if err := saveBucketSyncPlan(t.Context(), endpoint, mismatchPath, &after); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := run([]string{"bucket", "sync", "diff", beforePath, mismatchPath}); code != 1 ||
		!strings.Contains(stderr.String(), "different restore directories") || out.Len() != 0 {
		t.Fatalf("expected scope error, exit %d. stdout %s, stderr %s", code, out, stderr)
	}
}

func TestBucketSyncDiffRequiresMatchingScope(t *testing.T) {
	plan := bucketSyncPlan{
		APIBase: "https://restore.example.test", App: "demo", Bucket: uuid.NewString(), Directory: t.TempDir(),
		Prefix: "reports/", Direction: "pull", AsOf: time.Date(2026, time.December, 1, 0, 0, 0, 0, time.UTC),
	}
	for _, test := range []struct {
		name   string
		change func(*bucketSyncPlan)
		want   string
	}{
		{"push", func(p *bucketSyncPlan) { p.Direction = "" }, "two saved pull plans"},
		{"endpoint", func(p *bucketSyncPlan) { p.APIBase = "https://other.example.test" }, "different API endpoints"},
		{"app", func(p *bucketSyncPlan) { p.App = "other" }, "different apps or buckets"},
		{"bucket", func(p *bucketSyncPlan) { p.Bucket = uuid.NewString() }, "different apps or buckets"},
		{"prefix", func(p *bucketSyncPlan) { p.Prefix = "other/" }, "different object prefixes"},
		{"cutoff", func(p *bucketSyncPlan) { p.AsOf = p.AsOf.Add(time.Second) }, "different restore cutoffs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			other := plan
			test.change(&other)
			if _, err := diffBucketSyncPlans(plan, other); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("unexpected comparison error %v", err)
			}
		})
	}
}
