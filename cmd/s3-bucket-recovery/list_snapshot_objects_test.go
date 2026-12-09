package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestListSnapshotObjectsCLI(t *testing.T) {
	const id, prefix = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "reports/"
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, "data",
		"reports/a.csv", "reports-old/legacy.csv", "reports/folder/b.csv", "Reports/a.csv", "reports/Résumé + c.csv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Version = snapshotVersionWithMetadata
	for i := range manifest.Objects {
		manifest.Objects[i].MetadataSHA256 = digest([]byte(manifest.Objects[i].Key))
	}
	signer, _, publicKey := writeSnapshotTestKeys(t)
	_, _, wrongPublicKey := writeSnapshotTestKeys(t)
	body, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}
	changedBody := append(bytes.Clone(body), '\n')
	var changed atomic.Bool
	var requests atomic.Int32
	vault := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/vault/"+manifestKey(id) && r.URL.Path != "/other/"+manifestKey(id) {
			t.Errorf("object listing accessed something other than the manifest: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if changed.Load() {
			_, _ = w.Write(changedBody)
			return
		}
		_, _ = w.Write(body)
	}))

	receiptPath := filepath.Join(t.TempDir(), "receipt.json")
	if err := writeSnapshotReceipt(receiptPath, snapshotReceipt{
		Version: snapshotReceiptVersion, SnapshotID: id, ManifestSHA256: digest(body), FinishedAt: manifest.FinishedAt,
		VaultScopeSHA256: snapshotBucketScope(bucket{vault, "us-east-1", "vault"}),
	}); err != nil {
		t.Fatal(err)
	}
	args := []string{
		"list-snapshot-objects", "--prefix", prefix, "--page-size", "2", "--trusted-public-key", publicKey,
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	byID := append(slices.Clone(args), "--snapshot", id)
	byReceipt := append(slices.Clone(args), "--from-receipt", receiptPath)
	list := func(args []string) snapshotObjectListingReport {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err != nil {
			t.Fatal(err)
		}
		var report snapshotObjectListingReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.SnapshotID != id || !report.MetadataInManifest {
			t.Fatalf("invalid object listing %s: %v", out.Bytes(), err)
		}
		return report
	}
	first := list(byID)
	want := []snapshotEntry{manifest.Objects[0], manifest.Objects[2], manifest.Objects[4]}
	if first.Prefix != prefix || !slices.Equal(first.Objects, want[:2]) || first.NextCursor == "" {
		t.Fatalf("unexpected first page: %+v", first)
	}
	second := list(append(slices.Clone(byReceipt), "--cursor", first.NextCursor))
	if second.Prefix != prefix || !slices.Equal(second.Objects, want[2:]) || second.NextCursor != "" || requests.Load() != 2 {
		t.Fatalf("unexpected final page after %d reads: %+v", requests.Load(), second)
	}
	empty := list(append(slices.Clone(byID), "--prefix", "empty/"))
	if empty.Objects == nil || len(empty.Objects) != 0 || empty.NextCursor != "" {
		t.Fatalf("unexpected empty listing: %+v", empty)
	}

	checkError := func(args []string, want string, reads int32) {
		t.Helper()
		var out bytes.Buffer
		before := requests.Load()
		if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), want) ||
			out.Len() != 0 || requests.Load() != before+reads {
			t.Fatalf("expected %q after %d manifest reads, got %v, reads=%d, output=%s", want, reads, err, requests.Load()-before, out.Bytes())
		}
	}
	checkError(append(slices.Clone(byID), "--cursor", "?"), "invalid snapshot object listing cursor", 0)
	checkError(append(slices.Clone(byID), "--page-size", "101"), "invalid snapshot object listing arguments", 0)
	checkError(append(slices.Clone(byID), "--trusted-public-key", wrongPublicKey), "signature verification failed", 1)
	checkError(append(slices.Clone(byID), "--from-receipt", receiptPath), "mutually exclusive", 0)
	checkError(append(slices.Clone(byID), "--prefix", "reports/folder/", "--cursor", first.NextCursor), "does not match this vault, manifest, or prefix", 1)
	checkError(append(slices.Clone(byID), "--vault-bucket", "other", "--cursor", first.NextCursor), "does not match this vault, manifest, or prefix", 1)

	cursor, err := parseSnapshotObjectCursor(first.NextCursor)
	if err != nil {
		t.Fatal(err)
	}
	cursor.Offset = len(want)
	encoded, err := json.Marshal(cursor)
	if err != nil {
		t.Fatal(err)
	}
	checkError(append(slices.Clone(byID), "--cursor", base64.RawURLEncoding.EncodeToString(encoded)), "beyond the matching objects", 1)
	changed.Store(true)
	checkError(append(slices.Clone(byID), "--cursor", first.NextCursor), "does not match this vault, manifest, or prefix", 1)
	checkError(byReceipt, "does not match the backup receipt", 1)
}
