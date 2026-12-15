//go:build linux

// adr: 20261207173000
package main

import (
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// openSSHTestKey is a PEM openssh-key-v1 key with the given cipher; only the
// header the guest reads is real.
func openSSHTestKey(cipher string) string {
	raw := []byte("openssh-key-v1\x00")
	raw = binary.BigEndian.AppendUint32(raw, uint32(len(cipher)))
	raw = append(raw, cipher...)
	raw = append(raw, make([]byte, 32)...)
	return string(pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: raw}))
}

func TestBuildSSHKeyProblem(t *testing.T) {
	for _, tc := range []struct {
		name, key, want string
	}{
		{"openssh without passphrase", openSSHTestKey("none"), ""},
		{"openssh without trailing newline", strings.TrimSpace(openSSHTestKey("none")), ""},
		{"pkcs1", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte{1, 2, 3}})), ""},
		{"openssh with passphrase", openSSHTestKey("aes256-ctr"), "protected by a passphrase"},
		{"pkcs8 encrypted", string(pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte{1}})), "protected by a passphrase"},
		{"legacy encrypted", string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"}, Bytes: []byte{1}})), "protected by a passphrase"},
		{"public key", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAA user@host", "is not a PEM private key"},
		{"truncated openssh", string(pem.EncodeToMemory(&pem.Block{Type: "OPENSSH PRIVATE KEY", Bytes: []byte("openssh-key-v1\x00\x00\x00\x00\xff")})), "not a valid OpenSSH"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSSHKeyProblem(tc.key)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("problem = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBuildSSHKeysReachBuildctlAsFiles(t *testing.T) {
	keys := []api.DockerfileBuildSSH{{ID: "default", Secret: "BUILD_SSH_KEY"}, {ID: "github", Secret: "BUILD_SSH_KEY_GITHUB"}}
	manifest := api.BuildManifest{Framework: api.FrameworkDockerfile, Workdir: "/build/src", OutDir: "/build/out",
		DockerfileBuild: &api.DockerfileBuildOptions{SSH: keys}}
	argv := buildArgv(manifest)
	var flags []string
	for i := 0; i+1 < len(argv); i++ {
		if argv[i] == "--ssh" {
			flags = append(flags, argv[i+1])
		}
	}
	if want := []string{"default=" + buildSSHKeyPath(0), "github=" + buildSSHKeyPath(1)}; !slices.Equal(flags, want) {
		t.Fatalf("--ssh flags = %q, want %q", flags, want)
	}

	dir := t.TempDir()
	secretsPath, sshDir := filepath.Join(dir, "secrets.env"), filepath.Join(dir, "ssh")
	key := strings.TrimSpace(openSSHTestKey("none"))
	body, err := json.Marshal(map[string]string{"BUILD_SSH_KEY": key, "BUILD_SSH_KEY_GITHUB": key})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secretsPath, body, 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := buildSecretEnvAt(manifest, secretsPath, filepath.Join(dir, "docker"), sshDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range env {
		if strings.Contains(entry, "PRIVATE KEY") {
			t.Fatalf("a key reached buildctl's environment: %q", entry)
		}
	}
	for i := range keys {
		p := filepath.Join(sshDir, filepath.Base(buildSSHKeyPath(i)))
		got, err := os.ReadFile(p)
		if err != nil || string(got) != key+"\n" {
			t.Fatalf("key %d = %q, %v", i, got, err)
		}
		if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
			t.Fatalf("key %d mode = %v", i, info.Mode().Perm())
		}
	}
	if _, err := os.Stat(secretsPath); !os.IsNotExist(err) {
		t.Fatalf("secrets.env was not removed: %v", err)
	}
}

func TestBuildSSHKeyFailures(t *testing.T) {
	keys := []api.DockerfileBuildSSH{{ID: "github", Secret: "BUILD_SSH_KEY_GITHUB"}}
	if err := writeBuildSSHKeys(keys, map[string]string{}, t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "build.ssh github (app secret BUILD_SSH_KEY_GITHUB) was not delivered") {
		t.Fatalf("undelivered key error = %v", err)
	}
	encrypted := openSSHTestKey("aes256-ctr")
	err := writeBuildSSHKeys(keys, map[string]string{"BUILD_SSH_KEY_GITHUB": encrypted}, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "passphrase") || strings.Contains(err.Error(), "BEGIN") {
		t.Fatalf("encrypted key error = %v", err)
	}
}
