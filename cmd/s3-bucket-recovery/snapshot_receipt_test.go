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
	"sync/atomic"
	"testing"
	"time"
)

func TestSnapshotReceiptRecoveryCLI(t *testing.T) {
	const id, olderID = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "BBBBBBBBBBBBBBBBBBBBBBBBBB"
	const objectKey, data = "file", "data"
	signer, _, publicKeyPath := writeSnapshotTestKeys(t)
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	finish := start.Add(time.Hour)
	manifest := snapshotManifest{
		Version: snapshotVersionBytesOnly, ID: id, StartedAt: start, FinishedAt: finish,
		Objects: []snapshotEntry{{Key: objectKey, Bytes: int64(len(data)), SHA256: digest([]byte(data))}},
	}
	body, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}
	manifest.ID, manifest.FinishedAt = olderID, start
	older, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, errorMessage string
		body               []byte
	}{
		{name: "matching receipt", body: body},
		{name: "published manifest missing", errorMessage: "NoSuchKey"},
		{name: "different vault bytes with valid signature", body: append(bytes.Clone(body), '\n'), errorMessage: "does not match the backup receipt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifestReads, objectReads, targetCalls, puts, olderReads atomic.Int32
			primaryEndpoint, vaultEndpoint := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/vault", "/vault/":
					if r.URL.Query().Get("list-type") != "2" {
						t.Errorf("unexpected bucket request %s", r.URL)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType><CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes></ListBucketResult>",
						url.PathEscape(snapshotPrefix+olderID+"/"))
				case "/vault/" + manifestKey(olderID):
					olderReads.Add(1)
					_, _ = w.Write(older)
				case "/vault/" + manifestKey(id):
					manifestReads.Add(1)
					if tc.body == nil {
						w.Header().Set("Content-Type", "application/xml")
						w.WriteHeader(http.StatusNotFound)
						_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
						return
					}
					_, _ = w.Write(tc.body)
				case "/vault/" + snapshotObjectKey(id, objectKey):
					objectReads.Add(1)
					_, _ = io.WriteString(w, data)
				case "/target/" + objectKey:
					targetCalls.Add(1)
					switch r.Method {
					case http.MethodGet:
						_, _ = io.WriteString(w, data)
					case http.MethodPut:
						got, err := io.ReadAll(r.Body)
						if err != nil || string(got) != data || r.Header.Get("If-None-Match") != "*" {
							t.Errorf("unexpected restore write %q: %v", got, err)
						}
						puts.Add(1)
					default:
						t.Errorf("unexpected target method %s", r.Method)
						w.WriteHeader(http.StatusBadRequest)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))

			path := filepath.Join(t.TempDir(), "receipt.json")
			receipt := snapshotReceipt{
				Version: snapshotReceiptVersion, SnapshotID: id, ManifestSHA256: digest(body), FinishedAt: finish,
				VaultScopeSHA256: snapshotBucketScope(bucket{vaultEndpoint, "us-east-1", "vault"}),
			}
			if err := writeSnapshotReceipt(path, receipt); err != nil {
				t.Fatal(err)
			}
			vaultArgs := []string{"--vault-endpoint", vaultEndpoint + "/", "--vault-region", "us-east-1", "--vault-bucket", "vault",
				"--trusted-public-key", publicKeyPath}
			var out bytes.Buffer
			if tc.body == nil {
				args := append([]string{"list-snapshots", "--latest"}, vaultArgs...)
				if err := run(t.Context(), args, &out); err != nil {
					t.Fatal(err)
				}
				var listing snapshotListingReport
				if err := json.Unmarshal(out.Bytes(), &listing); err != nil ||
					len(listing.Snapshots) != 1 || listing.Snapshots[0].SnapshotID != olderID {
					t.Fatalf("expected older signed snapshot to be available: %s, %v", out.Bytes(), err)
				}
			}
			previousOlderReads := olderReads.Load()
			for _, command := range []string{"verify-snapshot", "restore"} {
				args := append([]string{command, "--from-receipt", path}, vaultArgs...)
				if command == "restore" {
					args = append(args, "--primary-endpoint", primaryEndpoint, "--primary-bucket", "target")
				}
				out.Reset()
				err := run(t.Context(), args, &out)
				if tc.errorMessage != "" {
					if err == nil || !strings.Contains(err.Error(), tc.errorMessage) {
						t.Fatalf("%s did not reject the manifest: %v", command, err)
					}
				} else {
					var result recoveryReport
					if err != nil {
						t.Fatalf("%s from receipt: %v", command, err)
					}
					if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.SnapshotID != id || result.Objects != 1 {
						t.Fatalf("invalid %s result: %s, %v", command, out.Bytes(), err)
					}
				}
			}
			if manifestReads.Load() != 2 || olderReads.Load() != previousOlderReads {
				t.Fatalf("receipt-based recovery did not select only the pinned snapshot")
			}
			if tc.errorMessage != "" {
				if objectReads.Load() != 0 || targetCalls.Load() != 0 {
					t.Fatalf("receipt rejection touched snapshot data or target: vault=%d target=%d", objectReads.Load(), targetCalls.Load())
				}
			} else if objectReads.Load() != 2 || puts.Load() != 1 {
				t.Fatalf("expected verified and restored object: reads=%d writes=%d", objectReads.Load(), puts.Load())
			}

			args := append([]string{"verify-snapshot", "--from-receipt", path}, vaultArgs...)
			if err := run(t.Context(), append(args, "--vault-bucket", "other"), io.Discard); err == nil ||
				!strings.Contains(err.Error(), "belongs to a different vault") {
				t.Fatalf("receipt was accepted for another vault: %v", err)
			}
			if err := run(t.Context(), append(args, "--snapshot", id), io.Discard); err == nil ||
				!strings.Contains(err.Error(), "mutually exclusive") || manifestReads.Load() != 2 {
				t.Fatalf("receipt was accepted together with an explicit snapshot: %v", err)
			}
		})
	}
}
