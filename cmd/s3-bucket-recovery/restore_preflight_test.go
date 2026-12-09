package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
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

func serveRecoveryBuckets(t *testing.T, handler http.Handler) (string, string) {
	t.Helper()
	vaultEndpoint := serveRecoveryVault(t, handler)
	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "fixture-primary-writer")
	t.Setenv("GREGALE_S3_PRIMARY_SECRET_ACCESS_KEY", "fixture-primary-secret")
	t.Setenv("GREGALE_S3_PRIMARY_SESSION_TOKEN", "")
	vaultURL, err := url.Parse(vaultEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	// Give the two fixture buckets distinct endpoint origins and route
	// both to the same local TLS server.
	const primaryHost = "primary.fixture.example"
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig.ServerName = vaultURL.Hostname()
	dial := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != primaryHost+":443" && addr != vaultURL.Host {
			return nil, fmt.Errorf("unexpected recovery test endpoint %q", addr)
		}
		return dial.DialContext(ctx, network, vaultURL.Host)
	}
	http.DefaultTransport = transport
	return "https://" + primaryHost, vaultEndpoint
}

func TestRestorePreflightCLI(t *testing.T) {
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const first, middle, last = "a-missing", "m-matching", "z-final"
	const good, changed = "good", "race"
	keys := []string{first, middle, last}
	started := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest := snapshotManifest{
		Version: snapshotVersionWithMetadata, ID: id, StartedAt: started, FinishedAt: started,
	}
	metadata := snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String("text/plain")})
	vaultKeys := make(map[string]string, len(keys))
	for _, key := range keys {
		manifest.Objects = append(manifest.Objects, snapshotEntry{
			Key: key, Bytes: int64(len(good)), SHA256: digest([]byte(good)), MetadataSHA256: metadata,
		})
		vaultKeys[snapshotObjectKey(id, key)] = key
	}
	manifestBody, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, initialLast, wantError string
		corruptVault, competingWrite bool
		wantPreflight                restorePreflightReport
	}{
		{
			name: "conflict at final key", initialLast: changed, wantError: "preflight found",
			wantPreflight: restorePreflightReport{Missing: 1, Matching: 1, Conflicts: []string{last}},
		},
		{
			name: "vault corruption at final key", initialLast: good, corruptVault: true, wantError: "SHA-256 mismatch",
			wantPreflight: restorePreflightReport{Missing: 1, Matching: 1},
		},
		{
			name: "resume matching objects", initialLast: good,
			wantPreflight: restorePreflightReport{Missing: 1, Matching: 2, Ready: true},
		},
		{
			name: "competing creation after inspection", initialLast: good, competingWrite: true,
			wantError: "destination checksum", wantPreflight: restorePreflightReport{Missing: 1, Matching: 2, Ready: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			target := map[string]string{middle: good, last: tc.initialLast}
			targetGets, puts, writes := 0, 0, 0
			s3Error := func(w http.ResponseWriter, status int, code string) {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
			}
			primaryEndpoint, vaultEndpoint := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key, vaultRequest := strings.CutPrefix(r.URL.Path, "/vault/")
				if vaultRequest {
					if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
						t.Errorf("unexpected vault request %s %q", r.Method, r.URL.Path)
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if key == manifestKey(id) {
						_, _ = w.Write(manifestBody)
						return
					}
					if original, ok := vaultKeys[key]; ok {
						w.Header().Set("Content-Type", "text/plain")
						if tc.corruptVault && original == last {
							_, _ = io.WriteString(w, changed)
						} else {
							_, _ = io.WriteString(w, good)
						}
						return
					}
				}
				key, targetRequest := strings.CutPrefix(r.URL.Path, "/target/")
				if !targetRequest || !slices.Contains(keys, key) || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-primary-writer/") {
					t.Errorf("unexpected restore request %s %q", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusForbidden)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				switch r.Method {
				case http.MethodGet:
					targetGets++
					if tc.competingWrite && key == last && puts == 0 {
						target[first] = changed
					}
					if value, ok := target[key]; ok {
						w.Header().Set("Content-Type", "text/plain")
						_, _ = io.WriteString(w, value)
						return
					}
					s3Error(w, http.StatusNotFound, "NoSuchKey")
				case http.MethodPut:
					puts++
					if targetGets < len(keys) || r.Header.Get("If-None-Match") != "*" {
						t.Error("restore attempted a PUT before completing destination checks or without the create-only condition")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if _, exists := target[key]; exists {
						s3Error(w, http.StatusPreconditionFailed, "PreconditionFailed")
						return
					}
					body, err := io.ReadAll(r.Body)
					if err != nil {
						t.Errorf("read restore write: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					target[key] = string(body)
					writes++
				default:
					t.Errorf("unexpected destination method %s", r.Method)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			var output bytes.Buffer
			args := []string{
				"restore", "--preflight", "--snapshot", id, "--checkpoint", filepath.Join(t.TempDir(), "restore.db"),
				"--primary-endpoint", primaryEndpoint, "--primary-bucket", "target",
				"--vault-endpoint", vaultEndpoint, "--vault-region", "us-east-1", "--vault-bucket", "vault",
			}
			err := run(t.Context(), args, &output)
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("unexpected restore result %v, report %s", err, output.Bytes())
			}
			var report recoveryReport
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatalf("decode restore report: %v", err)
			}
			if report.Preflight == nil || report.Preflight.Ready != tc.wantPreflight.Ready ||
				report.Preflight.Missing != tc.wantPreflight.Missing || report.Preflight.Matching != tc.wantPreflight.Matching ||
				!slices.Equal(report.Preflight.Conflicts, tc.wantPreflight.Conflicts) {
				t.Fatalf("unexpected preflight result: %s", output.Bytes())
			}
			if tc.wantError == "" {
				err := run(t.Context(), append(slices.Clone(args), "--primary-bucket", "another-target"), io.Discard)
				if err == nil || !strings.Contains(err.Error(), "different vault or restore bucket") {
					t.Fatalf("CLI accepted the checkpoint for a different target: %v", err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case !tc.wantPreflight.Ready:
				if puts != 0 || writes != 0 || len(target) != 2 || target[last] != tc.initialLast {
					t.Fatalf("failed preflight changed destination: puts=%d writes=%d objects=%v", puts, writes, target)
				}
			case tc.competingWrite:
				if writes != 0 || target[first] != changed || puts == 0 {
					t.Fatalf("restore replaced competing object: puts=%d writes=%d objects=%v", puts, writes, target)
				}
			default:
				if writes != 1 || target[first] != good || report.Objects != len(keys) ||
					report.Bytes != int64(len(good)*len(keys)) {
					t.Fatalf("unexpected resumed restore: writes=%d objects=%v report=%s", writes, target, output.Bytes())
				}
			}
		})
	}
}

func TestRestorePreflightParallelCLI(t *testing.T) {
	const id, data, corrupt = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data", "oops"
	const first, second, third, last = "first", "second", "third", "last"
	keys := []string{first, second, third, last}
	manifest := recoveryFixtureManifest(t, id, data, keys...)
	vaultKeys := make(map[string]bool)
	for _, key := range keys {
		vaultKeys["/vault/"+snapshotObjectKey(id, key)] = true
	}
	for _, tc := range []struct {
		name   string
		target map[string]string
		want   restorePreflightReport
	}{
		{
			name:   "final conflict blocks all writes",
			target: map[string]string{second: data, third: data, last: corrupt},
			want:   restorePreflightReport{Missing: 1, Matching: 2, Conflicts: []string{last}},
		},
		{
			name:   "conflicts stay in manifest order",
			target: map[string]string{first: corrupt, second: data, third: corrupt, last: corrupt},
			want:   restorePreflightReport{Matching: 1, Conflicts: []string{first, third, last}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var parallel atomic.Bool
			var active, writes atomic.Int32
			started := make(chan string, len(keys))
			releaseFirst, releaseSecond, releaseLast := make(chan struct{}), make(chan struct{}), make(chan struct{})
			primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					writes.Add(1)
					t.Errorf("preflight conflict allowed %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if r.URL.Path == "/vault/"+manifestKey(id) {
					_, _ = w.Write(manifest)
					return
				}
				if vaultKeys[r.URL.Path] {
					_, _ = io.WriteString(w, data)
					return
				}
				key, inTarget := strings.CutPrefix(r.URL.Path, "/target/")
				if !inTarget || !slices.Contains(keys, key) {
					t.Errorf("unexpected restore request %s", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if parallel.Load() {
					if count := active.Add(1); count > 2 {
						t.Errorf("two workers started %d simultaneous preflight checks", count)
					}
					defer active.Add(-1)
					started <- key
					var release <-chan struct{}
					switch key {
					case first:
						release = releaseFirst
					case second:
						release = releaseSecond
					case last:
						release = releaseLast
					}
					if release != nil {
						select {
						case <-release:
						case <-r.Context().Done():
							return
						}
					}
				}
				if value, exists := tc.target[key]; exists {
					_, _ = io.WriteString(w, value)
				} else {
					writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				}
			}))
			args := []string{"restore", "--preflight", "--snapshot", id, "--primary-endpoint", primary, "--primary-bucket", "target",
				"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
			var serialOut, parallelOut bytes.Buffer
			serialErr := run(t.Context(), args, &serialOut)
			if serialErr == nil || !strings.Contains(serialErr.Error(), "preflight found") {
				t.Fatalf("serial preflight did not find the conflict: %v", serialErr)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			parallel.Store(true)
			go func() {
				done <- run(ctx, append(slices.Clone(args), "--workers", "2"), &parallelOut)
			}()
			initial := []string{awaitRecoveryEvent(t, started), awaitRecoveryEvent(t, started)}
			slices.Sort(initial)
			if !slices.Equal(initial, []string{first, second}) || active.Load() != 2 {
				t.Fatalf("expected two overlapping preflight checks, got %v (%d active)", initial, active.Load())
			}
			close(releaseSecond)
			if mid, final := awaitRecoveryEvent(t, started), awaitRecoveryEvent(t, started); mid != third || final != last {
				t.Fatalf("preflight did not advance while the first check was blocked: %q, %q", mid, final)
			}
			close(releaseFirst)
			close(releaseLast)
			if err := awaitRecoveryEvent(t, done); err == nil || err.Error() != serialErr.Error() {
				t.Fatalf("parallel preflight returned %v, serial returned %v", err, serialErr)
			}
			for _, output := range []*bytes.Buffer{&serialOut, &parallelOut} {
				var report recoveryReport
				if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Objects != 0 || report.Bytes != 0 ||
					report.Preflight == nil || report.Preflight.Ready ||
					report.Preflight.Missing != tc.want.Missing || report.Preflight.Matching != tc.want.Matching ||
					!slices.Equal(report.Preflight.Conflicts, tc.want.Conflicts) {
					t.Fatalf("unexpected preflight report %s: %v", output.Bytes(), err)
				}
			}
			if writes.Load() != 0 {
				t.Fatalf("failed preflight allowed %d destination writes", writes.Load())
			}
		})
	}
}
