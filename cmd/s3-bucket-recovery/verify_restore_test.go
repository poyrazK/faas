package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestVerifyRestoreCLI(t *testing.T) {
	const id, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const prefix, destinationPrefix = "reports/", "recovery/run-123/"
	const missing, corrupt, metadata, truncated = "missing report+.csv", "corrupt.csv", "headers.csv", "short.csv"
	keys := []string{"good.csv", missing, corrupt, metadata, truncated}
	var originals []string
	vaultKeys, destinationKeys := make(map[string]bool), make(map[string]bool)
	for _, key := range keys {
		original := prefix + key
		originals = append(originals, original)
		vaultKeys["/vault/"+snapshotObjectKey(id, original)] = true
		destinationKeys[destinationPrefix+key] = true
	}
	originals = append(originals, "reports-old/archive.csv")
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data, originals...), nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Version = snapshotVersionWithMetadata
	metadataSHA256 := snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String("text/csv")})
	for i := range manifest.Objects {
		manifest.Objects[i].MetadataSHA256 = metadataSHA256
	}
	signer, _, publicKey := writeSnapshotTestKeys(t)
	manifestBody, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}

	var auditing, failRead atomic.Bool
	var manifestReads, auditReads, puts atomic.Int32
	var mu sync.Mutex
	target := make(map[string]fixtureObject)
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/vault/"+manifestKey(id) && r.Method == http.MethodGet {
			manifestReads.Add(1)
			_, _ = w.Write(manifestBody)
			return
		}
		if !auditing.Load() && r.Method == http.MethodGet && vaultKeys[r.URL.Path] {
			w.Header().Set("Content-Type", "text/csv")
			_, _ = io.WriteString(w, data)
			return
		}
		key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
		if !inTarget || !destinationKeys[key] {
			t.Errorf("unexpected vault payload or destination request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if auditing.Load() {
			if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-primary-reader/") {
				t.Errorf("expected a read-only audit request for %q, got %s", key, r.Method)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			auditReads.Add(1)
			if failRead.Load() && key == destinationPrefix+corrupt {
				writeRecoveryFixtureError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			object, exists := target[key]
			if !exists {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			w.Header().Set("Content-Type", object.headers.Get("Content-Type"))
			_, _ = w.Write(object.body)
		case http.MethodPut:
			puts.Add(1)
			got, err := io.ReadAll(r.Body)
			if err != nil || string(got) != data || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("invalid restore write for %q: %v", key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			target[key] = fixtureObject{body: got, headers: r.Header.Clone()}
		default:
			t.Errorf("unexpected target operation %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	dir := t.TempDir()
	receiptPath := filepath.Join(dir, "receipt.json")
	if err := writeSnapshotReceipt(receiptPath, snapshotReceipt{
		Version: snapshotReceiptVersion, SnapshotID: id, ManifestSHA256: digest(manifestBody), FinishedAt: manifest.FinishedAt,
		VaultScopeSHA256: snapshotBucketScope(bucket{vault, "us-east-1", "vault"}),
	}); err != nil {
		t.Fatal(err)
	}
	total := len(keys) * len(data)
	bucketFlags := []string{
		"--primary-endpoint", primary, "--primary-bucket", "target",
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	flags := slices.Concat([]string{
		"--from-receipt", receiptPath, "--trusted-public-key", publicKey, "--prefix", prefix, "--destination-prefix", destinationPrefix,
		"--workers", "3", "--max-objects", strconv.Itoa(len(keys)), "--max-bytes", strconv.Itoa(total),
	}, bucketFlags)
	if err := run(t.Context(), append([]string{"restore"}, flags...), io.Discard); err != nil {
		t.Fatalf("restore remapped objects before audit: %v", err)
	}

	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "fixture-primary-reader")
	auditing.Store(true)
	audit := func(extra ...string) (snapshotVerificationReport, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), slices.Concat([]string{"verify-restore"}, flags, extra), &out)
		var report snapshotVerificationReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil ||
			report.SnapshotID != id || report.Prefix != prefix || report.DestinationPrefix != destinationPrefix ||
			report.ExpectedObjects != len(keys) || report.ExpectedBytes != int64(total) || !report.MetadataInManifest {
			t.Fatalf("invalid destination verification report %s: %v (command: %v)", out.Bytes(), decodeErr, err)
		}
		return report, err
	}
	repairPath := filepath.Join(dir, "repair.json")
	report, err := audit("--save-repair-plan", repairPath)
	if err != nil || !report.Verified || report.Objects != len(keys) || report.Bytes != int64(total) || len(report.Issues) != 0 ||
		report.RepairPlan != "" {
		t.Fatalf("restored destination failed verification: %+v, %v", report, err)
	}
	if _, err := os.Stat(repairPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("audit without missing keys created a repair plan: %v", err)
	}

	mu.Lock()
	delete(target, destinationPrefix+missing)
	object := target[destinationPrefix+corrupt]
	object.body = []byte("oops")
	target[destinationPrefix+corrupt] = object
	target[destinationPrefix+metadata].headers.Set("Content-Type", "application/json")
	object = target[destinationPrefix+truncated]
	object.body = []byte("a")
	target[destinationPrefix+truncated] = object
	mu.Unlock()

	report, err = audit("--save-repair-plan", repairPath)
	want := []snapshotVerificationIssue{
		{Key: destinationPrefix + missing, Reason: "missing"},
		{Key: destinationPrefix + corrupt, Reason: "sha256_mismatch"},
		{Key: destinationPrefix + metadata, Reason: "metadata_mismatch"},
		{Key: destinationPrefix + truncated, Reason: "size_mismatch"},
	}
	if err == nil || report.Verified || report.Objects != 1 || report.Bytes != int64(len(data)) ||
		!slices.Equal(report.Issues, want) || report.RepairPlan != repairPath {
		t.Fatalf("incorrect report for destination drift: %+v, %v", report, err)
	}
	if manifestReads.Load() != 3 || auditReads.Load() != 2*int32(len(keys)) {
		t.Fatalf("unexpected verification requests: manifests=%d destination=%d", manifestReads.Load(), auditReads.Load())
	}
	plan, err := readRestorePlan(repairPath)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SnapshotID != id || plan.ManifestSHA256 != digest(manifestBody) || *plan.Prefix != prefix ||
		*plan.DestinationPrefix != destinationPrefix || !slices.Equal(plan.Keys, []string{prefix + missing}) {
		t.Fatalf("unexpected repair plan: %+v", plan)
	}

	failRead.Store(true)
	incompletePath := filepath.Join(dir, "incomplete.json")
	unverifiedReceipt := filepath.Join(dir, "unverified.json")
	report, err = audit("--workers", "1", "--save-repair-plan", incompletePath, "--save-receipt", unverifiedReceipt)
	failRead.Store(false)
	if err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") || report.Verified || report.RepairPlan != "" ||
		!slices.Contains(report.Issues, want[0]) {
		t.Fatalf("incomplete audit with a missing key returned %+v, %v", report, err)
	}
	if _, err := os.Stat(incompletePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete audit published a repair plan: %v", err)
	}
	if _, err := os.Stat(unverifiedReceipt); report.Receipt != "" || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("incomplete audit published a verification receipt: reported path=%q, stat=%v", report.Receipt, err)
	}

	auditing.Store(false)
	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "fixture-primary-writer")
	repair := slices.Concat([]string{"restore", "--from-plan", repairPath, "--trusted-public-key", publicKey}, bucketFlags)
	if err := run(t.Context(), repair, io.Discard); err != nil || puts.Load() != int32(len(keys)+1) {
		t.Fatalf("restore from repair plan: %v, writes=%d", err, puts.Load())
	}
	auditing.Store(true)
	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "fixture-primary-reader")
	report, err = audit("--save-repair-plan", repairPath)
	if err == nil || report.Verified || report.RepairPlan != "" || !slices.Equal(report.Issues, want[1:]) {
		t.Fatalf("unexpected audit after repairing missing keys: %+v, %v", report, err)
	}
}
