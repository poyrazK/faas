package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestListSnapshotsCLI(t *testing.T) {
	first := strings.Repeat("A", 26)
	invalid := strings.Repeat("B", 26)
	unsigned := strings.Repeat("C", 26)
	altered := strings.Repeat("D", 26)
	wrongKey := strings.Repeat("E", 26)
	incomplete := strings.Repeat("F", 26)
	newest := strings.Repeat("G", 26)
	reports := strings.Repeat("H", 26)
	narrow := strings.Repeat("I", 26)
	const reportsPrefix, narrowPrefix = "reports/", "reports/2026/"
	const monthlyReport = reportsPrefix + "monthly report+.csv"
	const sourceEndpoint, sourceName = "https://source.fixture.example", "assets"
	sourceWest := snapshotBucketScope(bucket{sourceEndpoint, "us-west-2", sourceName})
	sourceEast := snapshotBucketScope(bucket{sourceEndpoint, "us-east-1", sourceName})
	const firstCursor, secondCursor = "next+/=opaque%", "final+/=opaque%"
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	recoveryCutoff := start.Add(-time.Hour + 37*time.Nanosecond)
	otherCutoff := recoveryCutoff.Add(time.Nanosecond)
	firstFinished, newestFinished := start.Add(time.Hour), start.Add(2*time.Hour)
	reportsFinished, narrowFinished := newestFinished.Add(time.Minute), newestFinished.Add(2*time.Minute)
	unsignedFinished, alteredFinished, wrongKeyFinished := start.Add(3*time.Hour), start.Add(4*time.Hour), start.Add(5*time.Hour)
	signer, _, publicKeyPath := writeSnapshotTestKeys(t)
	otherSigner, _, _ := writeSnapshotTestKeys(t)
	_, _, unrelatedKeyPath := writeSnapshotTestKeys(t)
	const contentType = "text/plain"
	metadataSHA256 := snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)})
	manifest := func(id string, finished, asOf time.Time, signingKey ed25519.PrivateKey, prefix, sourceBucket string, extraKeys ...string) []byte {
		entry := snapshotEntry{Key: prefix + "file", Bytes: 4, SHA256: digest([]byte("data"))}
		version := snapshotVersionBytesOnly
		if signingKey != nil {
			version = snapshotVersionWithMetadata
			entry.MetadataSHA256 = metadataSHA256
		}
		if prefix != "" {
			version = snapshotVersionWithSourcePrefix
		}
		if sourceBucket != "" {
			version = snapshotVersionWithSourceBucket
		}
		if !asOf.IsZero() {
			version = snapshotVersionWithAsOf
			entry.SourceVersionID = "retained-version"
		}
		entries := []snapshotEntry{entry}
		for _, key := range extraKeys {
			entry.Key = key
			entries = append(entries, entry)
		}
		body, err := encodeSnapshotManifest(snapshotManifest{
			Version: version, ID: id, SourceBucketSHA256: sourceBucket, SourcePrefix: prefix,
			AsOf: asOf, StartedAt: start, FinishedAt: finished, Objects: entries,
		}, signingKey)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	original := manifest(altered, firstFinished, time.Time{}, signer, "", "")
	tampered := bytes.Replace(original, []byte(firstFinished.Format(time.RFC3339)), []byte(alteredFinished.Format(time.RFC3339)), 1)
	if bytes.Equal(tampered, original) {
		t.Fatal("test did not change the signed finish time")
	}
	manifests := map[string][]byte{
		manifestKey(first):    manifest(first, firstFinished, time.Time{}, signer, "", ""),
		manifestKey(invalid):  []byte("{"),
		manifestKey(newest):   manifest(newest, newestFinished, time.Time{}, signer, "", ""),
		manifestKey(unsigned): manifest(unsigned, unsignedFinished, time.Time{}, nil, "", "", reportsPrefix+"file", monthlyReport+".bak"),
		manifestKey(altered):  tampered,
		manifestKey(wrongKey): manifest(wrongKey, wrongKeyFinished, otherCutoff, otherSigner, "", sourceEast),
		manifestKey(reports):  append(manifest(reports, reportsFinished, recoveryCutoff, signer, reportsPrefix, sourceWest, monthlyReport), '\n'),
		manifestKey(narrow):   manifest(narrow, narrowFinished, recoveryCutoff, signer, narrowPrefix, sourceEast),
	}
	writePage := func(w io.Writer, next string, ids ...string) {
		_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated><EncodingType>url</EncodingType>", next != "")
		if next != "" {
			_, _ = fmt.Fprintf(w, "<NextContinuationToken>%s</NextContinuationToken>", next)
		}
		for _, id := range ids {
			_, _ = fmt.Fprintf(w, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", url.PathEscape(snapshotPrefix+id+"/"))
		}
		_, _ = io.WriteString(w, "</ListBucketResult>")
	}
	var repeatCursor, scopedOnly, verifying, changedManifest atomic.Bool
	var listingRequests, receiptManifestReads, objectReads atomic.Int32
	vaultURL := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
			t.Errorf("expected a vault GET signed by the read credential, got %s %q", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if q.Has("list-type") {
			listingRequests.Add(1)
			if strings.TrimSuffix(r.URL.Path, "/") != "/vault" || q.Get("list-type") != "2" ||
				q.Get("prefix") != snapshotPrefix || q.Get("delimiter") != "/" || q.Get("encoding-type") != "url" ||
				q.Get("max-keys") != "3" {
				t.Errorf("unexpected snapshot listing request: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/xml")
			if scopedOnly.Load() {
				switch q.Get("continuation-token") {
				case "":
					writePage(w, firstCursor, narrow)
				case firstCursor:
					writePage(w, "", reports)
				default:
					t.Errorf("unexpected scoped listing cursor: %q", q.Get("continuation-token"))
					w.WriteHeader(http.StatusBadRequest)
				}
				return
			}
			switch q.Get("continuation-token") {
			case "":
				writePage(w, firstCursor, first, invalid, unsigned)
			case firstCursor:
				if repeatCursor.Load() {
					writePage(w, firstCursor, altered)
				} else {
					writePage(w, secondCursor, altered, wrongKey, incomplete)
				}
			case secondCursor:
				writePage(w, "", newest, reports, narrow)
			default:
				t.Errorf("continuation token changed: %q", q.Get("continuation-token"))
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/vault/")
		if key == manifestKey(incomplete) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
			return
		}
		if body, ok := manifests[key]; ok {
			if key == manifestKey(reports) {
				receiptManifestReads.Add(1)
				if changedManifest.Load() {
					body = append(bytes.Clone(body), '\n')
				}
			}
			_, _ = w.Write(body)
			return
		}
		if verifying.Load() && (key == snapshotObjectKey(reports, reportsPrefix+"file") || key == snapshotObjectKey(reports, monthlyReport)) {
			objectReads.Add(1)
			w.Header().Set("Content-Type", contentType)
			_, _ = io.WriteString(w, "data")
			return
		}
		t.Errorf("unexpected vault object request %q", r.URL.Path)
		w.WriteHeader(http.StatusBadRequest)
	}))

	baseArgs := []string{
		"list-snapshots", "--vault-endpoint", vaultURL, "--vault-region", "us-east-1",
		"--vault-bucket", "vault", "--page-size", "3",
	}
	list := func(args ...string) snapshotListingReport {
		t.Helper()
		var out bytes.Buffer
		if err := run(t.Context(), append(slices.Clone(baseArgs), args...), &out); err != nil {
			t.Fatalf("list snapshots: %v", err)
		}
		var report snapshotListingReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("decode snapshot listing: %v", err)
		}
		return report
	}
	firstSnapshot := snapshotSummary{SnapshotID: first, FinishedAt: firstFinished, Objects: 1, Bytes: 4, MetadataInManifest: true}
	newestSnapshot := snapshotSummary{SnapshotID: newest, FinishedAt: newestFinished, Objects: 1, Bytes: 4, MetadataInManifest: true}
	unsignedSnapshot := snapshotSummary{SnapshotID: unsigned, FinishedAt: unsignedFinished, Objects: 3, Bytes: 12}
	wrongKeySnapshot := snapshotSummary{SnapshotID: wrongKey, AsOf: otherCutoff, FinishedAt: wrongKeyFinished, SourceBucketSHA256: sourceEast, Objects: 1, Bytes: 4, MetadataInManifest: true}
	reportsSnapshot := snapshotSummary{SnapshotID: reports, AsOf: recoveryCutoff, FinishedAt: reportsFinished, SourceBucketSHA256: sourceWest, SourcePrefix: reportsPrefix, Objects: 2, Bytes: 8, MetadataInManifest: true}
	narrowSnapshot := snapshotSummary{SnapshotID: narrow, AsOf: recoveryCutoff, FinishedAt: narrowFinished, SourceBucketSHA256: sourceEast, SourcePrefix: narrowPrefix, Objects: 1, Bytes: 4, MetadataInManifest: true}
	if report := list(); !slices.Equal(report.Snapshots, []snapshotSummary{firstSnapshot, unsignedSnapshot}) ||
		report.NextCursor != firstCursor || !slices.Equal(report.Invalid, []string{invalid}) || len(report.Incomplete) != 0 {
		t.Fatalf("unexpected first page: %+v", report)
	}
	if report := list("--latest"); !slices.Equal(report.Snapshots, []snapshotSummary{wrongKeySnapshot}) ||
		report.NextCursor != "" || !slices.Equal(report.Invalid, []string{invalid}) ||
		!slices.Equal(report.Incomplete, []string{incomplete}) {
		t.Fatalf("unexpected latest result: %+v", report)
	}

	if report := list("--trusted-public-key", publicKeyPath); !slices.Equal(report.Snapshots, []snapshotSummary{firstSnapshot}) ||
		report.NextCursor != firstCursor || !slices.Equal(report.Invalid, []string{invalid, unsigned}) || len(report.Incomplete) != 0 {
		t.Fatalf("unexpected authenticated first page: %+v", report)
	}
	if report := list("--trusted-public-key", publicKeyPath, "--cursor", firstCursor); len(report.Snapshots) != 0 ||
		report.NextCursor != secondCursor || !slices.Equal(report.Invalid, []string{altered, wrongKey}) ||
		!slices.Equal(report.Incomplete, []string{incomplete}) {
		t.Fatalf("unexpected page without trusted manifests: %+v", report)
	}
	if report := list("--trusted-public-key", publicKeyPath, "--cursor", secondCursor); !slices.Equal(report.Snapshots, []snapshotSummary{newestSnapshot, reportsSnapshot, narrowSnapshot}) ||
		report.NextCursor != "" || len(report.Invalid) != 0 || len(report.Incomplete) != 0 {
		t.Fatalf("unexpected authenticated final page: %+v", report)
	}
	if report := list("--trusted-public-key", publicKeyPath, "--latest"); !slices.Equal(report.Snapshots, []snapshotSummary{narrowSnapshot}) ||
		report.NextCursor != "" || !slices.Equal(report.Invalid, []string{invalid, unsigned, altered, wrongKey}) ||
		!slices.Equal(report.Incomplete, []string{incomplete}) {
		t.Fatalf("unexpected authenticated latest result: %+v", report)
	}
	if report := list("--covers-prefix", reportsPrefix); !slices.Equal(report.Snapshots, []snapshotSummary{firstSnapshot, unsignedSnapshot}) ||
		report.NextCursor != firstCursor {
		t.Fatalf("whole-bucket snapshots should cover the requested prefix: %+v", report)
	}
	for _, tc := range []struct {
		prefix string
		want   snapshotSummary
	}{
		{reportsPrefix, reportsSnapshot},
		{"reports/2025/", reportsSnapshot},
		{"", newestSnapshot},
	} {
		if report := list("--trusted-public-key", publicKeyPath, "--latest", "--covers-prefix", tc.prefix); !slices.Equal(report.Snapshots, []snapshotSummary{tc.want}) ||
			report.NextCursor != "" || !slices.Equal(report.Invalid, []string{invalid, unsigned, altered, wrongKey}) ||
			!slices.Equal(report.Incomplete, []string{incomplete}) {
			t.Fatalf("unexpected latest snapshot covering %q: %+v", tc.prefix, report)
		}
	}
	if report := list("--latest", "--max-age", "1ns", "--finished-by", newestFinished.Format(time.RFC3339)); !slices.Equal(report.Snapshots, []snapshotSummary{newestSnapshot}) {
		t.Fatalf("snapshot at the upper freshness boundary was excluded: %+v", report)
	}

	westFlags := []string{"--source-endpoint", "https://SOURCE.fixture.example/", "--source-region", "us-west-2", "--source-bucket", sourceName}
	if report := list(append(slices.Clone(westFlags), "--latest", "--covers-prefix", reportsPrefix)...); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) {
		t.Fatalf("latest included a newer snapshot from another source or a legacy manifest: %+v", report)
	}
	if report := list(westFlags...); report.Snapshots == nil || len(report.Snapshots) != 0 || report.NextCursor != firstCursor {
		t.Fatalf("legacy manifests matched a source filter or dropped its continuation: %+v", report)
	}
	if report := list(append(slices.Clone(westFlags), "--cursor", secondCursor)...); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) {
		t.Fatalf("source filter returned unrelated snapshots on a later page: %+v", report)
	}
	eastFlags := []string{"--source-endpoint", sourceEndpoint, "--source-bucket", sourceName}
	if report := list(append(slices.Clone(eastFlags), "--latest", "--covers-prefix", "")...); !slices.Equal(report.Snapshots, []snapshotSummary{wrongKeySnapshot}) {
		t.Fatalf("source filter with the default signing region returned %+v", report)
	}
	requiredKeys := []string{"--contains-key", reportsPrefix + "file", "--contains-key", monthlyReport, "--contains-key", monthlyReport}
	if report := list(slices.Concat([]string{"--latest", "--covers-prefix", reportsPrefix}, requiredKeys)...); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) {
		t.Fatalf("latest exact-key discovery returned a partial or neighboring key match: %+v", report)
	}
	if report := list(requiredKeys...); report.Snapshots == nil || len(report.Snapshots) != 0 || report.NextCursor != firstCursor {
		t.Fatalf("exact-key filtered empty page lost its continuation: %+v", report)
	}
	if report := list(slices.Concat(requiredKeys, []string{"--cursor", secondCursor})...); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) ||
		report.NextCursor != "" {
		t.Fatalf("unexpected exact-key filtered final page: %+v", report)
	}

	asOf := recoveryCutoff.In(time.FixedZone("UTC+3", 3*60*60)).Format(time.RFC3339Nano)
	if report := list("--as-of", asOf); len(report.Snapshots) != 0 || report.NextCursor != firstCursor {
		t.Fatalf("exact recovery cutoff matched a live backup or lost its continuation: %+v", report)
	}
	if report := list("--as-of", asOf, "--cursor", firstCursor); len(report.Snapshots) != 0 || report.NextCursor != secondCursor {
		t.Fatalf("exact recovery cutoff matched a neighboring timestamp: %+v", report)
	}
	if report := list("--as-of", asOf, "--cursor", secondCursor); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot, narrowSnapshot}) {
		t.Fatalf("unexpected page for an exact recovery cutoff: %+v", report)
	}
	if report := list("--latest", "--as-of", asOf); !slices.Equal(report.Snapshots, []snapshotSummary{narrowSnapshot}) {
		t.Fatalf("latest did not select the newest completion for the exact recovery cutoff: %+v", report)
	}

	for _, tc := range []struct {
		cutoff time.Time
		want   snapshotSummary
	}{
		{newestFinished.In(time.FixedZone("UTC+3", 3*60*60)), newestSnapshot},
		{newestFinished.Add(-time.Nanosecond), firstSnapshot},
	} {
		report := list("--latest", "--trusted-public-key", publicKeyPath, "--finished-by", tc.cutoff.Format(time.RFC3339Nano))
		if !slices.Equal(report.Snapshots, []snapshotSummary{tc.want}) || !slices.Equal(report.Incomplete, []string{incomplete}) ||
			!slices.Equal(report.Invalid, []string{invalid, unsigned, altered, wrongKey}) {
			t.Fatalf("unexpected latest snapshot at cutoff %v: %+v", tc.cutoff, report)
		}
	}

	var out bytes.Buffer
	dir := t.TempDir()
	receiptPath := filepath.Join(dir, "selected snapshot.json")
	before := listingRequests.Load()
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--contains-key", "../file"), &out); err == nil ||
		!strings.Contains(err.Error(), "invalid snapshot key") || listingRequests.Load() != before {
		t.Fatalf("invalid exact key should fail before listing: %v", err)
	}
	for _, age := range []string{"0s", "-1s", "1d"} {
		err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--max-age", age), &out)
		if err == nil || !strings.Contains(err.Error(), "positive duration") || listingRequests.Load() != before {
			t.Fatalf("invalid max age %q should fail before listing: %v", age, err)
		}
	}
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--max-age", "24h"), &out); err == nil ||
		!strings.Contains(err.Error(), "--max-age requires --latest") || listingRequests.Load() != before {
		t.Fatalf("max age without --latest should fail before listing: %v", err)
	}
	withoutZone := newestFinished.Format("2006-01-02T15:04:05")
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--finished-by", withoutZone), &out); err == nil ||
		!strings.Contains(err.Error(), "RFC 3339 timestamp with a time zone") || listingRequests.Load() != before {
		t.Fatalf("invalid cutoff should fail before listing: %v", err)
	}
	for _, at := range []string{withoutZone, "0001-01-01T00:00:00Z"} {
		if err := run(t.Context(), append(slices.Clone(baseArgs), "--as-of", at), &out); err == nil || listingRequests.Load() != before {
			t.Fatalf("invalid recovery cutoff %q should fail before listing: %v", at, err)
		}
	}
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--save-receipt", receiptPath), &out); err == nil ||
		!strings.Contains(err.Error(), "--save-receipt requires --latest") || listingRequests.Load() != before {
		t.Fatalf("receipt flag without --latest should fail before listing: %v", err)
	}
	before = receiptManifestReads.Load()
	reportsCutoff := reportsFinished.Format(time.RFC3339)
	ageCutoff := unsignedFinished.Format(time.RFC3339)
	maxAge := unsignedFinished.Sub(reportsFinished)
	selectArgs := slices.Concat(westFlags, requiredKeys, []string{"--latest", "--covers-prefix", reportsPrefix,
		"--trusted-public-key", publicKeyPath, "--finished-by", ageCutoff})
	receiptArgs := slices.Concat(selectArgs, []string{"--as-of", asOf, "--max-age", maxAge.String(), "--save-receipt", receiptPath})
	if report := list(receiptArgs...); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) ||
		report.Receipt != receiptPath || receiptManifestReads.Load() != before+1 {
		t.Fatalf("latest did not save the selected manifest from a single read: %+v", report)
	}
	receipt, err := readSnapshotReceipt(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	wantReceipt := snapshotReceipt{
		Version: snapshotReceiptVersion, SnapshotID: reports, FinishedAt: reportsFinished,
		ManifestSHA256:   digest(manifests[manifestKey(reports)]),
		VaultScopeSHA256: snapshotBucketScope(bucket{vaultURL, "us-east-1", "vault"}),
	}
	if receipt != wantReceipt {
		t.Fatalf("saved receipt %+v, want %+v", receipt, wantReceipt)
	}
	if report := list(receiptArgs...); report.Receipt != receiptPath {
		t.Fatalf("identical selection failed to reuse its receipt: %+v", report)
	}

	verifyArgs := []string{"verify-snapshot", "--from-receipt", receiptPath, "--trusted-public-key", publicKeyPath,
		"--vault-endpoint", vaultURL, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	verifying.Store(true)
	if err := run(t.Context(), verifyArgs, &out); err != nil || objectReads.Load() != 2 {
		t.Fatalf("verify from discovery receipt: %v, reads=%d, output=%s", err, objectReads.Load(), out.Bytes())
	}
	changedManifest.Store(true)
	out.Reset()
	if err := run(t.Context(), verifyArgs, &out); err == nil ||
		!strings.Contains(err.Error(), "does not match the backup receipt") || objectReads.Load() != 2 {
		t.Fatalf("verification accepted changed manifest bytes: %v, reads=%d", err, objectReads.Load())
	}
	changedManifest.Store(false)
	verifying.Store(false)

	out.Reset()
	different := append(slices.Clone(baseArgs), "--latest", "--trusted-public-key", publicKeyPath, "--save-receipt", receiptPath)
	if err := run(t.Context(), different, &out); err == nil || !strings.Contains(err.Error(), "receipt path already contains a different record") {
		t.Fatalf("latest reused a receipt for a different snapshot: %v, output=%s", err, out.Bytes())
	}
	if actual, err := readSnapshotReceipt(receiptPath); err != nil || actual != wantReceipt {
		t.Fatalf("original receipt changed: %+v, %v", actual, err)
	}

	out.Reset()
	noReceipt := filepath.Join(dir, "ineligible.json")
	keysAcrossSnapshots := slices.Concat(baseArgs, requiredKeys, []string{"--latest", "--contains-key", narrowPrefix + "file", "--save-receipt", noReceipt})
	err = run(t.Context(), keysAcrossSnapshots, &out)
	var unmatchedKeys snapshotListingReport
	if decodeErr := json.Unmarshal(out.Bytes(), &unmatchedKeys); err == nil || !strings.Contains(err.Error(), "contains all requested keys") ||
		decodeErr != nil || unmatchedKeys.Snapshots == nil || len(unmatchedKeys.Snapshots) != 0 || unmatchedKeys.Receipt != "" {
		t.Fatalf("latest across snapshots with different keys returned %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
	if _, err := os.Stat(noReceipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("latest saved a receipt for keys spread across snapshots: %v", err)
	}
	out.Reset()
	ineligible := slices.Concat(baseArgs, eastFlags, []string{"--latest", "--trusted-public-key", publicKeyPath,
		"--covers-prefix", reportsPrefix, "--save-receipt", noReceipt})
	err = run(t.Context(), ineligible, &out)
	var unmatchedSource snapshotListingReport
	if decodeErr := json.Unmarshal(out.Bytes(), &unmatchedSource); err == nil || !strings.Contains(err.Error(), "for the requested source bucket") ||
		decodeErr != nil || unmatchedSource.Snapshots == nil || len(unmatchedSource.Snapshots) != 0 ||
		unmatchedSource.Receipt != "" || !slices.Contains(unmatchedSource.Invalid, wrongKey) {
		t.Fatalf("latest combined source, trust, and coverage returned %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
	if _, err := os.Stat(noReceipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("latest created a receipt for an ineligible result: %v", err)
	}
	for _, tc := range []struct{ flag, cutoff, want string }{
		{"--finished-by", start.Format(time.RFC3339), "no eligible snapshot finished by"},
		{"--as-of", recoveryCutoff.Add(-time.Nanosecond).Format(time.RFC3339Nano), "no eligible snapshot matches recovery cutoff"},
	} {
		out.Reset()
		err = run(t.Context(), append(slices.Clone(baseArgs), "--latest", tc.flag, tc.cutoff, "--save-receipt", noReceipt), &out)
		var unmatchedCutoff snapshotListingReport
		if decodeErr := json.Unmarshal(out.Bytes(), &unmatchedCutoff); err == nil ||
			!strings.Contains(err.Error(), tc.want+" "+tc.cutoff) || decodeErr != nil ||
			unmatchedCutoff.Snapshots == nil || len(unmatchedCutoff.Snapshots) != 0 || unmatchedCutoff.Receipt != "" {
			t.Fatalf("latest with unmatched %s returned %s, error=%v, decode=%v", tc.flag, out.Bytes(), err, decodeErr)
		}
		if _, err := os.Stat(noReceipt); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("latest created a receipt for unmatched %s: %v", tc.flag, err)
		}
	}
	out.Reset()
	tooStale := slices.Concat(baseArgs, selectArgs, []string{"--max-age", (maxAge - time.Nanosecond).String(), "--save-receipt", noReceipt})
	err = run(t.Context(), tooStale, &out)
	var unmatchedAge snapshotListingReport
	if decodeErr := json.Unmarshal(out.Bytes(), &unmatchedAge); err == nil || !strings.Contains(err.Error(), "no eligible snapshot finished between") ||
		decodeErr != nil || unmatchedAge.Snapshots == nil || len(unmatchedAge.Snapshots) != 0 || unmatchedAge.Receipt != "" {
		t.Fatalf("latest with a stale snapshot returned %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
	if _, err := os.Stat(noReceipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("latest saved a receipt for a stale snapshot: %v", err)
	}
	out.Reset()
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--source-region", "us-west-2"), &out); err == nil ||
		!strings.Contains(err.Error(), "source filter") || out.Len() != 0 {
		t.Fatalf("incomplete source filter returned %s, %v", out.Bytes(), err)
	}
	out.Reset()
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--trusted-public-key", unrelatedKeyPath), &out); err == nil ||
		!strings.Contains(err.Error(), "no snapshot manifest authenticated") {
		t.Fatalf("latest accepted manifests without a trusted signature: error=%v, output=%s", err, out.Bytes())
	}
	var report snapshotListingReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Snapshots == nil || len(report.Snapshots) != 0 ||
		report.NextCursor != "" || !slices.Equal(report.Invalid, []string{first, invalid, unsigned, altered, wrongKey, newest, reports, narrow}) ||
		!slices.Equal(report.Incomplete, []string{incomplete}) {
		t.Fatalf("unexpected report without trusted manifests: %s, %v", out.Bytes(), err)
	}

	scopedOnly.Store(true)
	if report := list("--covers-prefix", reportsPrefix); report.Snapshots == nil || len(report.Snapshots) != 0 ||
		report.NextCursor != firstCursor {
		t.Fatalf("filtered empty page lost continuation cursor: %+v", report)
	}
	if report := list("--covers-prefix", reportsPrefix, "--cursor", firstCursor); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) ||
		report.NextCursor != "" {
		t.Fatalf("unexpected filtered final page: %+v", report)
	}
	if report := list("--finished-by", reportsCutoff); report.Snapshots == nil || len(report.Snapshots) != 0 || report.NextCursor != firstCursor {
		t.Fatalf("cutoff-filtered empty page lost continuation cursor: %+v", report)
	}
	if report := list("--finished-by", reportsCutoff, "--cursor", firstCursor); !slices.Equal(report.Snapshots, []snapshotSummary{reportsSnapshot}) ||
		report.NextCursor != "" {
		t.Fatalf("unexpected cutoff-filtered final page: %+v", report)
	}
	for _, prefix := range []string{"Reports/", ""} {
		out.Reset()
		err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--covers-prefix", prefix), &out)
		var unmatched snapshotListingReport
		if decodeErr := json.Unmarshal(out.Bytes(), &unmatched); err == nil || !strings.Contains(err.Error(), "no eligible snapshot covers prefix") ||
			decodeErr != nil || unmatched.Snapshots == nil || len(unmatched.Snapshots) != 0 || unmatched.NextCursor != "" {
			t.Fatalf("latest with uncovered prefix %q returned %s, error=%v, decode=%v", prefix, out.Bytes(), err, decodeErr)
		}
	}
	scopedOnly.Store(false)

	repeatCursor.Store(true)
	out.Reset()
	partialReceipt := filepath.Join(dir, "partial.json")
	if err := run(t.Context(), append(slices.Clone(baseArgs), "--latest", "--trusted-public-key", publicKeyPath, "--save-receipt", partialReceipt), &out); err == nil ||
		!strings.Contains(err.Error(), "repeated snapshot listing cursor") || out.Len() != 0 {
		t.Fatalf("latest accepted a partial listing: error=%v, output=%s", err, out.Bytes())
	}
	if _, err := os.Stat(partialReceipt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("latest saved a receipt before completing its scan: %v", err)
	}
}

func TestListSnapshotsMaxAgeUsesDiscoveryStart(t *testing.T) {
	stale, fresh, future := strings.Repeat("A", 26), strings.Repeat("B", 26), strings.Repeat("C", 26)
	now := time.Now().UTC().Truncate(time.Second)
	manifests := make(map[string][]byte)
	for id, finished := range map[string]time.Time{
		stale: now.Add(-5 * time.Hour), fresh: now.Add(-time.Hour), future: now.Add(time.Hour),
	} {
		manifest := snapshotManifest{
			Version: snapshotVersionBytesOnly, ID: id, StartedAt: finished, FinishedAt: finished, Objects: []snapshotEntry{},
		}
		body, err := encodeSnapshotManifest(manifest, nil)
		if err != nil {
			t.Fatal(err)
		}
		manifests["/vault/"+manifestKey(id)] = body
	}
	vault := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/vault" && r.URL.Query().Get("list-type") == "2" {
			_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			for _, id := range []string{stale, fresh, future} {
				_, _ = fmt.Fprintf(w, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", url.PathEscape(snapshotPrefix+id+"/"))
			}
			_, _ = io.WriteString(w, "</ListBucketResult>")
			return
		}
		if body, ok := manifests[r.URL.Path]; ok && r.Method == http.MethodGet {
			_, _ = w.Write(body)
			return
		}
		t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadRequest)
	}))
	args := []string{
		"list-snapshots", "--latest", "--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
	}
	var out bytes.Buffer
	err := run(t.Context(), append(slices.Clone(args), "--max-age", "2h"), &out)
	var report snapshotListingReport
	if decodeErr := json.Unmarshal(out.Bytes(), &report); err != nil || decodeErr != nil || len(report.Snapshots) != 1 ||
		report.Snapshots[0].SnapshotID != fresh {
		t.Fatalf("latest in the live freshness window returned %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
	out.Reset()
	err = run(t.Context(), append(slices.Clone(args), "--max-age", "30m"), &out)
	if decodeErr := json.Unmarshal(out.Bytes(), &report); err == nil || !strings.Contains(err.Error(), "no eligible snapshot finished between") ||
		decodeErr != nil || report.Snapshots == nil || len(report.Snapshots) != 0 {
		t.Fatalf("latest outside the live freshness window returned %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
	}
}
