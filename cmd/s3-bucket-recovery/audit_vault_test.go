package main

import (
	"bytes"
	"crypto/ed25519"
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
)

func TestAuditVaultCLI(t *testing.T) {
	const sourceEndpoint, prefix, narrowPrefix = "https://source.fixture.example", "reports/", "reports/monthly/"
	now := time.Now().UTC().Truncate(time.Second)
	signer, _, publicKeyPath := writeSnapshotTestKeys(t)
	recentPoint, oldPoint := now.Add(-2*time.Hour), now.Add(-48*time.Hour)
	regular, historical, narrow, logs := strings.Repeat("A", 26), strings.Repeat("B", 26), strings.Repeat("C", 26), strings.Repeat("D", 26)
	stale, unsigned, invalid, missing, future := strings.Repeat("E", 26), strings.Repeat("F", 26), strings.Repeat("G", 26), strings.Repeat("H", 26), strings.Repeat("I", 26)
	manifest := func(id, name, sourcePrefix string, started, finished, cutoff time.Time, signingKey ed25519.PrivateKey) []byte {
		t.Helper()
		version := snapshotVersionWithSourceBucket
		if !cutoff.IsZero() {
			version = snapshotVersionWithAsOf
		}
		body, err := encodeSnapshotManifest(snapshotManifest{
			ID: id, Version: version, SourceBucketSHA256: snapshotBucketScope(bucket{sourceEndpoint, "us-east-1", name}),
			SourcePrefix: sourcePrefix, StartedAt: started, FinishedAt: finished, AsOf: cutoff, Objects: []snapshotEntry{},
		}, signingKey)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	manifests := map[string][]byte{
		regular:    manifest(regular, "assets", prefix, recentPoint, now.Add(-time.Hour), time.Time{}, signer),
		historical: manifest(historical, "assets", prefix, now.Add(-time.Hour), now.Add(-time.Minute), oldPoint, signer),
		narrow:     manifest(narrow, "assets", narrowPrefix, now.Add(-30*time.Minute), now.Add(-20*time.Minute), time.Time{}, signer),
		logs:       manifest(logs, "logs", "", oldPoint, now.Add(-time.Minute), time.Time{}, signer),
		stale:      manifest(stale, "billing", "", now.Add(-time.Hour), now.Add(-time.Minute), oldPoint, signer),
		unsigned:   manifest(unsigned, "assets", "", now.Add(-2*time.Minute), now.Add(-time.Minute), time.Time{}, nil),
		invalid:    []byte("{"),
		future:     manifest(future, "assets", "", now.Add(-time.Minute), now.Add(time.Hour), time.Time{}, signer),
	}
	firstPage, lastPage := []string{regular, historical, logs, missing}, []string{narrow, stale, unsigned, invalid, future}
	writePage := func(w http.ResponseWriter, ids []string, next string) {
		_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated><EncodingType>url</EncodingType>", next != "")
		if next != "" {
			_, _ = fmt.Fprintf(w, "<NextContinuationToken>%s</NextContinuationToken>", next)
		}
		for _, id := range ids {
			_, _ = fmt.Fprintf(w, "<CommonPrefixes><Prefix>%s%s/</Prefix></CommonPrefixes>", snapshotPrefix, id)
		}
		_, _ = io.WriteString(w, "</ListBucketResult>")
	}
	var mu sync.Mutex
	var pages int
	var failSecond bool
	reads := map[string]int{}
	vault := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
			t.Errorf("unintended audit request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if strings.TrimSuffix(r.URL.Path, "/") == "/vault" && q.Get("list-type") == "2" &&
			q.Get("prefix") == snapshotPrefix && q.Get("delimiter") == "/" {
			pages++
			switch q.Get("continuation-token") {
			case "":
				writePage(w, firstPage, "second")
			case "second":
				if failSecond {
					writeRecoveryFixtureError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
				} else {
					writePage(w, lastPage, "")
				}
			default:
				t.Errorf("unexpected audit cursor: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		path, inVault := strings.CutPrefix(r.URL.Path, "/vault/"+snapshotPrefix)
		id, isManifest := strings.CutSuffix(path, "/manifest.json")
		if inVault && isManifest && validSnapshotID(id) {
			reads[id]++
			if id == missing {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			if body, ok := manifests[id]; ok {
				_, _ = w.Write(body)
				return
			}
		}
		t.Errorf("unexpected object read during audit: %s", r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}))

	type expectation struct {
		target vaultAuditTarget
		status string
		id     string
		point  time.Time
	}
	target := func(name, bucket, region, prefix string) vaultAuditTarget {
		return vaultAuditTarget{Name: name, SourceEndpoint: sourceEndpoint, SourceRegion: region, SourceBucket: bucket, Prefix: prefix, MaxAge: "24h"}
	}
	expected := []expectation{
		{target("reports", "assets", "", prefix), "fresh", regular, recentPoint},
		{target("monthly reports", "assets", "", narrowPrefix), "fresh", narrow, now.Add(-30 * time.Minute)},
		{target("whole assets bucket", "assets", "", ""), "missing", "", time.Time{}},
		{target("west reports", "assets", "us-west-2", prefix), "missing", "", time.Time{}},
		{target("logs", "logs", "", "2026/"), "stale", logs, oldPoint},
		{target("billing", "billing", "", ""), "stale", stale, oldPoint},
	}
	var targets []vaultAuditTarget
	for _, item := range expected {
		targets = append(targets, item.target)
	}
	policyPath := filepath.Join(t.TempDir(), "coverage.json")
	writeVaultAuditPolicyFixture(t, policyPath, targets)
	args := []string{"audit-vault", "--policy", policyPath, "--vault-endpoint", vault, "--vault-region", "us-east-1",
		"--vault-bucket", "vault", "--trusted-public-key", publicKeyPath, "--page-size", "5"}
	audit := func(extra ...string) (vaultAuditReport, error) {
		t.Helper()
		var out bytes.Buffer
		err := run(t.Context(), slices.Concat(args, extra), &out)
		var report vaultAuditReport
		if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
			t.Fatalf("decode audit report %s: %v, audit error %v", out.Bytes(), decodeErr, err)
		}
		return report, err
	}
	report, err := audit()
	if err == nil || !strings.Contains(err.Error(), "4 of 6 targets") || !report.Complete || len(report.Targets) != len(expected) ||
		!slices.Equal(report.Incomplete, []string{missing}) || !slices.Equal(report.Invalid, []string{unsigned, invalid}) {
		t.Fatalf("unexpected coverage report %+v: %v", report, err)
	}
	for i, want := range expected {
		got := report.Targets[i]
		if got.Name != want.target.Name || got.Prefix != want.target.Prefix || got.Status != want.status {
			t.Fatalf("unexpected target report %+v, want %+v", got, want)
		}
		if want.id == "" {
			if got.Snapshot != nil {
				t.Fatalf("uncovered target received a snapshot: %+v", got)
			}
		} else if got.Snapshot == nil || got.Snapshot.SnapshotID != want.id || !got.Snapshot.RecoveryPoint.Equal(want.point) {
			t.Fatalf("unexpected snapshot for %q: %+v, want %s at %s", got.Name, got.Snapshot, want.id, want.point)
		}
	}
	mu.Lock()
	firstScanPages := pages
	firstScanReads := reads
	reads = map[string]int{}
	mu.Unlock()
	if firstScanPages != 2 || len(firstScanReads) != len(firstPage)+len(lastPage) {
		t.Fatalf("expected one scan, got pages=%d and reads=%v", firstScanPages, firstScanReads)
	}
	for id, count := range firstScanReads {
		if count != 1 {
			t.Fatalf("read manifest %s %d times", id, count)
		}
	}

	writeVaultAuditPolicyFixture(t, policyPath, targets[:2])
	if report, err := audit(); err != nil || !report.Complete || len(report.Targets) != 2 {
		t.Fatalf("covered policy did not pass: %+v, %v", report, err)
	}
	mu.Lock()
	failSecond = true
	mu.Unlock()
	report, err = audit("--verify-objects")
	if err == nil || !strings.Contains(err.Error(), "ServiceUnavailable") || report.Complete || len(report.Targets) != 2 ||
		report.Verification == nil || report.Verification.Status != "skipped" || report.Verification.Reason != "incomplete_scan" {
		t.Fatalf("failed scan reported coverage: %+v, %v", report, err)
	}
	for _, target := range report.Targets {
		if target.Status != "unknown" || target.Snapshot != nil || target.Integrity == nil ||
			target.Integrity.Status != "skipped" || target.Integrity.Reason != "incomplete_scan" ||
			target.Integrity.ExpectedObjects != nil {
			t.Fatalf("failed scan assigned a recovery point: %+v", target)
		}
	}
}

func writeVaultAuditPolicyFixture(t *testing.T, path string, targets []vaultAuditTarget) {
	t.Helper()
	data, err := json.Marshal(struct {
		Targets []vaultAuditTarget `json:"targets"`
	}{targets})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}
