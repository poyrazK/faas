package main_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobCLICheckSendsMetadataWithoutUploading(t *testing.T) {
	definitionDir := t.TempDir()
	directory := filepath.Join(definitionDir, "workspace")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "report")
	const marker = "source contents for preflight test"
	if err := os.WriteFile(filepath.Join(directory, "source.txt"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.New()
	if err := workspacearchive.CreateSource(t.Context(), sum, directory, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	digest := hex.EncodeToString(sum.Sum(nil))
	ref := api.SandboxJobSecretRef{Env: "TOKEN", Reference: "demo/test/TOKEN"}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandbox-jobs/check" || r.Header.Get("Idempotency-Key") != "" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req api.SandboxJobCheckRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || req.LocalSourceBytes <= 0 || req.LocalSourceUnpackedBytes == nil ||
			*req.LocalSourceUnpackedBytes != int64(len(marker)) || req.LocalSourceSHA256 != digest || req.SnapshotID != "" || req.Repository != "" || req.Artifact != "reports" || req.Network == nil || !slices.Equal(req.Network.Allow, []string{"example.com"}) ||
			!slices.Equal(req.Secrets, []api.SandboxJobSecretRef{ref}) {
			t.Errorf("check request %+v, %v", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.SandboxJobCheck{Source: api.SandboxJobCheckSource{Kind: api.SandboxJobSourceLocal, Bytes: req.LocalSourceBytes, QuotaChecked: true}})
	})
	args := []string{"--json", "sandbox", "job", "run", "--check", "--source", directory,
		"--artifact", "reports", "--out", destination, "--network", "web", "--allow-domain", "example.com", "--secret", "TOKEN=" + ref.Reference, "--", "cat", "source.txt"}
	definition := filepath.Join(definitionDir, "sandbox-job.json")
	if err := os.WriteFile(definition, []byte(`{
		"version":1,"source":"workspace","artifact":"reports",
		"network":{"mode":"web","allow":["example.com"]},
		"secrets":[{"env":"TOKEN","reference":"demo/test/TOKEN"}],
		"command":["cat","source.txt"]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fileArgs := []string{"--json", "sandbox", "job", "run", "--check", "--file", definition, "--out", destination}
	var size int64
	for _, args := range [][]string{args, fileArgs} {
		stdout.Reset()
		stderr.Reset()
		var check api.SandboxJobCheck
		if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &check) != nil ||
			check.Source.Kind != api.SandboxJobSourceLocal || check.Source.Bytes <= 0 || strings.Contains(stdout.String(), marker) {
			t.Fatalf("preflight exit %d: %s %s", code, stdout, stderr)
		}
		if size != 0 && check.Source.Bytes != size {
			t.Fatalf("file preflight reported %d source bytes, flag preflight reported %d", check.Source.Bytes, size)
		}
		size = check.Source.Bytes
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("preflight touched the artifact destination: %v", err)
	}
}

// adr: 20261207161113 §12 — job run --registry-credentials sends the
// project and registries with the Docker job.
func TestSandboxJobCLIRegistryCredentials(t *testing.T) {
	const snapshot = "5d0f6b8e-3f43-4c43-9f5e-0b8f0c1d2e3f"
	var got api.SandboxJobCheckRequest
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandbox-jobs/check" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.SandboxJobCheck{})
	})
	code := main.Run([]string{"--json", "sandbox", "job", "run", "--check", "--snapshot", snapshot, "--docker",
		"--registry-credentials", "shop=ghcr.io,docker.io", "--", "docker", "pull", "ghcr.io/octo/private"})
	rc := got.RegistryCredentials
	if code != 0 || !got.Docker || rc == nil || rc.Project != "shop" || !slices.Equal(rc.Registries, []string{"ghcr.io", "docker.io"}) {
		t.Fatalf("exit %d, request %+v: %s %s", code, got, stdout, stderr)
	}
	if code := main.Run([]string{"sandbox", "job", "run", "--check", "--snapshot", snapshot, "--docker", "--registry-credentials", "shop", "--", "true"}); code == 0 {
		t.Fatal("a registry-credentials value without registries was accepted")
	}
}
