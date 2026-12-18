package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type snapshotMultipartFixture struct {
	t                *testing.T
	body             []byte
	objects          map[string]fixtureObject
	parts            map[int]snapshotMultipartPart
	uploads          map[string]int
	partAttempts     map[int]int
	restoreAttempts  map[int]int
	rangeReads       int
	uploadPath       string
	restoreFirst     string
	losePartAck      bool
	interruptRestore bool
	competingCreate  bool
	sourceVersion    string
}

func (f *snapshotMultipartFixture) store(name string) store {
	return store{bucket: name, scopeSHA256: snapshotBucketScope(bucket{"https://multipart.fixture", "us-east-1", name}), Client: s3.New(s3.Options{
		BaseEndpoint: aws.String("https://multipart.fixture"),
		Region:       "us-east-1", UsePathStyle: true, RetryMaxAttempts: 1,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		Credentials:                credentials.NewStaticCredentialsProvider("example", "example", ""),
		HTTPClient:                 &http.Client{Transport: s3RoundTrip(f.request)},
	})}
}

func multipartFixtureResponse(status int, header http.Header, data []byte) (*http.Response, error) {
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{StatusCode: status, Header: header, ContentLength: int64(len(data)),
		Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func multipartFixtureXML(status int, body string) (*http.Response, error) {
	return multipartFixtureResponse(status, http.Header{"Content-Type": {"application/xml"}}, []byte(body))
}

func (f *snapshotMultipartFixture) request(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	key := r.URL.Path
	if f.sourceVersion != "" && strings.TrimSuffix(key, "/") == "/source" {
		switch {
		case q.Has("versioning"):
			return multipartFixtureXML(http.StatusOK, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
		case q.Has("versions"):
			return multipartFixtureXML(http.StatusOK, fmt.Sprintf(
				"<ListVersionsResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><Version><Key>large.dat</Key><VersionId>%s</VersionId><ETag>&quot;large&quot;</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Version></ListVersionsResult>",
				f.sourceVersion, len(f.body)))
		}
	}
	if q.Get("list-type") == "2" && strings.TrimSuffix(key, "/") == "/source" {
		return multipartFixtureXML(http.StatusOK, fmt.Sprintf(
			"<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><Contents><Key>large.dat</Key><ETag>&quot;large&quot;</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Contents></ListBucketResult>", len(f.body)))
	}
	if r.Method == http.MethodPost && q.Has("uploads") {
		if r.Header.Get("X-Amz-Checksum-Algorithm") != "SHA256" || r.Header.Get("X-Amz-Checksum-Type") != "COMPOSITE" ||
			r.Header.Get("Content-Type") != "text/plain" || r.Header.Get("X-Amz-Meta-Review") != "keep" ||
			strings.HasPrefix(key, "/vault/") && r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" {
			f.t.Errorf("unexpected multipart initiation headers for %s", key)
		}
		if strings.HasPrefix(key, "/target/") && f.restoreFirst != "" && f.objects["/target/"+f.restoreFirst].body == nil {
			f.t.Error("multipart upload started before the earlier single PUT finished")
		}
		f.uploads[key]++
		f.uploadPath, f.parts = key, make(map[int]snapshotMultipartPart)
		return multipartFixtureXML(http.StatusOK, "<InitiateMultipartUploadResult><UploadId>saved-upload</UploadId></InitiateMultipartUploadResult>")
	}
	if q.Has("uploadId") {
		return f.multipartRequest(r)
	}
	if r.Method == http.MethodPut && strings.HasPrefix(key, "/vault/") && strings.HasSuffix(key, "/manifest.json") {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("If-None-Match") != "*" {
			f.t.Fatalf("invalid manifest write: %v", err)
		}
		f.objects[key] = fixtureObject{body: body, headers: r.Header.Clone()}
		return multipartFixtureResponse(http.StatusOK, nil, nil)
	}
	if r.Method == http.MethodPut && strings.HasPrefix(key, "/target/") {
		if _, exists := f.objects[key]; exists {
			return multipartFixtureXML(http.StatusPreconditionFailed, "<Error><Code>PreconditionFailed</Code></Error>")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("If-None-Match") != "*" {
			f.t.Errorf("invalid single PUT for %s: %v", key, err)
			return multipartFixtureResponse(http.StatusBadRequest, nil, nil)
		}
		f.objects[key] = fixtureObject{body: body, headers: r.Header.Clone()}
		return multipartFixtureResponse(http.StatusOK, nil, nil)
	}
	object, exists := f.objects[key]
	if !exists {
		return multipartFixtureXML(http.StatusNotFound, "<Error><Code>NoSuchKey</Code></Error>")
	}
	headers := object.headers.Clone()
	headers.Set("Content-Length", strconv.Itoa(len(object.body)))
	headers.Set("ETag", `"large"`)
	if strings.HasPrefix(key, "/source/") && f.sourceVersion != "" {
		if q.Get("versionId") != f.sourceVersion {
			f.t.Fatalf("multipart source request did not pin %q: %s %s", f.sourceVersion, r.Method, r.URL)
		}
		headers.Set("X-Amz-Version-Id", f.sourceVersion)
	}
	if r.Method == http.MethodHead {
		return multipartFixtureResponse(http.StatusOK, headers, nil)
	}
	if r.Method != http.MethodGet {
		f.t.Fatalf("unexpected object request %s %s", r.Method, r.URL)
	}
	if len(object.body) <= 64<<20 {
		return multipartFixtureResponse(http.StatusOK, headers, object.body)
	}
	f.rangeReads++
	var start, end int
	if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil ||
		start < 0 || end < start || end >= len(object.body) || int64(end-start+1) > snapshotPartBytes ||
		r.Header.Get("If-Match") != `"large"` {
		f.t.Fatalf("invalid pinned range read %q: %v", r.Header.Get("Range"), err)
	}
	headers.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(object.body)))
	headers.Set("Content-Length", strconv.Itoa(end-start+1))
	return multipartFixtureResponse(http.StatusPartialContent, headers, object.body[start:end+1])
}

func (f *snapshotMultipartFixture) multipartRequest(r *http.Request) (*http.Response, error) {
	key := r.URL.Path
	if key != f.uploadPath || r.URL.Query().Get("uploadId") != "saved-upload" {
		f.t.Fatalf("unexpected multipart identity %s", r.URL)
	}
	switch r.Method {
	case http.MethodPut:
		number, err := strconv.Atoi(r.URL.Query().Get("partNumber"))
		start := int64(number-1) * snapshotPartBytes
		if err != nil || start < 0 || start >= int64(len(f.body)) {
			f.t.Fatalf("unexpected part number %d, %v", number, err)
		}
		expected := f.body[start:min(start+snapshotPartBytes, int64(len(f.body)))]
		hash := sha256.New()
		length, err := io.Copy(hash, r.Body)
		sum := base64.StdEncoding.EncodeToString(hash.Sum(nil))
		if err != nil || length != int64(len(expected)) || sum != digest(expected) ||
			r.Header.Get("X-Amz-Checksum-Sha256") != sum {
			f.t.Fatalf("invalid payload or SHA-256 for part %d: %v", number, err)
		}
		part := snapshotMultipartPart{ETag: fmt.Sprintf(`"part-%d"`, number), SHA256: sum}
		if strings.HasPrefix(key, "/target/") && f.restoreAttempts != nil {
			f.restoreAttempts[number]++
			if number == 3 && f.interruptRestore {
				f.interruptRestore = false
				return multipartFixtureXML(http.StatusServiceUnavailable, "<Error><Code>ServiceUnavailable</Code></Error>")
			}
		}
		f.parts[number] = part
		if strings.HasPrefix(key, "/vault/") {
			f.partAttempts[number]++
			if number == 2 && f.losePartAck {
				f.losePartAck = false
				return multipartFixtureXML(http.StatusInternalServerError, "<Error><Code>InternalError</Code></Error>")
			}
		}
		return multipartFixtureResponse(http.StatusOK, http.Header{"Etag": {part.ETag}, "X-Amz-Checksum-Sha256": {sum}}, nil)
	case http.MethodGet:
		var xmlBody strings.Builder
		_, _ = io.WriteString(&xmlBody, "<ListPartsResult><IsTruncated>false</IsTruncated>")
		for number := 1; number <= len(f.parts); number++ {
			part := f.parts[number]
			_, _ = fmt.Fprintf(&xmlBody, "<Part><PartNumber>%d</PartNumber><ETag>%s</ETag><Size>%d</Size><ChecksumSHA256>%s</ChecksumSHA256></Part>",
				number, part.ETag, snapshotPartSize(int64(len(f.body)), int32(number)), part.SHA256)
		}
		_, _ = io.WriteString(&xmlBody, "</ListPartsResult>")
		return multipartFixtureXML(http.StatusOK, xmlBody.String())
	case http.MethodPost:
		var request struct {
			Parts []struct {
				Number int    `xml:"PartNumber"`
				ETag   string `xml:"ETag"`
				SHA256 string `xml:"ChecksumSHA256"`
			} `xml:"Part"`
		}
		if err := xml.NewDecoder(r.Body).Decode(&request); err != nil ||
			len(request.Parts) != 5 || r.Header.Get("If-None-Match") != "*" ||
			r.Header.Get("X-Amz-Mp-Object-Size") != strconv.Itoa(len(f.body)) {
			f.t.Fatalf("invalid create-only completion: %v", err)
		}
		for i, part := range request.Parts {
			if saved := f.parts[i+1]; part.Number != i+1 || part.ETag != saved.ETag || part.SHA256 != saved.SHA256 {
				f.t.Fatalf("completion did not use the confirmed part %d", i+1)
			}
		}
		if f.competingCreate && strings.HasPrefix(key, "/target/") {
			f.objects[key] = fixtureObject{body: []byte("competing"), headers: http.Header{"Content-Type": {"text/plain"}}}
			return multipartFixtureXML(http.StatusPreconditionFailed, "<Error><Code>PreconditionFailed</Code></Error>")
		}
		headers := http.Header{"Content-Type": {"text/plain"}, "X-Amz-Meta-Review": {"keep"}}
		if strings.HasPrefix(key, "/vault/") {
			headers.Set("X-Amz-Server-Side-Encryption", "AES256")
		}
		f.objects[key] = fixtureObject{body: f.body, headers: headers}
		return multipartFixtureXML(http.StatusOK, "<CompleteMultipartUploadResult><ETag>&quot;large&quot;</ETag></CompleteMultipartUploadResult>")
	case http.MethodDelete:
		return multipartFixtureResponse(http.StatusNoContent, nil, nil)
	default:
		f.t.Fatalf("unexpected multipart operation %s", r.Method)
		return nil, nil
	}
}

func TestSnapshotMultipartBackupResumeAndRestore(t *testing.T) {
	t.Run("current", func(t *testing.T) { testSnapshotMultipartBackupResumeAndRestore(t, backupSelection{}, "") })
	t.Run("as of", func(t *testing.T) {
		at := time.Date(2026, 11, 26, 1, 0, 0, 0, time.UTC)
		testSnapshotMultipartBackupResumeAndRestore(t, backupSelection{asOf: at}, "pin+/=%")
	})
}

func testSnapshotMultipartBackupResumeAndRestore(t *testing.T, backupSource backupSelection, sourceVersion string) {
	t.Helper()
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	body := make([]byte, 65<<20)
	for offset := range body {
		body[offset] = byte((int64(offset)/snapshotPartBytes + int64(offset)%251) % 256)
	}
	f := snapshotMultipartFixture{
		t: t, body: body, losePartAck: true, sourceVersion: sourceVersion,
		objects: map[string]fixtureObject{
			"/source/large.dat": {body: body, headers: http.Header{"Content-Type": {"text/plain"}, "X-Amz-Meta-Review": {"keep"}}},
		},
		uploads: make(map[string]int), partAttempts: make(map[int]int),
	}
	source, vault, target := f.store("source"), f.store("vault"), f.store("target")
	path := filepath.Join(t.TempDir(), "backup.db")
	bound := limits{objects: 1, bytes: int64(len(body))}
	c, err := openBackupCheckpoint(path, "fixture-bucket-scope")
	if err != nil {
		t.Fatal(err)
	}
	_, _, backupErr := backup(t.Context(), source, vault, id, backupSource, bound, c, nil, 4)
	if err := c.db.Close(); err != nil {
		t.Fatal(err)
	}
	if backupErr == nil || !strings.Contains(backupErr.Error(), "save part 2") {
		t.Fatalf("expected lost part acknowledgment, got %v", backupErr)
	}
	c, err = openBackupCheckpoint(path, "fixture-bucket-scope")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.db.Close() }()
	if c.multipart == nil || len(c.multipart.Parts) != 1 || c.state.SnapshotID != id {
		t.Fatalf("checkpoint did not retain the acknowledged first part: %+v", c.multipart)
	}
	if manifest, size, err := backup(t.Context(), source, vault, id, backupSource, bound, c, nil, 4); err != nil ||
		len(manifest.Objects) != 1 || size != int64(len(body)) || manifest.Objects[0].SourceVersionID != sourceVersion {
		t.Fatalf("resume multipart backup: objects=%d bytes=%d %v", len(manifest.Objects), size, err)
	}
	if c.multipart != nil || f.uploads["/vault/"+snapshotObjectKey(id, "large.dat")] != 1 {
		t.Fatal("backup opened a second upload or retained multipart progress after verification")
	}
	for number := 1; number <= 5; number++ {
		if f.partAttempts[number] != 1 {
			t.Fatalf("vault part %d was uploaded %d times", number, f.partAttempts[number])
		}
	}
	f.objects["/vault/"+snapshotObjectKey(id, "large.dat")].headers.Set("X-Amz-Version-Id", "vault-version")
	audit, err := openVerifyCheckpoint(filepath.Join(t.TempDir(), "verify.db"), "fixture-vault-scope", id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = audit.db.Close() }()
	verification := snapshotVerificationReport{recoveryReport: recoveryReport{SnapshotID: id}}
	if err := verifySnapshot(t.Context(), vault, nil, bound, &verification, audit, snapshotManifestChecks{}, 1); err != nil || !verification.Verified || verification.Bytes != int64(len(body)) {
		t.Fatalf("verify large snapshot: %+v %v", verification, err)
	}
	reads := f.rangeReads
	resumedAudit := snapshotVerificationReport{recoveryReport: recoveryReport{SnapshotID: id}}
	if err := verifySnapshot(t.Context(), vault, nil, bound, &resumedAudit, audit, snapshotManifestChecks{}, 1); err != nil ||
		!resumedAudit.Verified || resumedAudit.ReusedObjects != 1 || resumedAudit.ReusedBytes != int64(len(body)) ||
		f.rangeReads != reads {
		t.Fatalf("verification did not reuse the checked multipart version: %+v %v", resumedAudit, err)
	}

	f.competingCreate = true
	if _, _, err := restore(t.Context(), vault, target, id, restoreSelection{}, bound, nil, nil, snapshotManifestChecks{}, 4); err == nil || !strings.Contains(err.Error(), "PreconditionFailed") ||
		string(f.objects["/target/large.dat"].body) != "competing" {
		t.Fatalf("conditional completion did not preserve the competing object: %v", err)
	}
	delete(f.objects, "/target/large.dat")
	f.competingCreate = false
	const before, after, smallBody = "before.txt", "after.txt", "small"
	const destinationPrefix = "recovery/"
	selection := restoreSelection{destinationPrefix: destinationPrefix}
	f.restoreFirst = destinationPrefix + before
	manifestPath := "/vault/" + manifestKey(id)
	originalManifest := f.objects[manifestPath]
	mixed, err := decodeSnapshotManifest(originalManifest.body, nil)
	if err != nil {
		t.Fatal(err)
	}
	small := fixtureObject{body: []byte(smallBody), headers: http.Header{
		"Content-Type": {"text/plain"}, "X-Amz-Meta-Review": {"keep"},
	}}
	smallMetadata := snapshotMetadataDigest(&s3.GetObjectOutput{
		ContentType: aws.String("text/plain"), Metadata: map[string]string{"review": "keep"},
	})
	smallEntry := func(key string) snapshotEntry {
		return snapshotEntry{Key: key, Bytes: int64(len(smallBody)), SHA256: digest(small.body),
			MetadataSHA256: smallMetadata, SourceVersionID: sourceVersion}
	}
	mixed.Objects = append([]snapshotEntry{smallEntry(before)}, mixed.Objects[0], smallEntry(after))
	originalManifest.body, err = encodeSnapshotManifest(mixed, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.objects[manifestPath] = originalManifest
	f.objects["/vault/"+snapshotObjectKey(id, before)] = small
	f.objects["/vault/"+snapshotObjectKey(id, after)] = small
	bound.objects = len(mixed.Objects)
	bound.bytes += 2 * int64(len(smallBody))
	f.restoreAttempts = make(map[int]int)
	f.interruptRestore = true
	restorePath := filepath.Join(t.TempDir(), "restore.db")
	restoreScope := snapshotBucketScope(
		bucket{endpoint: "https://target.fixture", name: "target", region: "us-east-1"},
		bucket{endpoint: "https://vault.fixture", name: "vault", region: "us-east-1"},
	)
	r, err := openRestoreCheckpoint(restorePath, restoreScope, id, selection)
	if err != nil {
		t.Fatal(err)
	}
	_, _, restoreErr := restore(t.Context(), vault, target, id, selection, bound, nil, r, snapshotManifestChecks{}, 4)
	if err := r.db.Close(); err != nil {
		t.Fatal(err)
	}
	if restoreErr == nil || !strings.Contains(restoreErr.Error(), "save part 3") {
		t.Fatalf("expected restore to stop after two confirmed parts: %v", restoreErr)
	}
	if string(f.objects["/target/"+destinationPrefix+before].body) != smallBody || f.objects["/target/"+destinationPrefix+after].body != nil {
		t.Fatal("an interrupted multipart restore did not preserve manifest transfer order")
	}
	if unexpected, err := openRestoreCheckpoint(restorePath, "different-restore-bucket-scope", id, selection); err == nil {
		_ = unexpected.db.Close()
		t.Fatal("restore checkpoint accepted a different target")
	} else if !strings.Contains(err.Error(), "different vault or restore bucket") {
		t.Fatalf("unexpected error opening restore checkpoint for a different target: %v", err)
	}
	r, err = openRestoreCheckpoint(restorePath, restoreScope, id, selection)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.db.Close() }()
	if r.multipart == nil || r.multipart.Key != destinationPrefix+"large.dat" ||
		len(r.multipart.Parts) != 2 || r.state.ManifestSHA256 != digest(originalManifest.body) {
		t.Fatalf("restore checkpoint lost confirmed parts or the manifest digest: %+v", r.multipart)
	}
	attempts := maps.Clone(f.restoreAttempts)
	altered := originalManifest
	altered.body = append(bytes.Clone(originalManifest.body), '\n')
	f.objects[manifestPath] = altered
	if _, _, err := restore(t.Context(), vault, target, id, selection, bound, nil, r, snapshotManifestChecks{}, 4); err == nil || !strings.Contains(err.Error(), "vault manifest changed") ||
		!maps.Equal(attempts, f.restoreAttempts) {
		t.Fatalf("a byte-level change to the manifest did not block retry before part uploads: %v", err)
	}
	f.objects[manifestPath] = originalManifest
	preflight := &restorePreflightReport{}
	if n, size, err := restore(t.Context(), vault, target, id, selection, bound, preflight, r, snapshotManifestChecks{}, 4); err != nil || n != 3 ||
		size != bound.bytes || !preflight.Ready || preflight.Missing != 2 || preflight.Matching != 1 {
		t.Fatalf("restore multipart snapshot: objects=%d bytes=%d preflight=%+v error=%v", n, size, preflight, err)
	}
	for number := 1; number <= 5; number++ {
		want := 1
		if number <= 2 {
			want = 0
		}
		if got := f.restoreAttempts[number] - attempts[number]; got != want {
			t.Fatalf("restore retry uploaded part %d %d times, want %d", number, got, want)
		}
	}
	if r.multipart != nil || f.uploads["/target/"+destinationPrefix+"large.dat"] != 1 {
		t.Fatal("restore retry opened another upload or retained its completed slot")
	}
	restored := f.objects["/target/"+destinationPrefix+"large.dat"]
	if !bytes.Equal(restored.body, body) || restored.headers.Get("X-Amz-Meta-Review") != "keep" {
		t.Fatal("multipart restore did not preserve bytes and metadata")
	}
	if string(f.objects["/target/"+destinationPrefix+after].body) != smallBody {
		t.Fatal("restore did not complete its single PUT after resuming the multipart upload")
	}
	destinationAudit := snapshotVerificationReport{recoveryReport: recoveryReport{SnapshotID: id}}
	beforeAudit := f.rangeReads
	if _, err := verifyRestore(t.Context(), vault, target, selection, bound, &destinationAudit, snapshotManifestChecks{}, restoreAuditOptions{workers: 4}); err != nil ||
		!destinationAudit.Verified || destinationAudit.Objects != 3 || destinationAudit.Bytes != bound.bytes ||
		f.rangeReads-beforeAudit != 5 {
		t.Fatalf("verify mapped destination including its multipart object: %+v, range reads=%d, %v",
			destinationAudit, f.rangeReads-beforeAudit, err)
	}
}
