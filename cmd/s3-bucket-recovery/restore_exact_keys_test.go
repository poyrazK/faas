package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRestoreExactKeysCLI(t *testing.T) {
	const id, data, live = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data", "live"
	const comparisonID = "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	const prefix, destinationPrefix = "reports/", "recovery/run-123/"
	const first, second, adjacent = prefix + "a report.csv", prefix + "sub/b file.csv", prefix + "a report.csv.bak"
	const mappedFirst, mappedSecond = destinationPrefix + "a report.csv", destinationPrefix + "sub/b file.csv"
	const onlyComparison = prefix + "new.csv"
	comparison, err := decodeSnapshotManifest(recoveryFixtureManifest(t, comparisonID, data, adjacent, second, onlyComparison, "Reports/a.csv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	comparison.FinishedAt = comparison.FinishedAt.Add(time.Minute)
	comparisonBody, err := encodeSnapshotManifest(comparison, nil)
	if err != nil {
		t.Fatal(err)
	}
	manifests := map[string][]byte{
		"/vault/" + manifestKey(id):           recoveryFixtureManifest(t, id, data, first, adjacent, second, "Reports/a.csv"),
		"/vault/" + manifestKey(comparisonID): comparisonBody,
	}
	var auditing atomic.Bool
	var listRequests, manifestReads, objectRequests, writes atomic.Int32
	var mu sync.Mutex
	target := map[string]string{mappedFirst + ".bak": live}
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/vault" && r.URL.Query().Get("list-type") == "2" {
			listRequests.Add(1)
			_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			for _, snapshotID := range []string{id, comparisonID} {
				_, _ = fmt.Fprintf(w, "<CommonPrefixes><Prefix>%s%s/</Prefix></CommonPrefixes>", snapshotPrefix, snapshotID)
			}
			_, _ = io.WriteString(w, "</ListBucketResult>")
			return
		}
		if manifest, ok := manifests[r.URL.Path]; ok && r.Method == http.MethodGet {
			manifestReads.Add(1)
			_, _ = w.Write(manifest)
			return
		}
		objectRequests.Add(1)
		if !auditing.Load() && r.Method == http.MethodGet && (r.URL.Path == "/vault/"+snapshotObjectKey(id, first) ||
			r.URL.Path == "/vault/"+snapshotObjectKey(id, second)) {
			_, _ = io.WriteString(w, data)
			return
		}
		if !auditing.Load() && r.Method == http.MethodGet && r.URL.Path == "/target/"+destinationPrefix+first {
			writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
			return
		}
		key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
		if !inTarget || key != mappedFirst && key != mappedSecond || auditing.Load() && r.Method != http.MethodGet {
			t.Errorf("exact-key recovery accessed an unexpected object: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			if current, exists := target[key]; exists {
				_, _ = io.WriteString(w, current)
			} else {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
			}
		case http.MethodPut:
			payload, err := io.ReadAll(r.Body)
			if err != nil || string(payload) != data || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("invalid create-only write for %q: %v", key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if _, exists := target[key]; exists {
				writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			target[key] = string(payload)
			writes.Add(1)
		default:
			t.Errorf("unexpected recovery request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	vaultFlags := []string{"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	destinationFlags := slices.Concat([]string{
		"--prefix", prefix, "--destination-prefix", destinationPrefix,
		"--workers", "2", "--max-objects", "2", "--max-bytes", "8",
		"--primary-endpoint", primary, "--primary-bucket", "target",
	}, vaultFlags)
	flags := slices.Concat([]string{"--snapshot", id}, destinationFlags)
	discover := slices.Concat([]string{"list-snapshots", "--latest"}, vaultFlags)
	dir := t.TempDir()
	firstFile := filepath.Join(dir, "first keys.json")
	secondFile := filepath.Join(dir, "second.json")
	body, err := json.Marshal([]string{second, second})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondFile, body, 0600); err != nil {
		t.Fatal(err)
	}
	invalidFile := filepath.Join(dir, "invalid.json")
	for _, invalid := range []struct {
		name, body, message string
	}{
		{"empty array", `[]`, "nonempty JSON array"},
		{"non-array", `null`, "nonempty JSON array"},
		{"truncated", `["reports/a.csv",`, "snapshot key file"},
		{"non-string", `["reports/a.csv", null]`, "entry 2 must be a string"},
		{"invalid key", `[""]`, "invalid snapshot key"},
		{"trailing value", `["reports/a.csv"] []`, "single JSON array"},
		{"invalid UTF-8", "[\"\xff\"]", "valid UTF-8"},
	} {
		t.Run(invalid.name, func(t *testing.T) {
			if err := os.WriteFile(invalidFile, []byte(invalid.body), 0600); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{
				slices.Concat([]string{"restore"}, flags, []string{"--key", first, "--keys-from", invalidFile}),
				slices.Concat(discover, []string{"--contains-key", first, "--keys-from", invalidFile}),
				slices.Concat([]string{"verify-snapshot", "--snapshot", id, "--key", first, "--keys-from", invalidFile}, vaultFlags),
			} {
				if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), invalid.message) {
					t.Fatalf("%s expected %q for invalid key file, got %v", args[0], invalid.message, err)
				}
			}
			if listRequests.Load() != 0 || manifestReads.Load() != 0 || objectRequests.Load() != 0 {
				t.Fatalf("invalid key file made S3 requests: %d lists, %d manifest reads, %d object requests",
					listRequests.Load(), manifestReads.Load(), objectRequests.Load())
			}
		})
	}

	var out bytes.Buffer
	diffArgs := slices.Concat([]string{
		"diff-snapshots", "--from-snapshot", id, "--to-snapshot", comparisonID, "--format", "restore-keys",
	}, vaultFlags)
	if err := run(t.Context(), diffArgs, &out); err != nil {
		t.Fatalf("export restore keys from snapshot diff: %v", err)
	}
	if err := os.WriteFile(firstFile, out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	receiptPath := filepath.Join(dir, "selected.json")
	discover = slices.Concat(discover, []string{"--keys-from", firstFile})
	if err := run(t.Context(), append(slices.Clone(discover), "--save-receipt", receiptPath), &out); err != nil {
		t.Fatalf("discover a snapshot using the diff export: %v", err)
	}
	var found snapshotListingReport
	if err := json.Unmarshal(out.Bytes(), &found); err != nil || len(found.Snapshots) != 1 ||
		found.Snapshots[0].SnapshotID != id || found.Receipt != receiptPath || objectRequests.Load() != 0 {
		t.Fatalf("unexpected discovery from exported keys %s: %v", out.Bytes(), err)
	}
	out.Reset()
	err = run(t.Context(), append(slices.Clone(discover), "--contains-key", onlyComparison), &out)
	if decodeErr := json.Unmarshal(out.Bytes(), &found); err == nil || !strings.Contains(err.Error(), "contains all requested keys") ||
		decodeErr != nil || len(found.Snapshots) != 0 || objectRequests.Load() != 0 {
		t.Fatalf("discovery combined keys from separate snapshots: %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
	out.Reset()
	vaultAudit := slices.Concat([]string{
		"verify-snapshot", "--from-receipt", receiptPath, "--keys-from", firstFile,
		"--key", second, "--key", first, "--max-objects", "2", "--max-bytes", "8",
	}, vaultFlags)
	if err := run(t.Context(), vaultAudit, &out); err != nil {
		t.Fatalf("verify selected vault objects: %v", err)
	}
	var vaultVerified snapshotVerificationReport
	if err := json.Unmarshal(out.Bytes(), &vaultVerified); err != nil || !vaultVerified.Verified ||
		!slices.Equal(vaultVerified.Keys, []string{first, second}) || vaultVerified.Objects != 2 || vaultVerified.ExpectedObjects != 2 ||
		vaultVerified.Bytes != 8 || vaultVerified.ExpectedBytes != 8 || objectRequests.Load() != 2 {
		t.Fatalf("unexpected exact-key vault report %s: %v", out.Bytes(), err)
	}
	beforePreflight := objectRequests.Load()
	for _, tc := range []struct {
		flags   []string
		message string
	}{
		{[]string{"--key", prefix + "missing.csv"}, "missing from the manifest"},
		{[]string{"--max-objects", "1"}, "exceed the object or byte limit"},
		{[]string{"--max-bytes", "7"}, "exceed the object or byte limit"},
	} {
		out.Reset()
		err := run(t.Context(), slices.Concat(vaultAudit, tc.flags), &out)
		var rejected snapshotVerificationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &rejected); err == nil || !strings.Contains(err.Error(), tc.message) ||
			decodeErr != nil || rejected.Verified || objectRequests.Load() != beforePreflight {
			t.Fatalf("expected %q before reading vault objects, got %s, error=%v, decode=%v", tc.message, out.Bytes(), err, decodeErr)
		}
	}
	out.Reset()
	planArgs := slices.Concat([]string{"restore", "--preflight-only", "--from-receipt", receiptPath},
		destinationFlags, []string{"--prefix", "", "--keys-from", firstFile})
	if err := run(t.Context(), planArgs, &out); err != nil {
		t.Fatalf("preflight exact key: %v", err)
	}
	var planned recoveryReport
	if err := json.Unmarshal(out.Bytes(), &planned); err != nil || !slices.Equal(planned.Keys, []string{first}) ||
		planned.Preflight == nil || !planned.Preflight.Ready || planned.Preflight.Missing != 1 ||
		objectRequests.Load() != beforePreflight+2 || writes.Load() != 0 {
		t.Fatalf("unexpected exact-key preflight %s: %v", out.Bytes(), err)
	}

	checkpoint := filepath.Join(dir, "restore.db")
	restoreArgs := slices.Concat([]string{"restore", "--checkpoint", checkpoint}, flags)
	for _, keys := range [][]string{
		{"--key", first, "--key", second},
		{"--key", second, "--key", first, "--key", first},
		{"--keys-from", secondFile, "--key", first},
		{"--keys-from", secondFile, "--keys-from", firstFile, "--key", first},
	} {
		out.Reset()
		if err := run(t.Context(), slices.Concat(restoreArgs, keys), &out); err != nil {
			t.Fatalf("restore exact keys with checkpoint: %v", err)
		}
		var report recoveryReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || !slices.Equal(report.Keys, []string{first, second}) ||
			report.Objects != 2 || report.Bytes != 8 {
			t.Fatalf("unexpected exact-key restore report %s: %v", out.Bytes(), err)
		}
	}
	mu.Lock()
	correctTarget := len(target) == 3 && target[mappedFirst] == data && target[mappedSecond] == data &&
		target[mappedFirst+".bak"] == live
	mu.Unlock()
	if !correctTarget || writes.Load() != 2 {
		t.Fatalf("restore touched an adjacent key or rewrote an existing object: %d writes", writes.Load())
	}

	priorManifests, priorObjects := manifestReads.Load(), objectRequests.Load()
	if err := run(t.Context(), slices.Concat(restoreArgs, []string{"--key", first}), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "different exact key selection") ||
		manifestReads.Load() != priorManifests || objectRequests.Load() != priorObjects {
		t.Fatalf("checkpoint accepted a different key set: %v", err)
	}
	if err := run(t.Context(), slices.Concat([]string{"restore"}, flags, []string{"--key", "Reports/a.csv"}), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "outside prefix") || manifestReads.Load() != priorManifests {
		t.Fatalf("restore accepted a key outside the supplied prefix: %v", err)
	}
	for _, override := range [][]string{{"--max-objects", "1"}, {"--max-bytes", "7"}} {
		bounded := slices.Concat([]string{"restore"}, flags, []string{"--key", first, "--key", second}, override)
		if err := run(t.Context(), bounded, io.Discard); err == nil ||
			!strings.Contains(err.Error(), "exceed the restore object or byte limit") || objectRequests.Load() != priorObjects {
			t.Fatalf("exact-key restore exceeded %v: %v", override, err)
		}
	}
	for _, mode := range [][]string{{"restore"}, {"restore", "--preflight-only"}, {"verify-restore"}} {
		missing := slices.Concat(mode, flags, []string{"--key", first, "--key", "reports/missing.csv"})
		if err := run(t.Context(), missing, io.Discard); err == nil ||
			!strings.Contains(err.Error(), "reports/missing.csv") || !strings.Contains(err.Error(), "missing from the manifest") ||
			objectRequests.Load() != priorObjects {
			t.Fatalf("%v proceeded with a missing requested key: %v", mode, err)
		}
	}

	auditing.Store(true)
	out.Reset()
	verifyArgs := slices.Concat([]string{"verify-restore"}, flags, []string{"--keys-from", secondFile})
	if err := run(t.Context(), verifyArgs, &out); err != nil {
		t.Fatalf("verify a selected destination key: %v", err)
	}
	var verified snapshotVerificationReport
	if err := json.Unmarshal(out.Bytes(), &verified); err != nil || !verified.Verified || verified.ExpectedObjects != 1 ||
		verified.Objects != 1 || !slices.Equal(verified.Keys, []string{second}) || objectRequests.Load() != priorObjects+1 {
		t.Fatalf("unexpected exact-key verification %s: %v", out.Bytes(), err)
	}
}
