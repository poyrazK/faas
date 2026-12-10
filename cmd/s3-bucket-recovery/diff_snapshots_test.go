package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDiffSnapshotsCLI(t *testing.T) {
	const fromID, toID, legacyID = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "BBBBBBBBBBBBBBBBBBBBBBBBBB", "CCCCCCCCCCCCCCCCCCCCCCCCCC"
	const scopedFromID, scopedToID, narrowToID = "DDDDDDDDDDDDDDDDDDDDDDDDDD", "EEEEEEEEEEEEEEEEEEEEEEEEEE", "FFFFFFFFFFFFFFFFFFFFFFFFFF"
	const crossSourceID = "GGGGGGGGGGGGGGGGGGGGGGGGGG"
	const prefix = "reports/"
	const both, dataOnly, metaOnly = prefix + "both.csv", prefix + "data.csv", prefix + "metadata.csv"
	const same, addedA, addedZ, removedA, removedZ = prefix + "same.csv", prefix + "a-new.csv", prefix + "z-new.csv", prefix + "a old.csv", prefix + "z-old.csv"
	fromKeys := []string{removedZ, same, metaOnly, dataOnly, removedA, both, "reports-old/legacy.csv"}
	toKeys := []string{metaOnly, addedZ, same, dataOnly, both, addedA, "Reports/new.csv"}
	makeManifest := func(id string, metadata bool, keys []string) snapshotManifest {
		t.Helper()
		manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, "data", keys...), nil)
		if err != nil {
			t.Fatal(err)
		}
		if metadata {
			manifest.Version = snapshotVersionWithMetadata
			for i := range manifest.Objects {
				manifest.Objects[i].MetadataSHA256 = digest([]byte("original headers"))
			}
		}
		return manifest
	}
	from := makeManifest(fromID, true, fromKeys)
	to := makeManifest(toID, true, toKeys)
	for i, entry := range to.Objects {
		if entry.Key == both || entry.Key == metaOnly {
			to.Objects[i].MetadataSHA256 = digest([]byte("new headers"))
		}
		if entry.Key == both || entry.Key == dataOnly {
			to.Objects[i].SHA256 = digest([]byte("oops"))
		}
		if entry.Key == same {
			to.Objects[i].SHA256 = entry.SHA256[:8] + "\r\n" + entry.SHA256[8:]
		}
	}
	legacy := makeManifest(legacyID, false, fromKeys)
	scopedManifest := func(manifest snapshotManifest, id, scope string) snapshotManifest {
		manifest.ID, manifest.Version, manifest.SourcePrefix = id, snapshotVersionWithSourcePrefix, scope
		manifest.Objects = slices.DeleteFunc(slices.Clone(manifest.Objects), func(entry snapshotEntry) bool {
			return !strings.HasPrefix(entry.Key, scope)
		})
		return manifest
	}
	scopedFrom := scopedManifest(from, scopedFromID, prefix)
	scopedTo := scopedManifest(to, scopedToID, prefix)
	sourceBucket := digest([]byte("source bucket"))
	scopedFrom.Version, scopedFrom.SourceBucketSHA256 = snapshotVersionWithSourceBucket, sourceBucket
	scopedTo.Version, scopedTo.SourceBucketSHA256 = snapshotVersionWithSourceBucket, sourceBucket
	crossSource := scopedTo
	crossSource.ID, crossSource.SourceBucketSHA256 = crossSourceID, digest([]byte("other source bucket"))
	const narrowPrefix = prefix + "a"
	narrowTo := scopedManifest(to, narrowToID, narrowPrefix)
	signer, _, publicKey := writeSnapshotTestKeys(t)
	otherSigner, _, _ := writeSnapshotTestKeys(t)
	manifests := make(map[string][]byte)
	for _, manifest := range []snapshotManifest{from, to, legacy, scopedFrom, scopedTo, narrowTo, crossSource} {
		body, err := encodeSnapshotManifest(manifest, signer)
		if err != nil {
			t.Fatal(err)
		}
		manifests[manifestKey(manifest.ID)] = body
	}
	untrusted, err := encodeSnapshotManifest(to, otherSigner)
	if err != nil {
		t.Fatal(err)
	}

	var requests atomic.Int32
	var changed, untrustedComparison atomic.Bool
	vault := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		key, inVault := strings.CutPrefix(r.URL.Path, "/vault/")
		body, ok := manifests[key]
		if r.Method != http.MethodGet || !inVault || !ok {
			t.Errorf("diff accessed something other than a manifest: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if key == manifestKey(toID) {
			if untrustedComparison.Load() {
				body = untrusted
			}
			if changed.Load() {
				body = append(bytes.Clone(body), '\n')
			}
		}
		_, _ = w.Write(body)
	}))
	dir := t.TempDir()
	receiptFor := func(manifest snapshotManifest) string {
		t.Helper()
		path := filepath.Join(dir, manifest.ID+".json")
		if err := writeSnapshotReceipt(path, snapshotReceipt{
			Version: snapshotReceiptVersion, SnapshotID: manifest.ID,
			ManifestSHA256: digest(manifests[manifestKey(manifest.ID)]), FinishedAt: manifest.FinishedAt,
			VaultScopeSHA256: snapshotBucketScope(bucket{vault, "us-east-1", "vault"}),
		}); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fromReceipt, toReceipt := receiptFor(from), receiptFor(to)
	args := []string{"diff-snapshots", "--prefix", prefix, "--trusted-public-key", publicKey,
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	byID := append(slices.Clone(args), "--from-snapshot", fromID, "--to-snapshot", toID)
	compare := func(args []string) snapshotDiffReport {
		t.Helper()
		var out bytes.Buffer
		before := requests.Load()
		if err := run(t.Context(), args, &out); err != nil || requests.Load()-before != 2 {
			t.Fatalf("expected a diff with two manifest reads, got %v and %d reads", err, requests.Load()-before)
		}
		var report snapshotDiffReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil ||
			report.Added == nil || report.Removed == nil || report.Changed == nil {
			t.Fatalf("invalid diff report %s: %v", out.Bytes(), err)
		}
		return report
	}
	added, removed := []string{addedA, addedZ}, []string{removedA, removedZ}
	changes := []snapshotObjectChange{
		{Key: both, DataChanged: true, MetadataChanged: true},
		{Key: dataOnly, DataChanged: true},
		{Key: metaOnly, MetadataChanged: true},
	}
	if report := compare(byID); report.FromSnapshotID != fromID || report.ToSnapshotID != toID ||
		report.Prefix != prefix || !report.MetadataCompared || !slices.Equal(report.Added, added) ||
		!slices.Equal(report.Removed, removed) || !slices.Equal(report.Changed, changes) {
		t.Fatalf("unexpected signed snapshot diff: %+v", report)
	}
	reversed := append(slices.Clone(args), "--from-receipt", toReceipt, "--to-receipt", fromReceipt)
	if report := compare(reversed); report.FromSnapshotID != toID || report.ToSnapshotID != fromID ||
		!slices.Equal(report.Added, removed) || !slices.Equal(report.Removed, added) || !slices.Equal(report.Changed, changes) {
		t.Fatalf("unexpected reversed receipt diff: %+v", report)
	}
	legacyArgs := append(slices.Clone(args), "--from-snapshot", legacyID, "--to-receipt", toReceipt)
	if report := compare(legacyArgs); report.MetadataCompared || !slices.Equal(report.Added, added) ||
		!slices.Equal(report.Removed, removed) ||
		!slices.Equal(report.Changed, []snapshotObjectChange{{Key: both, DataChanged: true}, {Key: dataOnly, DataChanged: true}}) {
		t.Fatalf("unexpected legacy snapshot diff: %+v", report)
	}
	if report := compare(append(slices.Clone(byID), "--prefix", "missing/")); len(report.Added)+len(report.Removed)+len(report.Changed) != 0 {
		t.Fatalf("diff found keys under an empty prefix: %+v", report)
	}
	scopedArgs := append(slices.Clone(args), "--from-snapshot", scopedFromID, "--to-snapshot", scopedToID, "--prefix", "")
	mixedArgs := append(slices.Clone(byID), "--to-snapshot", scopedToID)
	for _, diffArgs := range [][]string{scopedArgs, mixedArgs} {
		if report := compare(diffArgs); report.Prefix != prefix || !report.MetadataCompared ||
			!slices.Equal(report.Added, added) || !slices.Equal(report.Removed, removed) || !slices.Equal(report.Changed, changes) {
			t.Fatalf("diff reported incorrect changes within shared snapshot coverage: %+v", report)
		}
	}
	nestedArgs := append(slices.Clone(scopedArgs), "--to-snapshot", narrowToID)
	if report := compare(append(slices.Clone(nestedArgs), "--prefix", narrowPrefix)); report.Prefix != narrowPrefix ||
		!slices.Equal(report.Added, []string{addedA}) || !slices.Equal(report.Removed, []string{removedA}) || len(report.Changed) != 0 {
		t.Fatalf("unexpected diff within nested snapshot coverage: %+v", report)
	}
	crossArgs := append(slices.Clone(scopedArgs), "--to-snapshot", crossSourceID)
	crossOverride := append(slices.Clone(crossArgs), "--allow-cross-source")
	if report := compare(crossOverride); report.FromSourceBucketSHA256 != sourceBucket ||
		report.ToSourceBucketSHA256 != crossSource.SourceBucketSHA256 ||
		!slices.Equal(report.Added, added) || !slices.Equal(report.Removed, removed) || !slices.Equal(report.Changed, changes) {
		t.Fatalf("unexpected explicitly cross-source diff: %+v", report)
	}

	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"signed manifests", byID, []string{removedA, both, dataOnly, metaOnly, removedZ}},
		{"legacy baseline", legacyArgs, []string{removedA, both, dataOnly, removedZ}},
		{"empty prefix", append(slices.Clone(byID), "--prefix", "missing/"), []string{}},
		{"cross-source override", crossOverride, []string{removedA, both, dataOnly, metaOnly, removedZ}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			before := requests.Load()
			if err := run(t.Context(), append(slices.Clone(tc.args), "--format", "restore-keys"), &out); err != nil ||
				requests.Load()-before != 2 {
				t.Fatalf("expected a key export with two manifest reads, got %v and %d reads", err, requests.Load()-before)
			}
			var keys []string
			if err := json.Unmarshal(out.Bytes(), &keys); err != nil || keys == nil || !slices.Equal(keys, tc.want) {
				t.Fatalf("expected restore keys %q, got %s: %v", tc.want, out.Bytes(), err)
			}
		})
	}

	checkError := func(args []string, want string, reads int32) {
		t.Helper()
		var out bytes.Buffer
		before := requests.Load()
		if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), want) ||
			out.Len() != 0 || requests.Load()-before != reads {
			t.Fatalf("expected %q after %d manifest reads, got %v, reads=%d, output=%s", want, reads, err, requests.Load()-before, out.Bytes())
		}
	}
	checkError(append(slices.Clone(byID), "--from-receipt", fromReceipt), "--from-receipt and --from-snapshot are mutually exclusive", 0)
	checkError(append(slices.Clone(byID), "--to-receipt", toReceipt), "--to-receipt and --to-snapshot are mutually exclusive", 0)
	checkError(append(slices.Clone(args), "--from-snapshot", fromID), "--to-snapshot with a valid snapshot ID or --to-receipt", 0)
	checkError(append(slices.Clone(byID), "--format", "csv"), "invalid --format", 0)
	checkError(append(slices.Clone(mixedArgs), "--prefix", "", "--format", "restore-keys"), "snapshot source prefixes differ", 2)
	checkError(nestedArgs, "snapshot source prefixes differ", 2)
	checkError(append(slices.Clone(nestedArgs), "--prefix", prefix), "outside the coverage", 2)
	checkError(crossArgs, "different source bucket identities", 2)
	checkError(append(slices.Clone(crossArgs), "--format", "restore-keys"), "--allow-cross-source", 2)
	checkError(append(slices.Clone(crossOverride), "--prefix", "other/"), "outside the coverage", 2)
	untrustedComparison.Store(true)
	checkError(byID, "load comparison snapshot "+toID+": invalid snapshot manifest: decode vault manifest: snapshot manifest signature verification failed", 2)
	checkError(append(slices.Clone(byID), "--format", "restore-keys"), "snapshot manifest signature verification failed", 2)
	untrustedComparison.Store(false)
	changed.Store(true)
	checkError(legacyArgs, "does not match the backup receipt", 2)
}
