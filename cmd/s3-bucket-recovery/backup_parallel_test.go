package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestBackupParallelPublication(t *testing.T) {
	const etag = `"source"`
	for _, tc := range []struct {
		name, wantError, prefix string
		sourceChanged, lost     bool
	}{
		{name: "ordered manifest with out-of-order transfers"},
		{name: "scoped backup and checkpoint", prefix: "reports +/"},
		{name: "source drift prevents publication", sourceChanged: true, wantError: "source inventory changed during backup"},
		{name: "retry after lost object acknowledgment", lost: true, wantError: "InternalError"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, second := tc.prefix+"a-first", tc.prefix+"z-second"
			keys := []string{first, second}
			sourceBodies := map[string]string{first: "first", second: "second"}
			listedKeys := slices.Clone(keys)
			if tc.prefix != "" {
				const outside = "other/a-first"
				listedKeys = append(listedKeys, outside)
				sourceBodies[outside] = "outside the selected prefix and byte limit"
			}
			vaultNames := make(map[string]string)
			for _, key := range keys {
				vaultNames[path.Base(snapshotObjectKey("", key))] = key
			}
			firstStarted, secondVerified := make(chan struct{}), make(chan struct{})
			var parallel atomic.Bool
			var requests atomic.Int32
			parallel.Store(true)
			var mu sync.Mutex
			vaultObjects := make(map[string]fixtureObject)
			puts := make(map[string]int)
			var copyOrder []string
			var published []byte
			sourceLists, manifestWrites := 0, 0
			primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Query().Get("list-type") == "2" && strings.TrimSuffix(r.URL.Path, "/") == "/source" {
					prefix := r.URL.Query().Get("prefix")
					if prefix != tc.prefix {
						t.Errorf("inventory prefix = %q, want %q", prefix, tc.prefix)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					mu.Lock()
					sourceLists++
					final := parallel.Load() && sourceLists == 2
					if final && !slices.Equal(copyOrder, []string{second, first}) {
						t.Errorf("final inventory started before both copies verified: %v", copyOrder)
					}
					mu.Unlock()
					_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
					for _, key := range listedKeys {
						if !strings.HasPrefix(key, prefix) {
							continue
						}
						current := etag
						if final && tc.sourceChanged && key == second {
							current = `"changed"`
						}
						_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key><ETag>%s</ETag><Size>%d</Size><LastModified>2026-11-26T00:00:00Z</LastModified></Contents>",
							url.QueryEscape(key), current, len(sourceBodies[key]))
					}
					_, _ = io.WriteString(w, "</ListBucketResult>")
					return
				}
				if key, ok := strings.CutPrefix(r.URL.Path, "/source/"); ok && sourceBodies[key] != "" && r.Method == http.MethodGet {
					if r.Header.Get("If-Match") != etag {
						t.Errorf("source read for %q did not use the inventory ETag", key)
						writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
						return
					}
					if parallel.Load() {
						var ready <-chan struct{}
						if key == first {
							close(firstStarted)
							ready = secondVerified
						} else {
							ready = firstStarted
						}
						select {
						case <-ready:
						case <-r.Context().Done():
							return
						}
					}
					w.Header().Set("ETag", etag)
					w.Header().Set("Content-Type", "text/plain")
					w.Header().Set("X-Amz-Meta-Source", key)
					_, _ = io.WriteString(w, sourceBodies[key])
					return
				}

				key, inVault := strings.CutPrefix(r.URL.Path, "/vault/")
				if !inVault || !strings.HasPrefix(key, snapshotPrefix) {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				original := vaultNames[path.Base(key)]
				switch r.Method {
				case http.MethodGet:
					stored, exists := vaultObjects[key]
					if !exists {
						writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
						return
					}
					w.Header().Set("Content-Type", stored.headers.Get("Content-Type"))
					if source := stored.headers.Get("X-Amz-Meta-Source"); source != "" {
						w.Header().Set("X-Amz-Meta-Source", source)
					}
					w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
					_, _ = w.Write(stored.body)
					if parallel.Load() && original != "" {
						copyOrder = append(copyOrder, original)
						if original == second {
							close(secondVerified)
						}
					}
				case http.MethodPut:
					body, err := io.ReadAll(r.Body)
					if err != nil || r.Header.Get("If-None-Match") != "*" ||
						r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" ||
						r.Header.Get("X-Amz-Checksum-Sha256") != digest(body) {
						t.Errorf("invalid create-only vault write: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if _, exists := vaultObjects[key]; exists {
						t.Errorf("backup tried to rewrite verified vault object %q", key)
						writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
						return
					}
					if strings.HasSuffix(key, "/manifest.json") {
						manifestWrites++
						published = body
					} else if string(body) != sourceBodies[original] || r.Header.Get("X-Amz-Meta-Source") != original {
						t.Errorf("vault copy has wrong bytes or metadata for %q", original)
					} else {
						puts[original]++
					}
					vaultObjects[key] = fixtureObject{body: body, headers: r.Header.Clone()}
					if tc.lost && parallel.Load() && original == first {
						writeRecoveryFixtureError(w, http.StatusInternalServerError, "InternalError")
					}
				default:
					t.Errorf("unexpected vault method %s", r.Method)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))

			args := []string{
				"backup", "--workers", "2", "--timeout", "5s", "--checkpoint", filepath.Join(t.TempDir(), "backup.db"),
				"--primary-endpoint", primary, "--primary-bucket", "source", "--vault-endpoint", vault,
				"--vault-region", "us-east-1", "--vault-bucket", "vault",
			}
			if tc.prefix != "" {
				args = append(args, "--prefix", tc.prefix, "--max-objects", "2", "--max-bytes", "11")
			}
			var out bytes.Buffer
			err := run(t.Context(), args, &out)
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) || tc.wantError == "" && err != nil {
				t.Fatalf("backup returned %v, expected %q", err, tc.wantError)
			}
			parallel.Store(false)
			mu.Lock()
			attempted := manifestWrites
			mu.Unlock()
			if tc.wantError != "" && attempted != 0 {
				t.Fatal("failed backup published a manifest")
			}
			if tc.sourceChanged {
				return
			}
			if tc.lost {
				if err := run(t.Context(), append(slices.Clone(args), "--workers", "1"), &out); err != nil {
					t.Fatalf("retry parallel checkpoint with one worker: %v", err)
				}
			}
			var report recoveryReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Objects != len(keys) || report.Prefix != tc.prefix {
				t.Fatalf("invalid backup report %s: %v", out.Bytes(), err)
			}
			if tc.prefix != "" {
				before := requests.Load()
				for _, changedPrefix := range []string{"", tc.prefix + "nested/"} {
					err := run(t.Context(), append(slices.Clone(args), "--prefix", changedPrefix), io.Discard)
					if err == nil || !strings.Contains(err.Error(), "different source prefix") || requests.Load() != before {
						t.Fatalf("checkpoint accepted prefix %q or made requests: %v", changedPrefix, err)
					}
				}
				if err := run(t.Context(), args, io.Discard); err != nil {
					t.Fatalf("resume scoped checkpoint: %v", err)
				}
				out.Reset()
				verify := []string{"verify-snapshot", "--snapshot", report.SnapshotID,
					"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
				if err := run(t.Context(), verify, &out); err != nil {
					t.Fatalf("verify scoped snapshot: %v", err)
				}
				var verified snapshotVerificationReport
				if err := json.Unmarshal(out.Bytes(), &verified); err != nil || !verified.Verified ||
					!verified.MetadataInManifest || verified.SourcePrefix != tc.prefix || verified.Objects != len(keys) {
					t.Fatalf("invalid verification report %s: %v", out.Bytes(), err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			manifest, err := decodeSnapshotManifest(published, nil)
			wantScope := snapshotBucketScope(bucket{primary, "us-east-1", "source"})
			if err != nil || manifest.ID != report.SnapshotID || len(manifest.Objects) != len(keys) || manifestWrites != 1 ||
				manifest.Version != snapshotVersionWithSourceBucket || manifest.SourcePrefix != tc.prefix || manifest.SourceBucketSHA256 != wantScope {
				t.Fatalf("invalid published manifest: %+v, %v", manifest, err)
			}
			for i, entry := range manifest.Objects {
				want := keys[i]
				if entry.Key != want || entry.SHA256 != digest([]byte(sourceBodies[want])) || puts[want] != 1 {
					t.Fatalf("backup reordered or rewrote object %q: entry=%+v puts=%v", want, entry, puts)
				}
			}
		})
	}
}
