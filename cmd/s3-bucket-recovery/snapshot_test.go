package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type s3RoundTrip func(*http.Request) (*http.Response, error)

func (fn s3RoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type fixtureObject struct {
	body    []byte
	headers http.Header
}

func fixtureStore(t *testing.T, objects map[string]fixtureObject, requireEncryption bool) store {
	t.Helper()
	pass := func(body []byte, headers http.Header) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: headers, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String("https://fixture.example"),
		Region:       "us-east-1", UsePathStyle: true, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("example", "example", ""),
		HTTPClient: &http.Client{Transport: s3RoundTrip(func(r *http.Request) (*http.Response, error) {
			key := strings.TrimPrefix(r.URL.Path, "/bucket/")
			switch {
			case r.URL.Query().Get("list-type") == "2":
				var listing strings.Builder
				listing.WriteString("<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
				for key, object := range objects {
					fmt.Fprintf(&listing, "<Contents><Key>%s</Key><ETag>&quot;object&quot;</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Contents>", url.QueryEscape(key), len(object.body))
				}
				listing.WriteString("</ListBucketResult>")
				return pass([]byte(listing.String()), http.Header{})
			case r.Method == http.MethodGet:
				object, ok := objects[key]
				if !ok {
					t.Fatalf("missing fixture object %q", key)
				}
				if match := r.Header.Get("If-Match"); match != "" && match != object.headers.Get("ETag") {
					t.Fatalf("GET If-Match %q", match)
				}
				headers := object.headers.Clone()
				headers.Set("Content-Length", fmt.Sprint(len(object.body)))
				return pass(object.body, headers)
			case r.Method == http.MethodPut:
				if r.Header.Get("If-None-Match") != "*" {
					t.Fatal("snapshot and restore writes must be create-only")
				}
				if requireEncryption && r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" {
					t.Fatal("vault write must use SSE")
				}
				if _, exists := objects[key]; exists {
					body := "<Error><Code>PreconditionFailed</Code></Error>"
					return &http.Response{StatusCode: 412, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				if requireEncryption && (r.Header.Get("X-Amz-Sdk-Checksum-Algorithm") != "SHA256" ||
					r.Header.Get("X-Amz-Checksum-Sha256") != digest(body)) {
					t.Fatal("vault write must include a matching SHA-256 checksum")
				}
				objects[key] = fixtureObject{body, r.Header.Clone()}
				return pass(nil, http.Header{})
			default:
				t.Fatalf("unexpected request %s %s", r.Method, r.URL)
				return nil, nil
			}
		})},
	})
	return store{bucket: "bucket", scopeSHA256: snapshotBucketScope(bucket{"https://fixture.example", "us-east-1", "bucket"}), Client: client}
}

func TestSnapshotRestoreChecksBytesAndMetadata(t *testing.T) {
	const key = "folder/Résumé + issue.txt"
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	original := []byte("test data")
	headers := make(http.Header)
	headers.Set("ETag", `"object"`)
	headers.Set("Content-Type", "text/plain")
	headers.Set("X-Amz-Meta-Test", "keep")
	source := fixtureStore(t, map[string]fixtureObject{key: {original, headers}}, false)
	vaultObjects := make(map[string]fixtureObject)
	vault := fixtureStore(t, vaultObjects, true)
	targetObjects := make(map[string]fixtureObject)
	destination := fixtureStore(t, targetObjects, false)
	bound := limits{objects: 2, bytes: 10}
	if manifest, size, err := backup(t.Context(), source, vault, id, backupSelection{}, bound, nil, nil, 1); err != nil || len(manifest.Objects) != 1 || size != 9 {
		t.Fatalf("backup: files=%d bytes=%d error=%v", len(manifest.Objects), size, err)
	} else if manifest.manifestSHA256 != digest(vaultObjects[manifestKey(id)].body) {
		t.Fatal("backup returned a digest different from the published manifest")
	}
	report := snapshotVerificationReport{recoveryReport: recoveryReport{SnapshotID: id}}
	if err := verifySnapshot(t.Context(), vault, nil, bound, &report, nil, snapshotManifestChecks{}, 1); err != nil ||
		!report.MetadataInManifest || !report.Verified || report.Objects != 1 || report.Bytes != int64(len(original)) {
		t.Fatalf("verify new snapshot: report=%+v error=%v", report, err)
	}
	if files, size, err := restore(t.Context(), vault, destination, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 1); err != nil || files != 1 || size != 9 {
		t.Fatalf("restore: files=%d bytes=%d error=%v", files, size, err)
	}
	if _, _, err := restore(t.Context(), vault, destination, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 1); err != nil {
		t.Fatalf("retry verified restore: %v", err)
	}
	if got := targetObjects[key]; !bytes.Equal(got.body, original) || got.headers.Get("X-Amz-Meta-Test") != "keep" {
		t.Fatalf("restore lost bytes or metadata: %+v", got)
	}

	vaultKey := snapshotObjectKey(id, key)
	stored := vaultObjects[vaultKey]
	for _, field := range []string{"Cache-Control", "X-Amz-Meta-Test"} {
		t.Run("drift in "+field, func(t *testing.T) {
			changed := stored
			changed.headers = stored.headers.Clone()
			changed.headers.Set(field, "changed")
			vaultObjects[vaultKey] = changed
			defer func() { vaultObjects[vaultKey] = stored }()
			report := snapshotVerificationReport{recoveryReport: recoveryReport{SnapshotID: id}}
			issue := snapshotVerificationIssue{Key: key, Reason: "metadata_mismatch"}
			if err := verifySnapshot(t.Context(), vault, nil, bound, &report, nil, snapshotManifestChecks{}, 1); err == nil ||
				!report.MetadataInManifest || report.Verified || report.Objects != 0 || report.Bytes != 0 ||
				len(report.Issues) != 1 || report.Issues[0] != issue {
				t.Fatalf("verify changed metadata: report=%+v error=%v", report, err)
			}

			freshObjects := make(map[string]fixtureObject)
			fresh := fixtureStore(t, freshObjects, false)
			if _, _, err := restore(t.Context(), vault, fresh, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 1); err == nil ||
				!strings.Contains(err.Error(), "metadata SHA-256 mismatch") {
				t.Fatalf("expected restore to reject changed metadata, got %v", err)
			}
			if len(freshObjects) != 0 {
				t.Fatal("restore wrote an object with changed metadata")
			}
		})
	}

	stored.body = []byte("bad bytes")
	vaultObjects[vaultKey] = stored
	if _, _, err := restore(t.Context(), vault, destination, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 1); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected corrupt snapshot rejection, got %v", err)
	}
}

