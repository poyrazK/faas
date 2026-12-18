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

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestSavedRestorePlanCLI(t *testing.T) {
	const id, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const prefix, destinationPrefix = "reports/", "recovery/"
	const key, mapped = prefix + "file with spaces.csv", destinationPrefix + "file with spaces.csv"
	const contentType = "text/plain"
	historical, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data, key, key+".bak"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := historical.StartedAt.Add(-time.Hour)
	historical.AsOf, historical.Version = cutoff, snapshotVersionWithAsOf
	historical.SourceBucketSHA256 = snapshotBucketScope(bucket{"https://source.fixture.example", "us-east-1", "source"})
	for i := range historical.Objects {
		historical.Objects[i].SourceVersionID = "retained"
		historical.Objects[i].MetadataSHA256 = snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)})
	}
	manifest, err := encodeSnapshotManifest(historical, nil)
	if err != nil {
		t.Fatal(err)
	}
	newerID := strings.Repeat("B", 26)
	newer, err := decodeSnapshotManifest(recoveryFixtureManifest(t, newerID, data, key+".bak"), nil)
	if err != nil {
		t.Fatal(err)
	}
	newer.FinishedAt = newer.FinishedAt.Add(time.Hour)
	newerManifest, err := encodeSnapshotManifest(newer, nil)
	if err != nil {
		t.Fatal(err)
	}
	var manifestChanged atomic.Bool
	var changeSelectedOnRead atomic.Int32
	var manifestReads, objectRequests, puts atomic.Int32
	var mu sync.Mutex
	var target string
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/vault" && r.URL.Query().Get("list-type") == "2" {
			w.Header().Set("Content-Type", "application/xml")
			switch r.URL.Query().Get("continuation-token") {
			case "":
				_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>true</IsTruncated><EncodingType>url</EncodingType><NextContinuationToken>second</NextContinuationToken><CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes></ListBucketResult>", snapshotPrefix+newerID+"/")
			case "second":
				_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes></ListBucketResult>", snapshotPrefix+id+"/")
			default:
				t.Errorf("unexpected listing cursor: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(newerID) {
			_, _ = w.Write(newerManifest)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(id) {
			read := manifestReads.Add(1)
			_, _ = w.Write(manifest)
			if manifestChanged.Load() || read == changeSelectedOnRead.Load() {
				_, _ = io.WriteString(w, "\n")
			}
			return
		}
		objectRequests.Add(1)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+snapshotObjectKey(id, key):
			w.Header().Set("Content-Type", contentType)
			_, _ = io.WriteString(w, data)
		case r.URL.Path == "/target/"+mapped:
			mu.Lock()
			defer mu.Unlock()
			switch r.Method {
			case http.MethodGet:
				if target == "" {
					writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				} else {
					w.Header().Set("Content-Type", contentType)
					_, _ = io.WriteString(w, target)
				}
			case http.MethodPut:
				puts.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil || string(body) != data || r.Header.Get("If-None-Match") != "*" || target != "" {
					t.Errorf("unexpected restore write: %s %s, body=%q, err=%v", r.Method, r.URL.Path, body, err)
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
				target = string(body)
			default:
				t.Errorf("unexpected destination request: %s %s", r.Method, r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected plan request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	dir := t.TempDir()
	planPath := filepath.Join(dir, "restore.json")
	buckets := []string{"--primary-endpoint", primary, "--primary-bucket", "target",
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	saveArgs := slices.Concat([]string{
		"restore", "--preflight-only", "--save-plan", planPath, "--snapshot", id,
		"--prefix", prefix, "--destination-prefix", destinationPrefix, "--key", key,
	}, buckets)
	if err := run(t.Context(), saveArgs, io.Discard); err != nil || puts.Load() != 0 {
		t.Fatalf("save restore plan with read-only preflight: %v, writes=%d", err, puts.Load())
	}
	if err := run(t.Context(), saveArgs, io.Discard); err != nil {
		t.Fatalf("repeat plan save: %v", err)
	}
	plan, err := readRestorePlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SnapshotID != id || *plan.Prefix != prefix || *plan.DestinationPrefix != destinationPrefix ||
		plan.ManifestSHA256 != digest(manifest) || !slices.Equal(plan.Keys, []string{key}) {
		t.Fatalf("unexpected saved plan: %+v", plan)
	}

	checkError := func(args []string, want string, reads int32) {
		t.Helper()
		manifests, objects := manifestReads.Load(), objectRequests.Load()
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), want) ||
			manifestReads.Load()-manifests != reads || objectRequests.Load() != objects {
			t.Fatalf("expected %q with %d manifest reads, got %v, manifests=%d, objects=%d",
				want, reads, err, manifestReads.Load()-manifests, objectRequests.Load()-objects)
		}
	}
	preparedPath := filepath.Join(dir, "prepared.json")
	keysPath := filepath.Join(dir, "keys.json")
	keysJSON, err := json.Marshal([]string{key})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keysPath, keysJSON, 0600); err != nil {
		t.Fatal(err)
	}
	prepareArgs := slices.Concat([]string{"prepare-restore", "--save-plan", preparedPath,
		"--prefix", prefix, "--destination-prefix", destinationPrefix, "--keys-from", keysPath,
		"--page-size", "1", "--max-objects", "1", "--max-bytes", "4", "--as-of", cutoff.Format(time.RFC3339),
	}, buckets)
	assertNoPreparedPlan := func() {
		t.Helper()
		if _, err := os.Stat(preparedPath); !os.IsNotExist(err) || puts.Load() != 0 {
			t.Fatalf("failed preparation published a plan or wrote an object: stat=%v, writes=%d", err, puts.Load())
		}
	}
	missingCutoff := cutoff.Add(-time.Nanosecond).Format(time.RFC3339Nano)
	checkError(append(slices.Clone(prepareArgs), "--as-of", missingCutoff),
		"no eligible snapshot matches recovery cutoff "+missingCutoff, 1)
	assertNoPreparedPlan()
	changeSelectedOnRead.Store(manifestReads.Load() + 2)
	checkError(prepareArgs, "vault manifest SHA-256 does not match the snapshot selected during discovery", 2)
	assertNoPreparedPlan()
	changeSelectedOnRead.Store(0)

	mu.Lock()
	target = "live"
	mu.Unlock()
	var preparedOutput bytes.Buffer
	err = run(t.Context(), prepareArgs, &preparedOutput)
	var prepared prepareRestoreReport
	if decodeErr := json.Unmarshal(preparedOutput.Bytes(), &prepared); decodeErr != nil || err == nil ||
		prepared.Preflight == nil || prepared.Preflight.Ready || prepared.Plan != "" ||
		!slices.Equal(prepared.Preflight.Conflicts, []string{mapped}) {
		t.Fatalf("prepare with conflicting target: %v, report=%s, decode=%v", err, preparedOutput.Bytes(), decodeErr)
	}
	assertNoPreparedPlan()
	mu.Lock()
	target = ""
	mu.Unlock()
	preparedOutput.Reset()
	if err := run(t.Context(), prepareArgs, &preparedOutput); err != nil || puts.Load() != 0 {
		t.Fatalf("prepare restore plan with read-only preflight: %v, writes=%d", err, puts.Load())
	}
	prepared = prepareRestoreReport{}
	if err := json.Unmarshal(preparedOutput.Bytes(), &prepared); err != nil || prepared.SnapshotID != id ||
		!prepared.AsOf.Equal(cutoff) || prepared.Objects != 1 || prepared.Bytes != int64(len(data)) || prepared.Plan != preparedPath ||
		prepared.Preflight == nil || !prepared.Preflight.Ready || prepared.Preflight.Missing != 1 {
		t.Fatalf("unexpected prepare report %s: %v", preparedOutput.Bytes(), err)
	}

	planArgs := slices.Concat([]string{"--from-plan", preparedPath}, buckets)
	restoreArgs := slices.Concat([]string{"restore"}, planArgs)
	verifyArgs := slices.Concat([]string{"verify-restore"}, planArgs)
	checkError(slices.Concat([]string{"restore", "--save-plan", planPath}, buckets), "--save-plan requires --preflight-only", 0)
	checkError(slices.Concat(restoreArgs, []string{"--prefix", ""}), "--from-plan cannot be combined with --prefix", 0)
	checkError(slices.Concat(verifyArgs, []string{"--snapshot", id}), "--from-plan cannot be combined with --snapshot", 0)
	checkError(slices.Concat(restoreArgs, []string{"--primary-bucket", "other"}), "different vault or restore bucket", 0)
	checkError(slices.Concat(verifyArgs, []string{"--vault-bucket", "other"}), "different vault or restore bucket", 0)
	manifestChanged.Store(true)
	checkError(restoreArgs, "vault manifest SHA-256 does not match the restore plan", 1)
	checkError(verifyArgs, "vault manifest SHA-256 does not match the restore plan", 1)
	manifestChanged.Store(false)

	mu.Lock()
	target = "live"
	mu.Unlock()
	if err := run(t.Context(), restoreArgs, io.Discard); err == nil ||
		!strings.Contains(err.Error(), "preflight found") || puts.Load() != 0 {
		t.Fatalf("plan restore proceeded after a new destination conflict: %v, writes=%d", err, puts.Load())
	}
	mu.Lock()
	target = ""
	mu.Unlock()
	if err := run(t.Context(), restoreArgs, io.Discard); err != nil || puts.Load() != 1 {
		t.Fatalf("restore from plan: %v, writes=%d", err, puts.Load())
	}
	var out bytes.Buffer
	if err := run(t.Context(), verifyArgs, &out); err != nil {
		t.Fatalf("verify restore from plan: %v", err)
	}
	var report snapshotVerificationReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.Verified || report.Objects != 1 ||
		report.SnapshotID != id || report.DestinationPrefix != destinationPrefix || !slices.Equal(report.Keys, []string{key}) {
		t.Fatalf("unexpected verification report %s: %v", out.Bytes(), err)
	}

	malformedPath := filepath.Join(dir, "incomplete.json")
	for _, tc := range []struct {
		keys              []string
		destinationPrefix *string
		want              string
		reads             int32
	}{
		{nil, plan.DestinationPrefix, "invalid restore plan key list", 0},
		{plan.Keys, nil, "missing prefix mapping in restore plan", 0},
		{[]string{}, plan.DestinationPrefix, "no snapshot objects match prefix", 1},
	} {
		invalid := *plan
		invalid.Keys = tc.keys
		invalid.DestinationPrefix = tc.destinationPrefix
		body, err := json.Marshal(invalid)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(malformedPath, body, 0600); err != nil {
			t.Fatal(err)
		}
		checkError(slices.Concat(verifyArgs, []string{"--from-plan", malformedPath}), tc.want, tc.reads)
	}
}
