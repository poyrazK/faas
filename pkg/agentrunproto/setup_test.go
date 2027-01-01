// adr: 20261231150500
package agentrunproto_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
)

func TestSetupImageKeys(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	key := agentrunproto.SetupImageKey("acct", digest)
	if !agentrunproto.ValidSetupImageKey(key, "acct") {
		t.Fatalf("refused %s", key)
	}
	for _, bad := range []string{
		"", "agent-setups/other/" + digest + ".ext4", "agent-setups/acct/" + strings.ToUpper(digest) + ".ext4",
		"agent-setups/acct/../other/" + digest + ".ext4", "agent-setups/acct/" + digest, "agent-setups/acct/" + digest[2:] + ".ext4",
		"agent-contexts/acct/" + digest + ".ext4",
	} {
		if agentrunproto.ValidSetupImageKey(bad, "acct") {
			t.Errorf("accepted %q", bad)
		}
	}
	if agentrunproto.ValidSetupImageKey("agent-setups//"+digest+".ext4", "") || agentrunproto.ValidSetupImageKey("agent-setups/a/b/"+digest+".ext4", "a/b") {
		t.Error("accepted a key without one account")
	}
}

func TestSetupNeedsACheckout(t *testing.T) {
	req := request()
	req.Setup = true
	if err := req.Validate(); err == nil {
		t.Fatal("a setup without a checkout was accepted")
	}
	req.Checkout = &agentrunproto.Checkout{SHA256: strings.Repeat("ab", 32), Bytes: 1, MaxExtractedBytes: 1, MaxEntries: 1}
	if err := req.Validate(); err != nil {
		t.Fatal(err)
	}
}

// The commit's files replace a setup's, whatever kind either is, and never
// land behind a link the setup left.
func TestCheckoutOverSetup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repo")
	put(t, dir, "node_modules/a/index.js", "a", 0o644)
	put(t, dir, "lock", "from setup", 0o600)
	put(t, dir, "gen", "a file", 0o644)
	put(t, dir, "tool/inner", "a folder", 0o644)
	put(t, dir, "elsewhere/keep", "keep", 0o644)
	if err := os.Symlink("elsewhere", filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	archive := commitArchive(t,
		entry{name: "r/", typ: tar.TypeDir},
		entry{name: "r/lock", body: "from commit", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/gen/", typ: tar.TypeDir},
		entry{name: "r/gen/x", body: "x", typ: tar.TypeReg, mode: 0o644},
		entry{name: "r/tool", body: "a file", typ: tar.TypeReg, mode: 0o755},
		entry{name: "r/src/keep", body: "commit", typ: tar.TypeReg, mode: 0o644},
	)
	c := agentrunproto.Checkout{MaxExtractedBytes: 1 << 20, MaxEntries: 20}
	if err := agentrunproto.ExtractCheckoutWithBaseline(bytes.NewReader(archive), dir, c, nil); err == nil {
		t.Fatal("a plain checkout replaced a file")
	}
	base := agentrunproto.CheckoutBaseline{}
	if err := agentrunproto.ExtractCheckoutOverSetup(bytes.NewReader(archive), dir, c, base); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, dir, map[string]string{"node_modules/a/index.js": "a", "lock": "from commit", "gen/x": "x", "tool": "a file",
		"src/keep": "commit", "elsewhere/keep": "keep"})
	if len(base) != 4 {
		t.Fatalf("baseline %v", base)
	}
}

// A continued run gets its packages from the setup, under its own files.
func TestRestoreOverSetup(t *testing.T) {
	earlier := workspaceDirs(t)
	put(t, earlier.Repo, "main.go", "changed", 0o644)
	put(t, earlier.Repo, "node_modules/linked/mine", "mine", 0o644)
	var archive bytes.Buffer
	if _, err := agentrunproto.WriteWorkspace(&archive, earlier, keep(), nil, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	dirs := workspaceDirs(t)
	dirs.Upper = &agentrunproto.WorkspaceDirs{} // the folders stand in for the overlays
	put(t, dirs.Repo, "node_modules/a/index.js", "a", 0o644)
	put(t, dirs.Repo, "node_modules/store/mine", "the setup's", 0o644)
	if err := os.Symlink("store", filepath.Join(dirs.Repo, "node_modules/linked")); err != nil {
		t.Fatal(err)
	}
	if err := agentrunproto.ExtractWorkspace(bytes.NewReader(archive.Bytes()), dirs, keepOwner, extractLimits(archive.Bytes()), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, dirs.Repo, map[string]string{"main.go": "changed", "node_modules/a/index.js": "a", "node_modules/linked/mine": "mine",
		"node_modules/store/mine": "the setup's"})
}

func wantFiles(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, body := range want {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != body {
			t.Errorf("%s: %q, %v; want %q", name, got, err, body)
		}
	}
}

func TestInputFileSums(t *testing.T) {
	archive := commitArchive(t, entry{name: "r/go.sum", body: "sums\n", typ: tar.TypeReg}, entry{name: "r/main.go", body: "x", typ: tar.TypeReg})
	sum := sha256.Sum256(archive)
	c := agentrunproto.Checkout{SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(archive)), MaxExtractedBytes: 1 << 20, MaxEntries: 100}
	var image bytes.Buffer
	if err := agentrunproto.WriteInputImage(&image, bytes.NewReader(archive), c.Bytes, sum); err != nil {
		t.Fatal(err)
	}
	raw := image.Bytes()
	got, err := agentrunproto.InputFileSums(bytes.NewReader(raw), c, []string{"go.sum", "missing"})
	want := sha256.Sum256([]byte("sums\n"))
	if err != nil || len(got) != 1 || got["go.sum"] != hex.EncodeToString(want[:]) {
		t.Fatalf("sums %v, %v", got, err)
	}
	c.Bytes++
	if _, err := agentrunproto.InputFileSums(bytes.NewReader(raw), c, nil); !errors.Is(err, agentrunproto.ErrInputDrive) {
		t.Fatalf("another archive: %v", err)
	}
}
