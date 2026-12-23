package sandboxes_test

// adr: 20261027090013 §12 amendment 2026-12-17 — GET /v1/sandbox-sdk lists
// the release's sandbox SDK package files and serves each one.

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
)

func writeSDKArchive(t *testing.T, members map[string]string, extra func(*tar.Writer)) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), sandboxes.SDKArchiveName)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(f)
	for _, name := range []string{"./SANDBOX_SDK_VERSION", "./gregale-sandbox-e2b-0.1.0-beta.1.tgz", "./gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl", "./README.txt"} {
		body, ok := members[name]
		if !ok {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if extra != nil {
		extra(tw)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func TestSandboxSDKListsAndServesThePackageFiles(t *testing.T) {
	archive := writeSDKArchive(t, map[string]string{
		"./SANDBOX_SDK_VERSION":                          "0.1.0-beta.1\n",
		"./gregale-sandbox-e2b-0.1.0-beta.1.tgz":         "npm-bytes",
		"./gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl": "wheel-bytes",
		"./README.txt": "not a package",
	}, func(tw *tar.Writer) {
		// A nested file and a link are never served.
		_ = tw.WriteHeader(&tar.Header{Name: "./sub/evil.tgz", Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("x"))
		_ = tw.WriteHeader(&tar.Header{Name: "./link.tgz", Linkname: "/etc/passwd", Typeflag: tar.TypeSymlink})
	})
	h := &sandboxes.Handler{SDKArchive: archive}
	acct := state.Account{ID: "acct-1"}

	rec := httptest.NewRecorder()
	h.SDK(rec, httptest.NewRequest(http.MethodGet, "/v1/sandbox-sdk", nil), acct)
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d %s", rec.Code, rec.Body)
	}
	var got api.SandboxSDK
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := api.SandboxSDK{Version: "0.1.0-beta.1", Files: []api.SandboxSDKFile{
		{Name: "gregale-sandbox-e2b-0.1.0-beta.1.tgz", Kind: "npm", SizeBytes: 9, SHA256: sum("npm-bytes")},
		{Name: "gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl", Kind: "python", SizeBytes: 11, SHA256: sum("wheel-bytes")},
	}}
	if len(got.Files) != len(want.Files) || got.Version != want.Version {
		t.Fatalf("list = %+v, want %+v", got, want)
	}
	for i := range want.Files {
		if got.Files[i] != want.Files[i] {
			t.Fatalf("file %d = %+v, want %+v", i, got.Files[i], want.Files[i])
		}
	}

	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"gregale_sandbox_e2b-0.1.0b1-py3-none-any.whl", http.StatusOK, "wheel-bytes"},
		{"gregale-sandbox-e2b-0.1.0-beta.1.tgz", http.StatusOK, "npm-bytes"},
		{"README.txt", http.StatusNotFound, ""},
		{"SANDBOX_SDK_VERSION", http.StatusNotFound, ""},
		{"evil.tgz", http.StatusNotFound, ""},
		{"link.tgz", http.StatusNotFound, ""},
		{"missing.whl", http.StatusNotFound, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/v1/sandbox-sdk/x", nil)
			req.SetPathValue("file", tc.name)
			rec := httptest.NewRecorder()
			h.SDKFile(rec, req, acct)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.status, rec.Body)
			}
			if tc.status == http.StatusOK && rec.Body.String() != tc.body {
				t.Fatalf("body = %q, want %q", rec.Body, tc.body)
			}
		})
	}
}

func TestSandboxSDKWithoutTheArchiveIsUnsupported(t *testing.T) {
	for name, archive := range map[string]string{
		"no file":    filepath.Join(t.TempDir(), "missing.tar"),
		"no version": writeSDKArchive(t, map[string]string{"./gregale-sandbox-e2b-0.1.0-beta.1.tgz": "x"}, nil),
		"unset":      "",
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			(&sandboxes.Handler{SDKArchive: archive}).SDK(rec, httptest.NewRequest(http.MethodGet, "/v1/sandbox-sdk", nil), state.Account{ID: "a"})
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body)
			}
		})
	}
}
