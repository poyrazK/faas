package agentcontextimage_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentcontextimage"
)

func stagedRepo(t *testing.T, files map[string]string) (string, agentcontextimage.Tree) {
	t.Helper()
	dir, tree := t.TempDir(), agentcontextimage.Tree{}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		for at := name; at != "."; at = filepath.ToSlash(filepath.Dir(at)) {
			tree[at] = true
		}
	}
	return dir, tree
}

// setupLayer is a layer whose entries may be links or read-only folders.
func setupLayer(t *testing.T, entries ...tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range entries {
		body := ""
		if h.Typeflag == tar.TypeReg {
			body, h.Linkname = h.Linkname, ""
			h.Size = int64(len(body))
		}
		h.Uid, h.Gid = 1000, 1000
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(tw, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func reg(name, body string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o444, Linkname: body}
}
func dir(name string) tar.Header {
	return tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o555}
}
func link(name, to string) tar.Header {
	return tar.Header{Name: name, Typeflag: tar.TypeLink, Mode: 0o444, Linkname: to}
}

func TestStageSetup(t *testing.T) {
	repo, source := stagedRepo(t, map[string]string{
		"package.json": "{}", "package-lock.json": "lock", "src/a.js": "a", "src/gone.js": "gone", "docs": "a file",
	})
	export := filepath.Join(t.TempDir(), "image.tar")
	save := dockerSave(t,
		setupLayer(t, dir("repo"),
			reg("repo/package.json", "{}"), reg("repo/package-lock.json", "changed"), dir("repo/src"), reg("repo/src/a.js", "a"),
			reg("repo/.gregale-context/command.sh", "npm ci"),
			dir("repo/docs"), reg("repo/docs/new.md", "under a file of the commit"),
			dir("repo/node_modules"), reg("repo/node_modules/pad.js", "pad"), link("repo/node_modules/pad2.js", "repo/node_modules/pad.js"),
			link("repo/node_modules/package.json", "repo/package.json"), link("repo/node_modules/lock", "repo/package-lock.json")),
		setupLayer(t, dir("home"), dir("home/go"), dir("home/go/mod"), reg("home/go/mod/x.go", "package x"), reg("etc/passwd", "no")),
	)
	if err := os.WriteFile(export, save, 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	changed, err := agentcontextimage.StageSetup(export, t.TempDir(), repo, source, out, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs", "package-lock.json", "src/gone.js"}; !slices.Equal(changed, want) {
		t.Errorf("changed %v, want %v", changed, want)
	}
	want := []string{"home/", "home/go/", "home/go/mod/", "home/go/mod/x.go",
		"repo/", "repo/node_modules/", "repo/node_modules/package.json", "repo/node_modules/pad.js", "repo/node_modules/pad2.js"}
	if got := listTree(t, out); !slices.Equal(got, want) {
		t.Errorf("staged %v, want %v", got, want)
	}
	if body, err := os.ReadFile(filepath.Join(out, "repo/node_modules/package.json")); err != nil || string(body) != "{}" {
		t.Errorf("a link to a file of the repository = %q, %v", body, err)
	}
	if _, err := agentcontextimage.StageSetup(export, t.TempDir(), repo, source, t.TempDir(), 1200); !errors.Is(err, agentcontextimage.ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
}

func TestSetupBuildSource(t *testing.T) {
	repo, _ := stagedRepo(t, map[string]string{"package.json": "{}"})
	var out bytes.Buffer
	if err := agentcontextimage.SetupBuildSource(repo, "npm ci", "base@sha256:aa", &out); err != nil {
		t.Fatal(err)
	}
	zr, err := gzip.NewReader(&out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for tr := tar.NewReader(zr); ; {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		got[hdr.Name] = string(b)
	}
	if got["package.json"] != "{}" || got[".gregale-context/command.sh"] != "npm ci\n" {
		t.Fatalf("build context %v", got)
	}
	// BuildKit takes the recipe's own ignore file instead of the repository's.
	if got[".gregale-context/Dockerfile.dockerignore"] == "" {
		t.Error("the repository's .dockerignore would decide what the build gets")
	}
	for _, want := range []string{"FROM base@sha256:aa AS setup\n", "COPY --chown=1000:1000 . /input/repo\n", "USER 1000:1000\n",
		"COPY --from=setup /input/repo/ /repo/\n"} {
		if !strings.Contains(got[".gregale-context/Dockerfile"], want) {
			t.Errorf("Dockerfile without %q:\n%s", want, got[".gregale-context/Dockerfile"])
		}
	}
}

func TestSetupLog(t *testing.T) {
	log := "#8 [setup 4/5] RUN [\"/bin/sh\", \"run.sh\"]\n#8 0.120 npm error code E404\n#8 0.121 \n#8 0.130 gregale-setup-exit=1\n#8 ERROR: process did not complete successfully: exit code: 1\n"
	if code, ok := agentcontextimage.SetupExit(log); !ok || code != 1 {
		t.Errorf("exit = %d, %v", code, ok)
	}
	if got := agentcontextimage.SetupLog(log); got != "npm error code E404\n\n" {
		t.Errorf("log = %q", got)
	}
	// The builder keeps the end of a long log, which may have only the error.
	if code, ok := agentcontextimage.SetupExit("process \"/bin/sh\" did not complete successfully: exit code: 137\n"); !ok || code != 137 {
		t.Errorf("exit = %d, %v", code, ok)
	}
	if _, ok := agentcontextimage.SetupExit("failed to pull the base image\n"); ok {
		t.Error("a failed pull looks like the command's end")
	}
	if got := agentcontextimage.SetupLog("plain\n"); got != "plain\n" {
		t.Errorf("log = %q", got)
	}
}

// Links to files that were just read stay, however far the disk is behind.
func TestStageSetupKeepsLinksToEmptyFiles(t *testing.T) {
	repo, source := stagedRepo(t, map[string]string{"go.mod": "module x"})
	entries := []tar.Header{dir("repo"), dir("repo/lib")}
	var want []string
	for i := range 300 {
		name := fmt.Sprintf("repo/lib/%03d", i)
		entries = append(entries, reg(name, ""), link(name+"b", name), link(name+"c", name+"b"))
		want = append(want, name, name+"b", name+"c")
	}
	export := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(export, dockerSave(t, setupLayer(t, entries...)), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	if _, err := agentcontextimage.StageSetup(export, t.TempDir(), repo, source, out, 1<<20); err != nil {
		t.Fatal(err)
	}
	for _, name := range want {
		if _, err := os.Lstat(filepath.Join(out, name)); err != nil {
			t.Fatal(err)
		}
	}
}

// Packages hold test keys; what the command wrote itself is the customer's.
func TestScanSetup(t *testing.T) {
	key := "-----BEGIN RSA " + "PRIVATE KEY-----\n" + strings.Repeat("MIIEowIBAAKCAQEA7bq1", 4) + "\n-----END RSA " + "PRIVATE KEY-----\n"
	for name, blocked := range map[string]bool{
		"home/go/pkg/mod/golang.org/x/crypto@v0.1.0/ssh/testdata/keys.go": false, "home/.cargo/registry/src/a/k.pem": false,
		"home/.local/lib/python3.12/site-packages/a/k.pem": false, "repo/node_modules/a/k.pem": false,
		"home/.ssh/id_rsa": true, "home/go/k.pem": true, "repo/certs/k.pem": true,
	} {
		dir, _ := stagedRepo(t, map[string]string{name: key})
		got, err := agentcontextimage.ScanSetup(dir)
		if err != nil || (len(got) > 0) != blocked {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}
