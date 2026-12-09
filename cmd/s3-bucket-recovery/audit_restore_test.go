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
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestPrepareRestoreFromAuditCLI(t *testing.T) {
	const id, data, contentType = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data", "text/plain"
	const sourceEndpoint, good, bad = "https://source.fixture.example", "reports/file.csv", "logs/broken.csv"
	const mapped = "recovered/file.csv"
	now := time.Now().UTC().Truncate(time.Second)
	signer, _, publicKey := writeSnapshotTestKeys(t)
	manifest := snapshotManifest{
		ID: id, Version: snapshotVersionWithAsOf,
		SourceBucketSHA256: snapshotBucketScope(bucket{sourceEndpoint, "us-east-1", "source"}),
		AsOf:               now.Add(-2 * time.Hour), StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-30 * time.Minute),
	}
	for _, key := range []string{good, bad} {
		manifest.Objects = append(manifest.Objects, snapshotEntry{
			Key: key, Bytes: int64(len(data)), SHA256: digest([]byte(data)), SourceVersionID: "retained",
			MetadataSHA256: snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)}),
		})
	}
	body, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}
	type requests struct{ lists, manifests, goodReads, badReads, targetReads, puts int }
	var counts requests
	var mu sync.Mutex
	var manifestChanged bool
	var destination string
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/vault" && r.URL.Query().Get("list-type") == "2":
			counts.lists++
			_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><CommonPrefixes><Prefix>%s%s/</Prefix></CommonPrefixes></ListBucketResult>", snapshotPrefix, id)
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(id):
			counts.manifests++
			_, _ = w.Write(body)
			if manifestChanged {
				_, _ = io.WriteString(w, "\n")
			}
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+snapshotObjectKey(id, good):
			counts.goodReads++
			w.Header().Set("Content-Type", contentType)
			_, _ = io.WriteString(w, data)
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+snapshotObjectKey(id, bad):
			counts.badReads++
			w.Header().Set("Content-Type", contentType)
			_, _ = io.WriteString(w, "oops")
		case r.URL.Path == "/target/"+mapped && r.Method == http.MethodGet:
			counts.targetReads++
			if destination == "" {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
			} else {
				w.Header().Set("Content-Type", contentType)
				_, _ = io.WriteString(w, destination)
			}
		case r.URL.Path == "/target/"+mapped && r.Method == http.MethodPut:
			counts.puts++
			payload, err := io.ReadAll(r.Body)
			if err != nil || string(payload) != data || r.Header.Get("If-None-Match") != "*" || destination != "" {
				t.Errorf("unexpected restore write: body=%q, err=%v", payload, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			destination = string(payload)
		default:
			t.Errorf("unexpected audit restore request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	requestCounts := func() requests {
		mu.Lock()
		defer mu.Unlock()
		return counts
	}
	assertPreflightRequests := func(before requests) {
		t.Helper()
		expected := before
		expected.manifests++
		expected.goodReads++
		expected.targetReads++
		if actual := requestCounts(); actual != expected {
			t.Fatalf("preflight did not use the pinned target: got %+v, want %+v", actual, expected)
		}
	}
	dir := t.TempDir()
	policyPath, auditPath, planPath := filepath.Join(dir, "policy.json"), filepath.Join(dir, "audit.json"), filepath.Join(dir, "plan.json")
	writeVaultAuditPolicyFixture(t, policyPath, []vaultAuditTarget{
		{Name: "reports", SourceEndpoint: sourceEndpoint, SourceBucket: "source", Prefix: "reports/", MaxAge: "24h"},
		{Name: "logs", SourceEndpoint: sourceEndpoint, SourceBucket: "source", Prefix: "logs/", MaxAge: "24h"},
	})
	vaultArgs := []string{"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault", "--trusted-public-key", publicKey}
	destinationArgs := []string{"--primary-endpoint", primary, "--primary-bucket", "target"}
	var out bytes.Buffer
	err = run(t.Context(), slices.Concat([]string{"audit-vault", "--policy", policyPath, "--verify-objects", "--verify-scope", "targets"}, vaultArgs), &out)
	if err == nil || !strings.Contains(err.Error(), "failed verification") {
		t.Fatalf("expected audit failure for unrelated logs target: %v", err)
	}
	auditJSON := bytes.Clone(out.Bytes())
	writeAudit := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(auditPath, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeAudit(auditJSON)
	prepareArgs := slices.Concat([]string{"prepare-restore", "--from-audit", auditPath, "--target", "reports",
		"--destination-prefix", "recovered/", "--save-plan", planPath, "--max-objects", "1", "--max-bytes", "4"},
		vaultArgs, destinationArgs)
	assertBlocked := func(args []string, want string, manifestReads int) {
		t.Helper()
		before := requestCounts()
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
		before.manifests += manifestReads
		if actual := requestCounts(); actual != before {
			t.Fatalf("rejected audit target sent unexpected requests: got %+v, want %+v", actual, before)
		}
		if _, err := os.Stat(planPath); !os.IsNotExist(err) {
			t.Fatalf("rejected audit target left a plan: %v", err)
		}
	}
	assertBlocked(append(slices.Clone(prepareArgs), "--target", "logs"), "requires a complete, successful integrity check", 0)
	assertBlocked(append(slices.Clone(prepareArgs), "--target", "missing"), "no target named", 0)
	assertBlocked(append(slices.Clone(prepareArgs), "--from-audit", "", "--target", ""), "requires --from-audit and --target together", 0)
	assertBlocked(append(slices.Clone(prepareArgs), "--vault-bucket", "other"), "different vault", 0)
	assertBlocked(append(slices.Clone(prepareArgs), "--prefix", ""), "--from-audit cannot be combined with --prefix", 0)
	assertBlocked(append(slices.Clone(prepareArgs), "--key", bad), "outside prefix", 0)

	var report vaultAuditReport
	if err := json.Unmarshal(auditJSON, &report); err != nil || report.VaultScopeSHA256 != snapshotBucketScope(bucket{vault, "us-east-1", "vault"}) ||
		len(report.Targets) != 2 || report.Targets[0].Snapshot == nil || report.Targets[0].Snapshot.ManifestSHA256 != digest(body) {
		t.Fatalf("audit did not bind report to the vault manifest: %s, %v", auditJSON, err)
	}
	report.CheckedAt = manifest.FinishedAt
	report.Targets[0].MaxAge = "1h45m"
	staleJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	writeAudit(staleJSON)
	assertBlocked(prepareArgs, "is stale for max_age", 0)
	writeAudit(auditJSON)
	mu.Lock()
	manifestChanged = true
	mu.Unlock()
	assertBlocked(prepareArgs, "does not match the vault audit report", 1)
	mu.Lock()
	manifestChanged = false
	destination = "live"
	mu.Unlock()

	out.Reset()
	before := requestCounts()
	err = run(t.Context(), prepareArgs, &out)
	var conflicted prepareRestoreReport
	if decodeErr := json.Unmarshal(out.Bytes(), &conflicted); decodeErr != nil || err == nil ||
		conflicted.AuditTarget != "reports" || conflicted.Preflight == nil || conflicted.Preflight.Ready ||
		!slices.Equal(conflicted.Preflight.Conflicts, []string{mapped}) || conflicted.Plan != "" {
		t.Fatalf("unexpected preflight conflict %s: %v, %v", out.Bytes(), err, decodeErr)
	}
	assertPreflightRequests(before)
	if _, err := os.Stat(planPath); !os.IsNotExist(err) {
		t.Fatalf("destination conflict left a plan: %v", err)
	}

	mu.Lock()
	destination = ""
	mu.Unlock()
	out.Reset()
	before = requestCounts()
	if err := run(t.Context(), prepareArgs, &out); err != nil {
		t.Fatalf("prepare a verified target from a failing audit: %v", err)
	}
	var prepared prepareRestoreReport
	if err := json.Unmarshal(out.Bytes(), &prepared); err != nil || prepared.AuditTarget != "reports" ||
		prepared.SnapshotID != id || prepared.Prefix != "reports/" || prepared.DestinationPrefix != "recovered/" ||
		prepared.Objects != 1 || prepared.Plan != planPath || prepared.Preflight == nil || !prepared.Preflight.Ready {
		t.Fatalf("unexpected audit preparation %s: %v", out.Bytes(), err)
	}
	assertPreflightRequests(before)
	plan, err := readRestorePlan(planPath)
	if err != nil || plan.ManifestSHA256 != digest(body) || !slices.Equal(plan.Keys, []string{good}) {
		t.Fatalf("unexpected saved restore plan %+v: %v", plan, err)
	}
	if err := run(t.Context(), slices.Concat([]string{"restore", "--from-plan", planPath}, vaultArgs, destinationArgs), io.Discard); err != nil {
		t.Fatalf("apply audited restore plan: %v", err)
	}
	if actual := requestCounts(); actual.puts != 1 || actual.badReads != before.badReads || actual.lists != before.lists {
		t.Fatalf("unexpected restore requests %+v", actual)
	}
}
