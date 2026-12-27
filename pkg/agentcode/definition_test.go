// adr: 20261226200000
package agentcode

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func builtImage(t *testing.T, settings, bundle string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, imageDir), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{DefinitionPath: settings, BundlePath: bundle} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadDefinition(t *testing.T) {
	first, err := ReadDefinition(builtImage(t, `{"version":1}`, "code"))
	if err != nil || first.JSON != `{"version":1}` {
		t.Fatalf("%+v, %v", first, err)
	}
	for name, dir := range map[string]string{"program": builtImage(t, `{"version":1}`, "other"), "settings": builtImage(t, `{"version":2}`, "code")} {
		if got, err := ReadDefinition(dir); err != nil || got.BundleDigest == first.BundleDigest {
			t.Errorf("another %s kept the digest: %v", name, err)
		}
	}
	if again, err := ReadDefinition(builtImage(t, `{"version":1}`, "code")); err != nil || again != first {
		t.Errorf("the same image gave %+v, %v", again, err)
	}
	if _, err := ReadDefinition(t.TempDir()); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("an image of another kind: %v", err)
	}
	if _, err := ReadDefinition(builtImage(t, strings.Repeat("x", api.AgentDefinitionMaxBytes+1), "")); err == nil || !strings.Contains(err.Error(), "exceed") {
		t.Errorf("large settings: %v", err)
	}
}

// The build chose the files, so a link must not reach the host's.
func TestReadDefinitionStaysInTheImage(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := builtImage(t, "", "code")
	name := filepath.Join(dir, DefinitionPath)
	if err := errors.Join(os.Remove(name), os.Symlink(secret, name)); err != nil {
		t.Fatal(err)
	}
	if d, err := ReadDefinition(dir); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read %+v, %v", d, err)
	}
}

func TestDockerfileInstallsFromTheLockfile(t *testing.T) {
	for want, files := range map[string][]string{
		"RUN npm ci\n":                     {"package-lock.json", "yarn.lock"},
		"pnpm install --frozen-lockfile\n": {"pnpm-lock.yaml"},
		"yarn install --frozen-lockfile\n": {"yarn.lock"},
		"yarn install --immutable\n":       {"yarn.lock", ".yarnrc.yml"},
	} {
		got, ok := Dockerfile(func(name string) bool { return strings.Contains(" "+strings.Join(files, " ")+" ", " "+name+" ") })
		if !ok || !strings.Contains(got, want) || !strings.Contains(got, "RUN --network=none timeout 10 node") {
			t.Errorf("%v: %s", files, got)
		}
	}
	if _, ok := Dockerfile(func(string) bool { return false }); ok {
		t.Error("a folder without a lockfile was accepted")
	}
	for _, arg := range BundleArgs("/out/agent.mjs") {
		if strings.Contains(arg, "'") {
			t.Errorf("%s breaks the shell's quotes", arg)
		}
	}
}
