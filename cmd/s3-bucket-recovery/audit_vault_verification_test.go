package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestAuditVaultVerifyObjectsCLI(t *testing.T) {
	const endpoint, body, contentType = "https://source.fixture.example", "data", "text/plain"
	const reportsKey, imagesKey, billingKey = "reports/a.csv", "images/b.png", "invoices/file"
	first, second := strings.Repeat("A", 26), strings.Repeat("B", 26)
	manifests, objectKeys := map[string][]byte{}, map[string]string{}
	metadata := snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)})
	now := time.Now().UTC().Truncate(time.Second)
	addManifest := func(id, source string, keys ...string) {
		t.Helper()
		manifest := snapshotManifest{
			ID: id, Version: snapshotVersionWithSourceBucket,
			SourceBucketSHA256: snapshotBucketScope(bucket{endpoint, "us-east-1", source}),
			StartedAt:          now.Add(-2 * time.Hour), FinishedAt: now.Add(-time.Hour),
		}
		for _, key := range keys {
			manifest.Objects = append(manifest.Objects, snapshotEntry{
				Key: key, Bytes: int64(len(body)), SHA256: digest([]byte(body)), MetadataSHA256: metadata,
			})
			objectKeys[snapshotObjectKey(id, key)] = key
		}
		data, err := encodeSnapshotManifest(manifest, nil)
		if err != nil {
			t.Fatal(err)
		}
		manifests[manifestKey(id)] = data
	}
	addManifest(first, "assets", reportsKey, imagesKey)
	addManifest(second, "billing", billingKey)

	var mu sync.Mutex
	var mode string
	var reads map[string]int
	vault := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) ||
			!strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
			t.Errorf("unexpected integrity request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		bucketName, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		if bucketName != "vault" && bucketName != "other-vault" {
			t.Errorf("unexpected verification bucket: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet && path == "" && r.URL.Query().Get("list-type") == "2" {
			_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><CommonPrefixes><Prefix>%s%s/</Prefix></CommonPrefixes><CommonPrefixes><Prefix>%s%s/</Prefix></CommonPrefixes></ListBucketResult>",
				snapshotPrefix, first, snapshotPrefix, second)
			return
		}
		if manifest, ok := manifests[path]; ok && r.Method == http.MethodGet {
			reads[path]++
			_, _ = w.Write(manifest)
			if path == manifestKey(first) && (mode == "revised" || mode == "changed" && reads[path] > 1) {
				_, _ = io.WriteString(w, "\n")
			}
			if path == manifestKey(second) && mode == "changed-second" && reads[path] > 1 {
				_, _ = io.WriteString(w, "\n")
			}
			return
		}
		key, ok := objectKeys[path]
		if !ok {
			t.Errorf("unexpected vault read: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.Method == http.MethodGet && (mode == "read-error" && key == reportsKey || mode == "mixed" && key == imagesKey) {
			reads[path]++
			writeRecoveryFixtureError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
			return
		}
		data, objectType := body, contentType
		version := "immutable-version"
		if key == imagesKey {
			version = "null"
		}
		if key == reportsKey {
			switch mode {
			case "corrupt", "mixed":
				data = "oops"
			case "metadata":
				objectType = "application/octet-stream"
			case "replaced":
				version = "new-version-with-same-etag"
			}
		}
		w.Header().Set("Content-Type", objectType)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Header().Set("ETag", `"same-etag"`)
		w.Header().Set("X-Amz-Version-Id", version)
		if r.Method == http.MethodHead {
			reads["HEAD "+path]++
		} else {
			reads[path]++
			_, _ = io.WriteString(w, data)
		}
	}))

	targets := []vaultAuditTarget{
		{Name: "reports", SourceEndpoint: endpoint, SourceBucket: "assets", Prefix: "reports/", MaxAge: "24h"},
		{Name: "images", SourceEndpoint: endpoint, SourceBucket: "assets", Prefix: "images/", MaxAge: "24h"},
		{Name: "billing", SourceEndpoint: endpoint, SourceBucket: "billing", MaxAge: "24h"},
	}
	policyPath := filepath.Join(t.TempDir(), "coverage.json")
	writeVaultAuditPolicyFixture(t, policyPath, targets)
	args := []string{"audit-vault", "--policy", policyPath,
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	audit := func(fixtureMode string, flags ...string) (vaultAuditReport, map[string]int, error) {
		t.Helper()
		mu.Lock()
		mode, reads = fixtureMode, map[string]int{}
		mu.Unlock()
		var out bytes.Buffer
		err := run(t.Context(), slices.Concat(args, flags), &out)
		var report vaultAuditReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode audit %s: %v, audit error %v", out.Bytes(), decodeErr, err)
		}
		mu.Lock()
		requests := maps.Clone(reads)
		mu.Unlock()
		return report, requests, err
	}
	checkIntegrity := func(target vaultAuditTargetReport, status string, complete bool, expected, verified int, indices ...int) {
		t.Helper()
		integrity := target.Integrity
		if integrity == nil || integrity.Status != status || integrity.Complete != complete ||
			integrity.VerifiedObjects != verified || !slices.Equal(integrity.IssueIndices, indices) {
			t.Fatalf("wrong integrity for target %q: %+v", target.Name, integrity)
		}
		if expected < 0 {
			if integrity.ExpectedObjects != nil {
				t.Fatalf("target %q reported an unmeasured object count: %d", target.Name, *integrity.ExpectedObjects)
			}
		} else if integrity.ExpectedObjects == nil || *integrity.ExpectedObjects != expected {
			t.Fatalf("target %q did not report %d expected objects: %+v", target.Name, expected, integrity)
		}
	}
	if report, requests, err := audit(""); err != nil || report.Verification != nil || len(requests) != 2 {
		t.Fatalf("default audit performed verification: %+v, requests=%v, %v", report, requests, err)
	} else {
		for _, target := range report.Targets {
			if target.Integrity != nil {
				t.Fatalf("manifest-only audit reported integrity for %q", target.Name)
			}
		}
	}
	for _, flag := range [][]string{{"--max-objects", "2"}, {"--max-bytes", "11"}} {
		report, requests, err := audit("", append(flag, "--verify-objects")...)
		check := report.Verification
		if err == nil || !strings.Contains(err.Error(), "exceeds the combined object or byte limit") || !report.Complete ||
			check == nil || check.Status != "skipped" || check.Reason != "budget_exceeded" ||
			check.ExpectedObjects != 3 || check.ExpectedBytes != 12 || len(check.Snapshots) != 0 ||
			len(requests) != 2 || requests[manifestKey(first)] != 1 || requests[manifestKey(second)] != 1 {
			t.Fatalf("over-budget audit performed verification: %+v, requests=%v, %v", report, requests, err)
		}
		for _, target := range report.Targets {
			checkIntegrity(target, "skipped", false, -1, 0)
			if target.Integrity.Reason != "budget_exceeded" {
				t.Fatalf("expected budget reason for target %q: %+v", target.Name, target.Integrity)
			}
		}
	}

	report, requests, err := audit("", "--verify-objects", "--max-objects", "3", "--max-bytes", "12", "--workers", "2")
	check := report.Verification
	if err != nil || check == nil || check.Status != "verified" || len(check.Snapshots) != 2 ||
		check.Snapshots[0].SnapshotID != first || !check.Snapshots[0].Verified || check.Snapshots[0].Objects != 2 ||
		check.Snapshots[1].SnapshotID != second || !check.Snapshots[1].Verified || check.Snapshots[1].Objects != 1 ||
		requests[manifestKey(first)] != 2 || requests[manifestKey(second)] != 2 {
		t.Fatalf("unexpected verification report %+v, requests=%v, %v", check, requests, err)
	}
	for path := range objectKeys {
		if requests[path] != 1 {
			t.Fatalf("expected one object check for %q, got %d", path, requests[path])
		}
	}
	for _, target := range report.Targets {
		checkIntegrity(target, "verified", true, 1, 1)
	}

	for _, tc := range []struct{ mode, reason string }{{"corrupt", "sha256_mismatch"}, {"metadata", "metadata_mismatch"}} {
		report, requests, err := audit(tc.mode, "--verify-objects")
		check = report.Verification
		if err == nil || !report.Complete || report.Targets[0].Status != "fresh" || report.Targets[1].Status != "fresh" ||
			check == nil || check.Status != "failed" || len(check.Snapshots) != 2 || check.Snapshots[0].Verified ||
			!slices.Equal(check.Snapshots[0].Issues, []snapshotVerificationIssue{{Key: reportsKey, Reason: tc.reason}}) ||
			!check.Snapshots[1].Verified || requests[snapshotObjectKey(first, reportsKey)] != 1 {
			t.Fatalf("integrity error changed freshness or stopped unrelated verification: %+v, %v, %v", report, check, err)
		}
		checkIntegrity(report.Targets[0], "failed", true, 1, 0, 0)
		checkIntegrity(report.Targets[1], "verified", true, 1, 1)
		checkIntegrity(report.Targets[2], "verified", true, 1, 1)
	}
	report, requests, err = audit("read-error", "--verify-objects")
	if err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") || requests[snapshotObjectKey(first, imagesKey)] != 0 ||
		requests[snapshotObjectKey(second, billingKey)] != 1 {
		t.Fatalf("unexpected interrupted verification: %+v, requests=%v, %v", report.Verification, requests, err)
	}
	checkIntegrity(report.Targets[0], "incomplete", false, 1, 0, 0)
	checkIntegrity(report.Targets[1], "incomplete", false, 1, 0)
	checkIntegrity(report.Targets[2], "verified", true, 1, 1)

	wholeAssets := vaultAuditTarget{Name: "whole assets", SourceEndpoint: endpoint, SourceBucket: "assets", MaxAge: "24h"}
	writeVaultAuditPolicyFixture(t, policyPath, slices.Concat(targets, []vaultAuditTarget{wholeAssets}))
	report, requests, err = audit("mixed", "--verify-objects")
	if err == nil || requests[snapshotObjectKey(first, reportsKey)] != 1 || requests[snapshotObjectKey(first, imagesKey)] != 1 {
		t.Fatalf("overlapping targets repeated object reads: %+v, requests=%v, %v", report.Verification, requests, err)
	}
	checkIntegrity(report.Targets[0], "failed", true, 1, 0, 0)
	checkIntegrity(report.Targets[1], "incomplete", false, 1, 0, 1)
	checkIntegrity(report.Targets[3], "failed", false, 2, 0, 0, 1)
	writeVaultAuditPolicyFixture(t, policyPath, targets)

	report, requests, err = audit("changed", "--verify-objects")
	check = report.Verification
	if err == nil || !strings.Contains(err.Error(), "does not match the snapshot selected by the vault audit") ||
		check == nil || check.Status != "failed" || len(check.Snapshots) != 2 ||
		!slices.Equal(check.Snapshots[0].Issues, []snapshotVerificationIssue{{Reason: "manifest_error"}}) ||
		requests[snapshotObjectKey(first, reportsKey)] != 0 || requests[snapshotObjectKey(first, imagesKey)] != 0 ||
		requests[snapshotObjectKey(second, billingKey)] != 1 {
		t.Fatalf("changed verification manifest was used: %+v, requests=%v, %v", check, requests, err)
	}
	checkIntegrity(report.Targets[0], "incomplete", false, -1, 0, 0)
	checkIntegrity(report.Targets[1], "incomplete", false, -1, 0, 0)
	checkIntegrity(report.Targets[2], "verified", true, 1, 1)

	targets[2].MaxAge = "1h"
	writeVaultAuditPolicyFixture(t, policyPath, targets)
	report, _, err = audit("", "--verify-objects")
	if err == nil || !strings.Contains(err.Error(), "missing or stale coverage") || report.Targets[2].Status != "stale" ||
		report.Verification == nil || report.Verification.Status != "verified" || len(report.Verification.Snapshots) != 2 {
		t.Fatalf("verified bytes masked a stale recovery point: %+v, %v", report, err)
	}

	targets[2].MaxAge = "24h"
	writeVaultAuditPolicyFixture(t, policyPath, targets)
	checkpointDir := filepath.Join(filepath.Dir(policyPath), "audit-checkpoints")
	checkpointArgs := []string{"--verify-objects", "--checkpoint-dir", checkpointDir}
	if err := run(t.Context(), slices.Concat(args, []string{"--checkpoint-dir", checkpointDir}), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "--checkpoint-dir requires --verify-objects") {
		t.Fatalf("checkpoint directory accepted without object verification: %v", err)
	}
	checkBudget := func(flags ...string) {
		t.Helper()
		report, requests, err := audit("", slices.Concat(checkpointArgs, flags)...)
		if err == nil || report.Verification == nil || report.Verification.Reason != "budget_exceeded" ||
			len(requests) != 2 || requests[manifestKey(first)] != 1 || requests[manifestKey(second)] != 1 {
			t.Fatalf("checkpoint audit checked objects despite its budget: %+v, requests=%v, %v", report.Verification, requests, err)
		}
	}
	checkBudget("--max-objects", "2")
	if _, err := os.Stat(checkpointDir); !os.IsNotExist(err) {
		t.Fatalf("over-budget audit touched checkpoint directory: %v", err)
	}

	checkReuse := func(fixtureMode string, reused int, getKeys, headKeys []string, extra ...string) {
		t.Helper()
		report, requests, err := audit(fixtureMode, slices.Concat(checkpointArgs, extra)...)
		check := report.Verification
		if err != nil || check == nil || check.Status != "verified" || len(check.Snapshots) != 2 ||
			check.ReusedObjects != reused || check.ReusedBytes != int64(reused*len(body)) ||
			check.Snapshots[0].ReusedObjects+check.Snapshots[1].ReusedObjects != reused ||
			check.ExpectedObjects != 3 || check.ExpectedBytes != 12 {
			t.Fatalf("unexpected checkpoint result in %q mode: %+v, %v", fixtureMode, check, err)
		}
		for path, key := range objectKeys {
			if (requests[path] == 1) != slices.Contains(getKeys, key) || requests[path] > 1 ||
				(requests["HEAD "+path] == 1) != slices.Contains(headKeys, key) || requests["HEAD "+path] > 1 {
				t.Fatalf("unexpected checkpoint traffic for %q in %q mode: %v", key, fixtureMode, requests)
			}
		}
	}
	allKeys := []string{reportsKey, imagesKey, billingKey}
	checkReuse("", 0, allKeys, nil)
	entries, err := os.ReadDir(checkpointDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("expected one checkpoint per distinct snapshot: %v, %v", entries, err)
	}
	checkReuse("", 2, []string{imagesKey}, []string{reportsKey, billingKey}, "--workers", "2")
	checkBudget("--max-bytes", "11")
	checkReuse("replaced", 1, []string{reportsKey, imagesKey}, []string{reportsKey, billingKey})
	checkReuse("revised", 1, []string{reportsKey, imagesKey}, []string{billingKey})
	checkReuse("", 0, allKeys, nil, "--vault-bucket", "other-vault")
	entries, err = os.ReadDir(checkpointDir)
	if err != nil || len(entries) != 5 {
		t.Fatalf("expected separate checkpoints for changed manifests and vaults: %v, %v", entries, err)
	}

	for _, tc := range []struct{ scope, message string }{
		{"targets", "--verify-scope targets requires --verify-objects"},
		{"other", "--verify-scope must be snapshots or targets"},
	} {
		if err := run(t.Context(), slices.Concat(args, []string{"--verify-scope", tc.scope}), io.Discard); err == nil ||
			!strings.Contains(err.Error(), tc.message) {
			t.Fatalf("invalid verification scope %q accepted: %v", tc.scope, err)
		}
	}
	targets[1].Name, targets[1].Prefix = "one report", "reports/a"
	writeVaultAuditPolicyFixture(t, policyPath, targets)
	scopeArgs := []string{"--verify-objects", "--verify-scope", "targets"}
	report, requests, err = audit("", slices.Concat(scopeArgs, []string{"--max-bytes", "7"})...)
	check = report.Verification
	if err == nil || check == nil || check.Reason != "budget_exceeded" || check.ExpectedObjects != 2 ||
		check.ExpectedBytes != 8 || len(requests) != 2 || requests[manifestKey(first)] != 2 || requests[manifestKey(second)] != 2 {
		t.Fatalf("unexpected scoped budget result: %+v, reads=%v, %v", check, requests, err)
	}
	report, requests, err = audit("changed-second", scopeArgs...)
	check = report.Verification
	if err == nil || !strings.Contains(err.Error(), "does not match the snapshot selected by the vault audit") ||
		check == nil || check.Status != "failed" || check.Reason != "selection_error" ||
		len(requests) != 2 || requests[manifestKey(first)] != 2 || requests[manifestKey(second)] != 2 {
		t.Fatalf("changed manifest allowed scoped object reads: %+v, reads=%v, %v", check, requests, err)
	}

	scopedDir := filepath.Join(filepath.Dir(policyPath), "scoped-checkpoints")
	scopedArgs := slices.Concat(scopeArgs, []string{"--max-objects", "2", "--max-bytes", "8", "--checkpoint-dir", scopedDir})
	checkScoped := func(warm bool) {
		t.Helper()
		gets, heads := 1, 0
		if warm {
			gets, heads = 0, 1
		}
		reused := 2 * heads
		report, requests, err := audit("", scopedArgs...)
		check := report.Verification
		if err != nil || check == nil || check.Status != "verified" || check.Scope != "targets" ||
			check.ExpectedObjects != 2 || check.ExpectedBytes != 8 || len(check.Snapshots) != 2 ||
			check.ReusedObjects != reused || check.ReusedBytes != int64(reused*len(body)) ||
			!slices.Equal(check.Snapshots[0].VerificationPrefixes, []string{"reports/"}) ||
			!slices.Equal(check.Snapshots[1].VerificationPrefixes, []string{""}) {
			t.Fatalf("unexpected target verification: %+v, %v", check, err)
		}
		reportPath, imagePath, billPath := snapshotObjectKey(first, reportsKey), snapshotObjectKey(first, imagesKey), snapshotObjectKey(second, billingKey)
		if requests[reportPath] != gets || requests[billPath] != gets ||
			requests["HEAD "+reportPath] != heads || requests["HEAD "+billPath] != heads ||
			requests[imagePath] != 0 || requests["HEAD "+imagePath] != 0 ||
			requests[manifestKey(first)] != 2 || requests[manifestKey(second)] != 2 {
			t.Fatalf("unexpected requests in target verification: %v", requests)
		}
		for _, target := range report.Targets {
			checkIntegrity(target, "verified", true, 1, 1)
		}
	}
	checkScoped(false)
	checkScoped(true)
	report, requests, err = audit("", "--verify-objects", "--checkpoint-dir", scopedDir)
	check = report.Verification
	if err != nil || check == nil || check.Status != "verified" || check.ExpectedObjects != 3 ||
		check.ReusedObjects != 2 || requests[snapshotObjectKey(first, imagesKey)] != 1 {
		t.Fatalf("whole snapshot verification did not reuse scoped proofs: %+v, reads=%v, %v", check, requests, err)
	}

	targets[0].Prefix = "empty/"
	writeVaultAuditPolicyFixture(t, policyPath, targets[:1])
	report, requests, err = audit("", scopeArgs...)
	check = report.Verification
	if err != nil || check == nil || check.Status != "verified" || check.ExpectedObjects != 0 || check.ExpectedBytes != 0 ||
		len(check.Snapshots) != 1 || !check.Snapshots[0].Verified ||
		!slices.Equal(check.Snapshots[0].VerificationPrefixes, []string{"empty/"}) ||
		len(requests) != 2 || requests[manifestKey(first)] != 2 || requests[manifestKey(second)] != 1 {
		t.Fatalf("empty target prefix verification read payloads or failed: %+v, reads=%v, %v", check, requests, err)
	}
	checkIntegrity(report.Targets[0], "verified", true, 0, 0)
}
