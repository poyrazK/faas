package main_test

// adr: 20261215080439 amendment 8 — the files a one-call desktop run left are
// saved by --output-dir and by `runs download`: checked against the run's
// digest, never over a file that is there, and never outside the directory.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// serveRunFiles answers one ended run with files, whose contents are bodies.
func serveRunFiles(t *testing.T, state string, files []api.SandboxDesktopRunFile, filesError string, bodies map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const base = "/v1/sandboxes/sbx-1/runs/run-1"
		if name, ok := strings.CutPrefix(r.URL.Path, base+"/files/"); ok {
			_, _ = w.Write([]byte(bodies[name]))
			return
		}
		if r.URL.Path != base && r.URL.Path != "/v1/desktop-runs" {
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
			return
		}
		answer := "saved the leads"
		_ = json.NewEncoder(w).Encode(api.SandboxDesktopRun{ID: "run-1", SandboxID: "sbx-1", State: state, Answer: &answer, Files: files, FilesError: filesError})
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func runFile(name, body string) api.SandboxDesktopRunFile {
	sum := sha256.Sum256([]byte(body))
	return api.SandboxDesktopRunFile{Name: name, Size: int64(len(body)), SHA256: "sha256:" + hex.EncodeToString(sum[:])}
}

func TestSandboxDesktopRunFilesAreSaved(t *testing.T) {
	bodies := map[string]string{"leads.csv": "name\nAda\n", "q4/report 1.txt": "fine"}
	files := []api.SandboxDesktopRunFile{runFile("leads.csv", bodies["leads.csv"]), runFile("q4/report 1.txt", bodies["q4/report 1.txt"])}
	for name, args := range map[string][]string{
		"with the run": desktopRunArgs("--output-dir"),
		"later":        {"sandbox-desktop", "runs", "download", "sbx-1", "run-1", "--output-dir"},
	} {
		t.Run(name, func(t *testing.T) {
			serveRunFiles(t, api.SandboxDesktopRunSucceeded, files, "", bodies)
			dir := filepath.Join(t.TempDir(), "out")
			if code := main.Run(append(args, dir)); code != 0 {
				t.Fatalf("exit %d", code)
			}
			for name, want := range bodies {
				if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v", name, got, err)
				}
			}
			// A second save replaces nothing.
			if err := os.WriteFile(filepath.Join(dir, "leads.csv"), []byte("mine"), 0o600); err != nil {
				t.Fatal(err)
			}
			if code := main.Run(append(args, dir)); code == 0 {
				t.Error("saved over a file that was there")
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "leads.csv")); string(got) != "mine" {
				t.Errorf("the file that was there is now %q", got)
			}
		})
	}
}

func TestSandboxDesktopRunFilesRefusals(t *testing.T) {
	download := func(dir string) []string {
		return []string{"sandbox-desktop", "runs", "download", "sbx-1", "run-1", "--output-dir", dir}
	}
	for name, tc := range map[string]struct {
		file       api.SandboxDesktopRunFile
		body, lost string
		state      string
	}{
		"another digest":    {file: runFile("a.txt", "good"), body: "evil"},
		"another size":      {file: runFile("a.txt", "good"), body: "good and more"},
		"outside the dir":   {file: runFile("../a.txt", "x"), body: "x"},
		"an absolute path":  {file: runFile("/tmp/a.txt", "x"), body: "x"},
		"files lost":        {lost: "the desktop ended before the files were saved"},
		"a run still going": {file: runFile("a.txt", "x"), body: "x", state: api.SandboxDesktopRunActing},
	} {
		t.Run(name, func(t *testing.T) {
			state := tc.state
			if state == "" {
				state = api.SandboxDesktopRunSucceeded
			}
			var files []api.SandboxDesktopRunFile
			if tc.lost == "" {
				files = append(files, tc.file)
			}
			serveRunFiles(t, state, files, tc.lost, map[string]string{tc.file.Name: tc.body})
			parent := t.TempDir()
			if code := main.Run(download(filepath.Join(parent, "out"))); code == 0 {
				t.Error("exit 0")
			}
			_ = filepath.WalkDir(parent, func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					t.Errorf("left %s behind", path)
				}
				return nil
			})
		})
	}
	// A directory that is a link out of --output-dir is not followed.
	serveRunFiles(t, api.SandboxDesktopRunSucceeded, []api.SandboxDesktopRunFile{runFile("q4/a.txt", "x")}, "", map[string]string{"q4/a.txt": "x"})
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "q4")); err != nil {
		t.Fatal(err)
	}
	if code := main.Run(download(dir)); code == 0 {
		t.Error("saved through a link")
	}
	if left, _ := os.ReadDir(outside); len(left) != 0 {
		t.Errorf("wrote outside the directory: %v", left)
	}
	if code := main.Run(desktopRunArgs("--output-dir", dir, "--no-wait")); code == 0 {
		t.Error("--output-dir with --no-wait: exit 0")
	}
	if code := main.Run(desktopRunArgs("sbx-1", "--output-dir", dir)); code == 0 {
		t.Error("--output-dir for a session's run: exit 0")
	}
}

// adr: 20261215080439 amendment 8 — a download that broke off is finished by
// the same command, and one bad file does not stop the others.
func TestSandboxDesktopRunFilesDownloadAgain(t *testing.T) {
	files := []api.SandboxDesktopRunFile{runFile("a.txt", "one"), runFile("b.txt", "two"), runFile("c.txt", "three")}
	args := []string{"sandbox-desktop", "runs", "download", "sbx-1", "run-1", "--output-dir", filepath.Join(t.TempDir(), "out")}
	dir := args[len(args)-1]
	serveRunFiles(t, api.SandboxDesktopRunSucceeded, files, "", map[string]string{"a.txt": "one", "b.txt": "cut", "c.txt": "three"})
	if code := main.Run(args); code == 0 {
		t.Error("a broken file: exit 0")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "c.txt")); err != nil || string(got) != "three" {
		t.Errorf("the file after the broken one = %q, %v", got, err)
	}
	// a.txt is not asked for again: its body would not match now.
	serveRunFiles(t, api.SandboxDesktopRunSucceeded, files, "", map[string]string{"a.txt": "???", "b.txt": "two", "c.txt": "?????"})
	if code := main.Run(args); code != 0 {
		t.Errorf("again: exit %d", code)
	}
	for name, want := range map[string]string{"a.txt": "one", "b.txt": "two", "c.txt": "three"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
}
