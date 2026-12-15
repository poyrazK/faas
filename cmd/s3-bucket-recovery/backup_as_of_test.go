package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBackupAsOfCLI(t *testing.T) {
	const prefix, key, deleted = "reports/", "reports/a +.csv", "reports/z.csv"
	const version, versionCursor, body, etag = "retained+/=%", "current+/%", "old", `"same-etag"`
	const before, cutoff, after = "2026-11-26T00:00:00Z", "2026-11-26T01:00:00Z", "2026-11-26T02:00:00Z"
	const encodedKey = "reports%2Fa%20%2B.csv"
	at, err := time.Parse(time.RFC3339, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	versionXML := func(key, id, modified string) string {
		return fmt.Sprintf("<Version><Key>%s</Key><VersionId>%s</VersionId><LastModified>%s</LastModified><ETag>%s</ETag><Size>%d</Size></Version>",
			url.QueryEscape(key), id, modified, etag, len(body))
	}
	var mu sync.Mutex
	mode := "suspended"
	var sourceReads, manifestWrites int
	vaultObjects := map[string][]byte{}
	var restored string
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		switch {
		case strings.TrimSuffix(r.URL.Path, "/") == "/source" && q.Has("versioning"):
			status := "Enabled"
			if mode == "suspended" {
				status = "Suspended"
			}
			_, _ = fmt.Fprintf(w, "<VersioningConfiguration><Status>%s</Status></VersioningConfiguration>", status)
		case strings.TrimSuffix(r.URL.Path, "/") == "/source" && q.Has("versions"):
			if q.Get("encoding-type") != "url" || q.Get("prefix") != prefix {
				t.Errorf("unexpected version listing query %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if q.Get("key-marker") == "" {
				nextVersion := versionCursor
				if mode == "incomplete cursor" {
					nextVersion = ""
				}
				_, _ = fmt.Fprintf(w, "<ListVersionsResult><IsTruncated>true</IsTruncated><EncodingType>url</EncodingType><NextKeyMarker>%s</NextKeyMarker><NextVersionIdMarker>%s</NextVersionIdMarker>%s</ListVersionsResult>",
					encodedKey, nextVersion, versionXML(key, versionCursor, after))
				return
			}
			if q.Get("key-marker") != key || q.Get("version-id-marker") != versionCursor {
				t.Errorf("unexpected continuation %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, "<ListVersionsResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			if mode != "history changed" || sourceReads == 0 {
				retainedVersion := version
				if mode == "null version" {
					retainedVersion = "null"
				}
				_, _ = io.WriteString(w, versionXML(key, retainedVersion, cutoff))
			}
			if mode == "ambiguous" {
				_, _ = io.WriteString(w, versionXML(key, "same-timestamp", cutoff))
			}
			_, _ = io.WriteString(w, versionXML(key, "earlier", before))
			_, _ = io.WriteString(w, versionXML(deleted, "old-deleted-data", before))
			_, _ = fmt.Fprintf(w, "<DeleteMarker><Key>%s</Key><VersionId>delete-marker</VersionId><LastModified>%s</LastModified></DeleteMarker></ListVersionsResult>",
				url.QueryEscape(deleted), cutoff)
		case r.URL.Path == "/source/"+key && r.Method == http.MethodGet:
			sourceReads++
			if q.Get("versionId") != version || r.Header.Get("If-Match") != etag {
				t.Errorf("unpinned source read %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if mode == "missing" {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchVersion")
				return
			}
			readVersion := version
			if mode == "mismatched" {
				readVersion = versionCursor
			}
			w.Header().Set("X-Amz-Version-Id", readVersion)
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, body)
		case strings.HasPrefix(r.URL.Path, "/vault/"):
			path := strings.TrimPrefix(r.URL.Path, "/vault/")
			switch r.Method {
			case http.MethodGet:
				data, ok := vaultObjects[path]
				if !ok {
					writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
					return
				}
				contentType := "text/plain"
				if strings.HasSuffix(path, "/manifest.json") {
					contentType = "application/json"
				}
				w.Header().Set("Content-Type", contentType)
				w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
				_, _ = w.Write(data)
			case http.MethodPut:
				data, err := io.ReadAll(r.Body)
				if err != nil || r.Header.Get("If-None-Match") != "*" || vaultObjects[path] != nil {
					t.Errorf("unexpected vault write %s: %v", r.URL, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				vaultObjects[path] = data
				if strings.HasSuffix(path, "/manifest.json") {
					manifestWrites++
				}
			default:
				t.Errorf("unexpected vault request %s %s", r.Method, r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
		case r.URL.Path == "/target/"+key && r.Method == http.MethodPut:
			data, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("unexpected restore write: %v", err)
			}
			restored = string(data)
		case r.URL.Path == "/target/"+key && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, restored)
		default:
			t.Errorf("unexpected recovery request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	path := filepath.Join(t.TempDir(), "backup.db")
	vaultArgs := []string{"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	args := slices.Concat([]string{"backup", "--primary-endpoint", primary, "--primary-bucket", "source",
		"--as-of", cutoff, "--prefix", prefix, "--checkpoint", path, "--max-objects", "1", "--max-bytes", "3"}, vaultArgs)
	for _, tc := range []struct {
		mode, wantError string
	}{
		{"suspended", "requires an Enabled versioned source bucket"},
		{"incomplete cursor", "invalid version listing cursor"},
		{"null version", "mutable null version"},
		{"ambiguous", "ambiguous history"},
		{"missing", "NoSuchVersion"},
		{"mismatched", "object response length or identity disagrees"},
		{"history changed", "source inventory changed during backup"},
	} {
		mu.Lock()
		mode, sourceReads = tc.mode, 0
		mu.Unlock()
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), tc.wantError) {
			t.Fatalf("backup with %s: got %v, want %q", tc.mode, err, tc.wantError)
		}
		mu.Lock()
		writes := manifestWrites
		mu.Unlock()
		if writes != 0 {
			t.Fatalf("backup with %s published a manifest", tc.mode)
		}
	}
	if err := run(t.Context(), append(slices.Clone(args), "--as-of", before), io.Discard); err == nil ||
		!strings.Contains(err.Error(), "requires the original --as-of setting") {
		t.Fatalf("changed checkpoint cutoff: %v", err)
	}
	mu.Lock()
	mode = "ready"
	mu.Unlock()
	var out bytes.Buffer
	if err := run(t.Context(), args, &out); err != nil {
		t.Fatalf("resume as-of backup: %v", err)
	}
	var report recoveryReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.AsOf.Equal(at) ||
		report.Objects != 1 || report.Bytes != int64(len(body)) || !validSnapshotID(report.SnapshotID) {
		t.Fatalf("unexpected backup report %s: %v", out.Bytes(), err)
	}
	out.Reset()
	verifyArgs := slices.Concat([]string{"verify-snapshot", "--snapshot", report.SnapshotID}, vaultArgs)
	if err := run(t.Context(), verifyArgs, &out); err != nil {
		t.Fatalf("verify as-of backup: %v", err)
	}
	var verification snapshotVerificationReport
	if err := json.Unmarshal(out.Bytes(), &verification); err != nil || !verification.Verified || !verification.AsOf.Equal(at) {
		t.Fatalf("unexpected verification report %s: %v", out.Bytes(), err)
	}
	restoreArgs := slices.Concat([]string{"restore", "--snapshot", report.SnapshotID,
		"--primary-endpoint", primary, "--primary-bucket", "target"}, vaultArgs)
	if err := run(t.Context(), restoreArgs, io.Discard); err != nil {
		t.Fatalf("restore as-of backup: %v", err)
	}
	mu.Lock()
	manifest, err := decodeSnapshotManifest(vaultObjects[manifestKey(report.SnapshotID)], nil)
	got, writes := restored, manifestWrites
	mu.Unlock()
	if err != nil || manifest.Version != snapshotVersionWithAsOf || !manifest.AsOf.Equal(at) ||
		len(manifest.Objects) != 1 || manifest.Objects[0].Key != key || manifest.Objects[0].SourceVersionID != version ||
		got != body || writes != 1 {
		t.Fatalf("unexpected published backup %+v, restore=%q, manifest writes=%d: %v", manifest, got, writes, err)
	}
}
