package main_test

// adr: 20261027090013 §12 amendment 2026-12-17 — `gregale sandbox sdk
// list|download` lists the beta SDK package files and downloads them,
// refusing a file whose checksum does not match the listing.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func serveSandboxSDK(t *testing.T, files map[string]string, corrupt string) {
	t.Helper()
	listing := api.SandboxSDK{Version: "0.1.0-beta.1"}
	for _, name := range []string{"gregale-sandbox-e2b-0.1.0-beta.1.tgz", "gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl"} {
		body := files[name]
		sum := sha256.Sum256([]byte(body))
		kind := "npm"
		if strings.HasSuffix(name, ".whl") {
			kind = "python"
		}
		listing.Files = append(listing.Files, api.SandboxSDKFile{Name: name, Kind: kind, SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:])})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/sandbox-sdk" {
			_ = json.NewEncoder(w).Encode(listing)
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, "/v1/sandbox-sdk/")
		body, found := files[name]
		if !ok || !found {
			http.NotFound(w, r)
			return
		}
		if name == corrupt {
			body = strings.Repeat("z", len(body))
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func runSandboxSDK(t *testing.T, args ...string) (int, string) {
	t.Helper()
	out, restore := main.CaptureStdout(t)
	code := main.Run(append([]string{"sandbox", "sdk"}, args...))
	restore()
	return code, out.String()
}

func TestSandboxSDKCommands(t *testing.T) {
	files := map[string]string{
		"gregale-sandbox-e2b-0.1.0-beta.1.tgz":         "npm-bytes",
		"gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl": "wheel-bytes",
	}
	cases := []struct {
		name    string
		args    []string
		corrupt string
		code    int
		want    []string // files written
		output  string
	}{
		{name: "list", args: []string{"list"}, output: "Sandbox SDK 0.1.0-beta.1"},
		{name: "every file", args: []string{"download"}, want: []string{"gregale-sandbox-e2b-0.1.0-beta.1.tgz", "gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl"}, output: "Downloaded 2"},
		{name: "by kind", args: []string{"download", "--kind", "python"}, want: []string{"gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl"}, output: "Downloaded 1"},
		{name: "by name", args: []string{"download", "gregale-sandbox-e2b-0.1.0-beta.1.tgz"}, want: []string{"gregale-sandbox-e2b-0.1.0-beta.1.tgz"}, output: "Downloaded 1"},
		{name: "unknown name", args: []string{"download", "nope.whl"}, code: 1},
		{name: "bad kind", args: []string{"download", "--kind", "ruby"}, code: 1},
		{name: "flag after a name", args: []string{"download", "gregale-sandbox-e2b-0.1.0-beta.1.tgz", "--kind", "npm"}, code: 1},
		{name: "checksum mismatch", args: []string{"download"}, corrupt: "gregale-sandbox-e2b-0.1.0-beta.1.tgz", code: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			serveSandboxSDK(t, files, tc.corrupt)
			dir := t.TempDir()
			args := tc.args
			if len(args) > 0 && args[0] == "download" {
				args = append([]string{"download", "--dir", dir}, args[1:]...)
			}
			code, out := runSandboxSDK(t, args...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d\n%s", code, tc.code, out)
			}
			if !strings.Contains(out, tc.output) {
				t.Fatalf("output lacks %q:\n%s", tc.output, out)
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != len(tc.want) {
				t.Fatalf("wrote %d files, want %v", len(entries), tc.want)
			}
			for _, name := range tc.want {
				got, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || string(got) != files[name] {
					t.Fatalf("%s = %q, %v", name, got, err)
				}
			}
		})
	}
}

func TestSandboxSDKListJSON(t *testing.T) {
	serveSandboxSDK(t, map[string]string{"gregale-sandbox-e2b-0.1.0-beta.1.tgz": "npm-bytes", "gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl": "wheel-bytes"}, "")
	out, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "sandbox-sdk", "list"})
	restore()
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	var got api.SandboxSDK
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Version != "0.1.0-beta.1" || len(got.Files) != 2 {
		t.Fatalf("list --json = %s (%v)", out, err)
	}
}