func TestSnapshotMetadataDigestVersionTwo(t *testing.T) {
	object := &s3.GetObjectOutput{
		ContentType:        aws.String("text/plain"),
		ContentDisposition: aws.String(`attachment; filename="résumé.txt"`),
		CacheControl:       aws.String("max-age=120"),
		ContentEncoding:    aws.String("gzip"),
		ContentLanguage:    aws.String("en"),
		Metadata:           map[string]string{"z": "one:two", "a": "one"},
	}
	const want = "bZfGVPTm8xeO2lMpCtkvqjQ+hxIQn2SmQ9ead5W4rIo="
	if got := snapshotMetadataDigest(object); got != want {
		t.Fatalf("version 2 metadata fingerprint changed: got %q, want %q", got, want)
	}
}

func TestRestoreLegacySnapshot(t *testing.T) {
	const id, key = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "legacy"
	body := []byte("legacy data")
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest := snapshotManifest{
		Version: 1, ID: id, StartedAt: start, FinishedAt: start,
		Objects: []snapshotEntry{{Key: key, Bytes: int64(len(body)), SHA256: digest(body)}},
	}
	manifestBody, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	headers := http.Header{"Content-Type": {"text/plain"}, "X-Amz-Meta-Test": {"legacy"}}
	vault := fixtureStore(t, map[string]fixtureObject{
		manifestKey(id):            {body: manifestBody, headers: http.Header{"Content-Type": {"application/json"}}},
		snapshotObjectKey(id, key): {body: body, headers: headers},
	}, false)
	destinationObjects := make(map[string]fixtureObject)
	destination := fixtureStore(t, destinationObjects, false)
	bound := limits{objects: 1, bytes: int64(len(body))}
	if _, _, err := restore(t.Context(), vault, destination, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 1); err != nil {
		t.Fatalf("restore legacy snapshot: %v", err)
	}
	got := destinationObjects[key]
	if !bytes.Equal(got.body, body) || got.headers.Get("X-Amz-Meta-Test") != "legacy" {
		t.Fatalf("legacy restore lost bytes or metadata: %+v", got)
	}
	manifest.Version = snapshotVersionWithMetadata
	if _, err := validateManifest(manifest, id, bound); err == nil || !strings.Contains(err.Error(), "metadata SHA-256") {
		t.Fatalf("expected a metadata checksum requirement for version 2, got %v", err)
	}
}

