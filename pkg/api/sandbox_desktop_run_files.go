package api

import (
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Files a one-call desktop run leaves (ADR-20261215080439 amendment 8): the
// run saves them in SandboxDesktopRunFilesDir, and before it ends vmmd
// copies them to the artifact store, where they outlive its desktop.

// SandboxDesktopRunFilesDir is the run's output folder, in /workspace.
const SandboxDesktopRunFilesDir = "outputs"

// SandboxDesktopActionRunFiles is the action agentd makes and collects the
// output folder with; its text is one of the operations below. Only agentd
// sends it: it is not one of SandboxDesktopActionKinds, so no caller can.
const (
	SandboxDesktopActionRunFiles = "desktop_run_files"

	// SandboxDesktopRunFilesPrepare makes the folder;
	// SandboxDesktopRunFilesPrepareDownloads also has the desktop's browser
	// download into it.
	SandboxDesktopRunFilesPrepare          = "prepare"
	SandboxDesktopRunFilesPrepareDownloads = "prepare_downloads"
	// SandboxDesktopRunFilesCollect stores the folder's files and answers
	// SandboxDesktopRunCollected.
	SandboxDesktopRunFilesCollect = "collect"
)

// Where a run's files are, as its row and its model's prompt say: the
// folder alone, or the folder with the browser's downloads in it. A desktop
// with a saved profile keeps its own Downloads folder.
const (
	SandboxDesktopRunFilesFolder    = "folder"
	SandboxDesktopRunFilesDownloads = "downloads"
)

// SandboxDesktopRunCollected is what a collect stored. N is the file's
// number in its storage key.
type SandboxDesktopRunCollected struct {
	Files []SandboxDesktopRunCollectedFile `json:"files"`
	// LeftOut counts what was in the folder and not kept.
	LeftOut int `json:"left_out,omitempty"`
}

// SandboxDesktopRunCollectedFile is one stored file.
type SandboxDesktopRunCollectedFile struct {
	N      int    `json:"n"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// SandboxDesktopRunFile is a file a run left, in its answer. Name is its
// path in the output folder.
type SandboxDesktopRunFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

// ValidSandboxDesktopRunFileName reports whether name, which the guest
// chose, is one a run's file may have: a clean relative path of at most
// SandboxDesktopRunFileNameMaxBytes without control characters.
func ValidSandboxDesktopRunFileName(name string) bool {
	return name != "." && len(name) <= SandboxDesktopRunFileNameMaxBytes && utf8.ValidString(name) && fs.ValidPath(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}
