package api

import "slices"

// Sandbox browser login import and export in Playwright's storageState
// format (ADR-20261206194509).

// The storage state action kinds (§2).
const (
	SandboxBrowserActionStorageStateImport = "storage_state_import"
	SandboxBrowserActionStorageStateExport = "storage_state_export"
)

// SandboxBrowserStorageStateKinds are the storage state action kinds.
var SandboxBrowserStorageStateKinds = []string{SandboxBrowserActionStorageStateImport, SandboxBrowserActionStorageStateExport}

// IsSandboxBrowserStorageStateKind reports whether kind imports or exports
// the browser's storage state.
func IsSandboxBrowserStorageStateKind(kind string) bool {
	return slices.Contains(SandboxBrowserStorageStateKinds, kind)
}

// SandboxBrowserStorageStateDefaultPath is where storage_state_export
// writes without a path.
const SandboxBrowserStorageStateDefaultPath = "/workspace/storage-state.json"

// SandboxBrowserStorageStateTempPrefix starts the workspace path the CLI
// and SDKs write a file to before importing it with remove (§5).
const SandboxBrowserStorageStateTempPrefix = "/workspace/.gregale-storage-state-"

// SandboxBrowserStorageState is a storage state action's fields: the
// workspace file it reads or writes and, for an import, whether to delete
// the file once read. Gregale never holds the file itself (§5).
type SandboxBrowserStorageState struct {
	Path   string `json:"path,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}

// ValidateSandboxBrowserStorageState says why s is not what kind takes, or
// "". Store, apid and vmmd apply the same rules.
func ValidateSandboxBrowserStorageState(kind string, s *SandboxBrowserStorageState) string {
	switch kind {
	case SandboxBrowserActionStorageStateImport:
		if s == nil || s.Path == "" {
			return "storage_state_import needs storage_state.path, a file under /workspace"
		}
	case SandboxBrowserActionStorageStateExport:
		if s == nil {
			return ""
		}
		if s.Remove {
			return "storage_state.remove goes with storage_state_import"
		}
		if s.Path == "" {
			return ""
		}
	default:
		if s != nil {
			return kind + " takes no storage_state"
		}
		return ""
	}
	if !ValidSandboxUploadPath(s.Path) {
		return "storage_state.path must be a clean path of a file under /workspace"
	}
	return ""
}

// SandboxBrowserStorageStateImported is a storage_state_import's result:
// what it loaded and the cookies it skipped (expired or malformed).
type SandboxBrowserStorageStateImported struct {
	Cookies int `json:"cookies"`
	Origins int `json:"origins"`
	Skipped int `json:"skipped,omitempty"`
	// OriginsLeft are origins whose localStorage did not fit the action's
	// timeout and was not loaded (§3).
	OriginsLeft int `json:"origins_left,omitempty"`
}

// SandboxBrowserStorageStateExported is a storage_state_export's result:
// the file it wrote and what it holds, never the values.
type SandboxBrowserStorageStateExported struct {
	Path    string `json:"path"`
	Cookies int    `json:"cookies"`
	Origins int    `json:"origins"`
	Bytes   int64  `json:"bytes"`
	// OriginsLeft are origins, the least recently visited, whose
	// localStorage did not fit the action's timeout (§4).
	OriginsLeft int `json:"origins_left,omitempty"`
}
