// adr: 20261206194509 §2, §5 — a storage state action reaches
// gregale-browser act with its workspace path as a flag, never the file;
// paths outside /workspace, a screenshot and remove on an export are refused.

package vmmdgrpc_test

import (
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func storageStateAction(kind string, s *vmmdpb.RunSandboxStorageState) *vmmdpb.RunSandboxAction {
	return &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, StorageState: s, TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
}

func TestStorageStateActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := func(kind string) []string {
		return []string{"gregale-browser", "act", kind, "--max-chars", "4000", "--timeout", "30"}
	}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"import and remove", storageStateAction(api.SandboxBrowserActionStorageStateImport,
			&vmmdpb.RunSandboxStorageState{Path: "/workspace/.gregale-storage-state-1.json", Remove: true}),
			append(head(api.SandboxBrowserActionStorageStateImport), "--path", "/workspace/.gregale-storage-state-1.json", "--remove")},
		{"export to the default", storageStateAction(api.SandboxBrowserActionStorageStateExport, nil),
			head(api.SandboxBrowserActionStorageStateExport)},
		{"export to a path", storageStateAction(api.SandboxBrowserActionStorageStateExport, &vmmdpb.RunSandboxStorageState{Path: "/workspace/s.json"}),
			append(head(api.SandboxBrowserActionStorageStateExport), "--path", "/workspace/s.json")},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	shot := storageStateAction(api.SandboxBrowserActionStorageStateExport, nil)
	shot.Screenshot = true
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"import without a path", storageStateAction(api.SandboxBrowserActionStorageStateImport, nil), "needs storage_state.path"},
		{"a path outside the workspace", storageStateAction(api.SandboxBrowserActionStorageStateImport,
			&vmmdpb.RunSandboxStorageState{Path: "/root/.ssh/id_ed25519"}), "under /workspace"},
		{"an export with remove", storageStateAction(api.SandboxBrowserActionStorageStateExport, &vmmdpb.RunSandboxStorageState{Remove: true}),
			"goes with storage_state_import"},
		{"a screenshot", shot, "takes no screenshot"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web); !strings.Contains(problem, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
}
