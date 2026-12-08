package api

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

// adr: 20261206194509 §2 — the storage state kinds take a workspace path;
// only an import needs one and may remove it; other kinds take none.
func TestValidateSandboxBrowserStorageState(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		s          *SandboxBrowserStorageState
		want       string
	}{
		{"import", SandboxBrowserActionStorageStateImport, &SandboxBrowserStorageState{Path: "/workspace/s.json", Remove: true}, ""},
		{"import without a path", SandboxBrowserActionStorageStateImport, nil, "needs storage_state.path"},
		{"import outside the workspace", SandboxBrowserActionStorageStateImport, &SandboxBrowserStorageState{Path: "/etc/shadow"}, "under /workspace"},
		{"import with a dotdot", SandboxBrowserActionStorageStateImport, &SandboxBrowserStorageState{Path: "/workspace/../etc/x"}, "under /workspace"},
		{"export to the default", SandboxBrowserActionStorageStateExport, nil, ""},
		{"export to a path", SandboxBrowserActionStorageStateExport, &SandboxBrowserStorageState{Path: "/workspace/out/s.json"}, ""},
		{"export with remove", SandboxBrowserActionStorageStateExport, &SandboxBrowserStorageState{Remove: true}, "goes with storage_state_import"},
		{"a click with a file", "click", &SandboxBrowserStorageState{Path: "/workspace/s.json"}, "takes no storage_state"},
		{"a click without", "click", nil, ""},
	} {
		got := ValidateSandboxBrowserStorageState(tc.kind, tc.s)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	for _, k := range SandboxBrowserStorageStateKinds {
		if SandboxBrowserDialogKind(k) || IsSandboxBrowserCaptureKind(k) {
			t.Errorf("%s takes a dialog answer or reads the capture", k)
		}
	}
}

func TestSandboxActionRequestStorageState(t *testing.T) {
	var r SandboxActionRequest
	if err := json.Unmarshal([]byte(`{"kind":"storage_state_import","storage_state":{"path":"/workspace/s.json","remove":true}}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.StorageState == nil || *r.StorageState != (SandboxBrowserStorageState{Path: "/workspace/s.json", Remove: true}) {
		t.Fatalf("%+v", r.StorageState)
	}
}

// TestGuestStorageStateBoundsMatchLimits keeps gregale-browser's storage
// state bounds and paths equal to pkg/api's.
func TestGuestStorageStateBoundsMatchLimits(t *testing.T) {
	src, err := os.ReadFile("../../images/agent-base/gregale-browser.mjs")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		fmt.Sprintf("export const STORAGE_STATE_KINDS = ['%s'];", strings.Join(SandboxBrowserStorageStateKinds, "', '")),
		fmt.Sprintf("export const STORAGE_STATE_MAX_BYTES = %d << 20;", SandboxBrowserStorageStateMaxBytes>>20),
		fmt.Sprintf("export const STORAGE_STATE_COOKIES_MAX = %d;", SandboxBrowserStorageStateCookiesMax),
		fmt.Sprintf("export const STORAGE_STATE_ORIGINS_MAX = %d;", SandboxBrowserStorageStateOriginsMax),
		fmt.Sprintf("export const STORAGE_STATE_DEFAULT_PATH = '%s';", SandboxBrowserStorageStateDefaultPath),
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("gregale-browser.mjs does not hold %q", want)
		}
	}
}