func TestSnapshotLimitsLeaveNoManifest(t *testing.T) {
	source := fixtureStore(t, map[string]fixtureObject{"large": {[]byte("too long"), nil}}, false)
	vaultObjects := make(map[string]fixtureObject)
	vault := fixtureStore(t, vaultObjects, true)
	if _, _, err := backup(t.Context(), source, vault, "ABCDEFGHIJKLMNOPQRSTUVWXYZ", backupSelection{}, limits{objects: 1, bytes: 1}, nil, nil, 1); err == nil {
		t.Fatal("backup accepted an inventory over its byte limit")
	}
	if len(vaultObjects) != 0 {
		t.Fatal("backup wrote to the vault before completing admission")
	}
}

func TestScopedManifestValidatesCoverage(t *testing.T) {
	const id, key = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "reports/file.csv"
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, "data", key), nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Version = snapshotVersionWithSourcePrefix
	manifest.SourcePrefix = "reports/"
	manifest.Objects[0].MetadataSHA256 = digest([]byte("metadata"))
	bound := limits{objects: 1, bytes: 4}
	if _, err := validateManifest(manifest, id, bound); err != nil {
		t.Fatalf("valid scoped manifest: %v", err)
	}
	for _, tc := range []struct {
		version int
		prefix  string
		message string
	}{
		{snapshotVersionWithSourcePrefix, "", "invalid snapshot source prefix"},
		{snapshotVersionWithMetadata, "reports/", "invalid snapshot source prefix"},
		{snapshotVersionWithSourcePrefix, "other/", "outside the snapshot source prefix"},
	} {
		manifest.Version, manifest.SourcePrefix = tc.version, tc.prefix
		if _, err := validateManifest(manifest, id, bound); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("scope %q in version %d returned %v, want %q", tc.prefix, tc.version, err, tc.message)
		}
	}
}

func TestBackupResumesLegacyPreparedManifest(t *testing.T) {
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	source := fixtureStore(t, nil, false)
	for _, tc := range []struct {
		version int
		prefix  string
	}{
		{snapshotVersionWithMetadata, ""},
		{snapshotVersionWithSourcePrefix, "reports/"},
	} {
		manifest := snapshotManifest{
			Version: tc.version, ID: id, SourcePrefix: tc.prefix, StartedAt: start, FinishedAt: start, Objects: []snapshotEntry{},
		}
		body, err := encodeSnapshotManifest(manifest, nil)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "backup.db")
		checkpoint, err := openBackupCheckpoint(path, "fixture-bucket-pair")
		if err != nil {
			t.Fatal(err)
		}
		saveErr := checkpoint.saveInventory(manifest, nil, "", "")
		if saveErr == nil {
			saveErr = checkpoint.saveManifest(body)
		}
		closeErr := checkpoint.db.Close()
		if saveErr != nil || closeErr != nil {
			t.Fatalf("prepare old checkpoint: %v, close: %v", saveErr, closeErr)
		}
		checkpoint, err = openBackupCheckpoint(path, "fixture-bucket-pair")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = checkpoint.db.Close() })
		vault := fixtureStore(t, map[string]fixtureObject{
			manifestKey(id): {body: body, headers: http.Header{"Content-Type": {"application/json"}, "X-Amz-Server-Side-Encryption": {"AES256"}}},
		}, true)
		published, _, err := backup(t.Context(), source, vault, id, backupSelection{prefix: tc.prefix}, limits{objects: 1, bytes: 1}, checkpoint, nil, 1)
		if err != nil || published.Version != tc.version || published.SourceBucketSHA256 != "" || published.manifestSHA256 != digest(body) {
			t.Fatalf("resume version %d checkpoint: %+v, %v", tc.version, published, err)
		}
	}
}
