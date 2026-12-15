package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobCLIReusesUnchangedSourceBeforeUpload(t *testing.T) {
	const template = "project-test"
	const buildID = "12340000-1111-4000-8000-abc000000123"
	network := &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"api.example.com", "cdn.example.com"},
		Deny: []string{"admin.api.example.com"}}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is required to create a tracked source fixture")
	}
	source := t.TempDir()
	input := filepath.Join(source, "message.txt")
	if err := os.WriteFile(input, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "--quiet"}, {"add", "--", "message.txt"}} {
		cmd := exec.CommandContext(t.Context(), git, append([]string{"-C", source}, args...)...)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v, %s", args, err, output)
		}
	}

	var mu sync.Mutex
	byDigest := make(map[string]api.SandboxSnapshot)
	byID := make(map[string]api.SandboxSnapshot)
	var uploaded []string
	var receivedBytes int
	var expireOnAdmission bool
	var retryKey string
	acceptedIDs := make(map[string]bool)
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-snapshots/source/lookup":
			if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 {
				t.Errorf("snapshot lookup sent %d bytes, %v", len(body), err)
			}
			q := r.URL.Query()
			if snap, found := byDigest[q.Get("sha256")]; found && q.Get("bytes") == strconv.FormatInt(snap.Bytes, 10) {
				_ = json.NewEncoder(w).Encode(snap)
				return
			}
			http.NotFound(w, r)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-snapshots/source":
			data, err := io.ReadAll(r.Body)
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			if err != nil || r.ContentLength != int64(len(data)) || digest != r.Header.Get(api.SandboxSourceSHA256Header) {
				t.Errorf("invalid archive upload: %d bytes, %v", len(data), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			defer root.Close()
			if err := workspacearchive.Extract(bytes.NewReader(data), root, 1<<20, 10); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			content, err := root.ReadFile("message.txt")
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			uploaded = append(uploaded, string(content))
			receivedBytes += len(data)
			snapshot := api.SandboxSnapshot{ID: uuid.NewString(), State: "ready", SHA256: digest, Bytes: int64(len(data))}
			byDigest[digest], byID[snapshot.ID] = snapshot, snapshot
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(snapshot)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			var req api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if req.Template != template {
				t.Errorf("job template = %q, want %q", req.Template, template)
			}
			if req.Network == nil || req.Network.Mode != network.Mode || !slices.Equal(req.Network.Allow, network.Allow) ||
				!slices.Equal(req.Network.Deny, network.Deny) {
				t.Errorf("requested job network = %+v, want %+v", req.Network, network)
			}
			snapshot, found := byID[req.SnapshotID]
			if !found {
				t.Errorf("job submitted unknown source %s", req.SnapshotID)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if expireOnAdmission {
				expireOnAdmission = false
				retryKey = r.Header.Get("Idempotency-Key")
				delete(byDigest, snapshot.SHA256)
				delete(byID, snapshot.ID)
				if err := os.WriteFile(input, []byte("changed after staging\n"), 0o644); err != nil {
					t.Error(err)
				}
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxSnapshotNotFound, "Snapshot not found", "the snapshot has expired"))
				return
			}
			if retryKey != "" && r.Header.Get("Idempotency-Key") != retryKey {
				t.Error("lookup race recovery changed the job submission key")
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: uuid.NewString(), State: api.SandboxJobQueued,
				SourceSnapshot: &snapshot, Template: template, TemplateBuildID: buildID, Network: network})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	run := func(program string) api.SandboxJob {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		var job api.SandboxJob
		args := []string{"--json", "sandbox", "job", "run", "--template", template, "--source", source,
			"--network", "web", "--allow-domain", "api.example.com", "--allow-domain", "cdn.example.com",
			"--deny-domain", "admin.api.example.com", "--detach", "--", program, "message.txt"}
		if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &job) != nil || job.ID == "" ||
			job.Template != template || job.TemplateBuildID != buildID ||
			job.Network == nil || job.Network.Mode != network.Mode || !slices.Equal(job.Network.Allow, network.Allow) ||
			!slices.Equal(job.Network.Deny, network.Deny) || job.SourceSnapshot == nil || acceptedIDs[job.ID] {
			t.Fatalf("source job exited %d, output %s %s", code, stdout, stderr)
		}
		acceptedIDs[job.ID] = true
		return job
	}
	first := run("cat")
	mu.Lock()
	initialBytes := receivedBytes
	mu.Unlock()
	second := run("wc")
	mu.Lock()
	noUpload := receivedBytes == initialBytes && len(uploaded) == 1
	mu.Unlock()
	if !noUpload || second.SourceSnapshot.ID != first.SourceSnapshot.ID ||
		!strings.Contains(stderr.String(), "Reusing source snapshot "+first.SourceSnapshot.ID) {
		t.Fatalf("unchanged source was not reused: %s", stderr)
	}
	if err := os.WriteFile(input, []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	third := run("cat")
	if third.SourceSnapshot.ID == first.SourceSnapshot.ID || third.SourceSnapshot.SHA256 == first.SourceSnapshot.SHA256 {
		t.Fatalf("edited source reused the original snapshot: %+v", third.SourceSnapshot)
	}

	mu.Lock()
	expireOnAdmission = true
	mu.Unlock()
	replacement := run("cat")
	if replacement.SourceSnapshot.ID == third.SourceSnapshot.ID || replacement.SourceSnapshot.SHA256 != third.SourceSnapshot.SHA256 {
		t.Fatalf("expired source was not replaced with the same staged bytes: %+v", replacement.SourceSnapshot)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(uploaded, []string{"original\n", "edited\n", "edited\n"}) {
		t.Fatalf("uploaded source contents = %q", uploaded)
	}
}

func TestSandboxJobCLIRecoversLocalSourceWithoutReplacementUpload(t *testing.T) {
	const sourceID = "f78dd533-0cc1-458e-9322-504aff526833"
	const jobID = "0326dea6-1032-45f2-873f-844ba187247f"
	const key = "local-retry"
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "message.txt"), []byte("same source\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.CreateSource(t.Context(), &archive, source, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	prior := api.SandboxSnapshot{ID: sourceID, State: "ready", SHA256: digest, Bytes: int64(archive.Len())}
	for _, race := range []bool{false, true} {
		name := "already admitted"
		if race {
			name = "admitted during retry"
		}
		t.Run(name, func(t *testing.T) {
			var replays atomic.Int32
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/sandbox-jobs/replay-local-source":
					if r.Method != http.MethodPost || r.Header.Get("Idempotency-Key") != key {
						t.Errorf("unexpected replay request %s %s", r.Method, r.URL.Path)
					}
					var req api.SandboxJobLocalSourceReplayRequest
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != "" ||
						req.SourceSHA256 != digest || req.SourceBytes != prior.Bytes || !slices.Equal(req.Command, []string{"cat", "message.txt"}) {
						t.Errorf("local source replay = %+v, %v", req, err)
					}
					if replays.Add(1) == 1 && race {
						http.NotFound(w, r)
						return
					}
					_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: jobID, State: api.SandboxJobSucceeded, SourceSnapshot: &prior})
				case "/v1/sandbox-snapshots/source/lookup":
					if !race {
						t.Error("a recovered job still looked up a snapshot")
					}
					replacement := prior
					replacement.ID = uuid.NewString()
					_ = json.NewEncoder(w).Encode(replacement)
				case "/v1/sandbox-jobs":
					if !race {
						t.Error("a recovered job still submitted a job")
					}
					api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeIdempotencyKeyReused,
						"Idempotency-Key reused", "a previous admission committed"))
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})
			args := []string{"--json", "sandbox", "job", "run", "--source", source, "--key", key, "--detach", "--", "cat", "message.txt"}
			var job api.SandboxJob
			if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &job) != nil || job.ID != jobID {
				t.Fatalf("local source replay exited %d, output %s %s", code, stdout, stderr)
			}
		})
	}
}
