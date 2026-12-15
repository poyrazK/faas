package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBackupPlanCLI(t *testing.T) {
	t.Run("current", func(t *testing.T) { testBackupPlanCLI(t, false) })
	t.Run("as of", func(t *testing.T) { testBackupPlanCLI(t, true) })
}

func testBackupPlanCLI(t *testing.T, historical bool) {
	t.Helper()
	const prefix, key, body = "reports/", "reports/file +.csv", "data"
	const modified, asOf = "2026-11-26T00:00:00Z", "2026-11-26T01:00:00Z"
	var cutoff time.Time
	if historical {
		var err error
		cutoff, err = time.Parse(time.RFC3339, asOf)
		if err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	var changed bool
	var listings, sourceReads, vaultRequests, puts int
	vaultObjects := map[string][]byte{}
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		q := r.URL.Query()
		etag, version := `"original"`, "retained+/%"
		if changed {
			if historical {
				version = "replacement-version"
			} else {
				etag = `"changed"`
			}
		}
		switch {
		case strings.TrimSuffix(r.URL.Path, "/") == "/source" && r.Method == http.MethodGet:
			switch {
			case historical && q.Has("versioning"):
				_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
			case historical && q.Has("versions") && q.Get("prefix") == prefix:
				listings++
				_, _ = fmt.Fprintf(w, "<ListVersionsResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><Version><Key>%s</Key><VersionId>%s</VersionId><LastModified>%s</LastModified><ETag>%s</ETag><Size>%d</Size></Version></ListVersionsResult>",
					url.QueryEscape(key), version, modified, etag, len(body))
			case !historical && q.Get("list-type") == "2" && q.Get("prefix") == prefix:
				listings++
				_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><Contents><Key>%s</Key><LastModified>%s</LastModified><ETag>%s</ETag><Size>%d</Size></Contents></ListBucketResult>",
					url.QueryEscape(key), modified, etag, len(body))
			default:
				t.Errorf("unexpected source listing: %s", r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
		case r.URL.Path == "/source/"+key && r.Method == http.MethodGet:
			sourceReads++
			if r.Header.Get("If-Match") != etag || historical && q.Get("versionId") != version ||
				!historical && q.Has("versionId") {
				t.Errorf("unexpected source identity: %s, ETag validator %q", r.URL, r.Header.Get("If-Match"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if historical {
				w.Header().Set("X-Amz-Version-Id", version)
			}
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, body)
		case strings.HasPrefix(r.URL.Path, "/vault/"+snapshotPrefix):
			vaultRequests++
			path := strings.TrimPrefix(r.URL.Path, "/vault/")
			publishing := strings.HasSuffix(path, "/manifest.json")
			switch r.Method {
			case http.MethodGet:
				data, found := vaultObjects[path]
				if !found {
					writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
					return
				}
				if publishing {
					w.Header().Set("Content-Type", "application/json")
				} else {
					w.Header().Set("Content-Type", "text/plain")
				}
				w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
				_, _ = w.Write(data)
			case http.MethodPut:
				data, err := io.ReadAll(r.Body)
				if err != nil || vaultObjects[path] != nil || r.Header.Get("If-None-Match") != "*" ||
					r.Header.Get("X-Amz-Checksum-Sha256") != digest(data) {
					t.Errorf("unexpected vault write %q: %v", path, err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				vaultObjects[path] = data
				puts++
				if puts == 1 {
					writeRecoveryFixtureError(w, http.StatusInternalServerError, "InternalError")
				}
			default:
				t.Errorf("unexpected vault operation: %s %s", r.Method, r.URL)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected backup plan request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))

	dir := t.TempDir()
	planPath, otherPlanPath := filepath.Join(dir, "backup.json"), filepath.Join(dir, "updated.json")
	checkpointPath := filepath.Join(dir, "backup.db")
	sourceArgs := []string{"backup", "--primary-endpoint", primary, "--primary-bucket", "source"}
	selectionArgs := []string{"--prefix", prefix}
	if historical {
		selectionArgs = append(selectionArgs, "--as-of", asOf)
	}
	previewArgs := slices.Concat(sourceArgs, selectionArgs, []string{"--dry-run", "--save-plan", planPath})
	vaultArgs := []string{"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	replayArgs := slices.Concat(sourceArgs, vaultArgs, []string{"--from-plan", planPath, "--checkpoint", checkpointPath})
	checkError := func(args []string, want string) {
		t.Helper()
		if err := run(t.Context(), args, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
	checkNoTransfer := func() {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if sourceReads != 0 || vaultRequests != 0 {
			t.Fatalf("unexpected transfer activity: source reads=%d, vault requests=%d", sourceReads, vaultRequests)
		}
	}
	checkError(append(slices.Clone(sourceArgs), "--save-plan", planPath), "--save-plan requires --dry-run")
	var out bytes.Buffer
	if err := run(t.Context(), previewArgs, &out); err != nil {
		t.Fatalf("save backup plan: %v", err)
	}
	var report backupPreviewReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Plan != planPath || !report.AsOf.Equal(cutoff) ||
		report.Objects != 1 || report.Bytes != int64(len(body)) {
		t.Fatalf("unexpected saved plan preview %s: %v", out.Bytes(), err)
	}
	plan, err := readBackupPlan(planPath)
	if err != nil || *plan.SourcePrefix != prefix || !plan.AsOf.Equal(cutoff) {
		t.Fatalf("invalid saved plan %+v: %v", plan, err)
	}
	info, err := os.Stat(planPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("plan must be private: %v, %v", info, err)
	}
	if err := run(t.Context(), previewArgs, io.Discard); err != nil {
		t.Fatalf("repeat the same plan: %v", err)
	}
	checkError(append(slices.Clone(replayArgs), "--primary-bucket", "another"), "backup plan belongs to a different source bucket")
	checkError(append(slices.Clone(replayArgs), "--prefix", ""), "--from-plan cannot be combined with --prefix")
	checkError(append(slices.Clone(replayArgs), "--as-of", asOf), "--from-plan cannot be combined with --as-of")
	checkNoTransfer()

	mu.Lock()
	changed = true
	mu.Unlock()
	checkError(replayArgs, "source inventory differs from the backup plan")
	checkError(previewArgs, "backup plan path already contains a different record")
	checkNoTransfer()
	if err := run(t.Context(), append(slices.Clone(previewArgs), "--save-plan", otherPlanPath), io.Discard); err != nil {
		t.Fatalf("save updated inventory to a new plan: %v", err)
	}
	reused, err := readBackupPlan(planPath)
	if err != nil || reused.InventorySHA256 != plan.InventorySHA256 {
		t.Fatalf("original plan changed: %+v, %v", reused, err)
	}

	mu.Lock()
	changed = false
	mu.Unlock()
	checkError(replayArgs, "copy object 1 to vault")
	checkError(slices.Concat(sourceArgs, vaultArgs, selectionArgs, []string{"--checkpoint", checkpointPath}),
		"backup checkpoint requires the original --from-plan setting")
	checkError(append(slices.Clone(replayArgs), "--from-plan", otherPlanPath),
		"backup checkpoint requires the original --from-plan setting")
	out.Reset()
	if err := run(t.Context(), replayArgs, &out); err != nil {
		t.Fatalf("resume planned backup after lost object acknowledgment: %v", err)
	}
	var result recoveryReport
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Objects != 1 || result.Bytes != int64(len(body)) ||
		!result.AsOf.Equal(cutoff) || result.Prefix != prefix {
		t.Fatalf("unexpected backup from plan report %s: %v", out.Bytes(), err)
	}
	mu.Lock()
	previousListings := listings
	changed = true
	mu.Unlock()
	if err := run(t.Context(), replayArgs, io.Discard); err != nil {
		t.Fatalf("recover already-published backup from plan: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if puts != 2 || listings != previousListings || string(vaultObjects[snapshotObjectKey(result.SnapshotID, key)]) != body ||
		vaultObjects[manifestKey(result.SnapshotID)] == nil {
		t.Fatalf("planned retry changed the publication: puts=%d, listings=%d, previous listings=%d", puts, listings, previousListings)
	}
}
