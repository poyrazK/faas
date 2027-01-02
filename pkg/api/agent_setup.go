package api

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf8"
)

// AgentSetup prepares an agent's checkout before its runs
// (ADR-20261231150500): Run is a shell command, such as "npm ci", that runs
// with network access in a build, and its result is shared by the runs whose
// commits have the same Lockfiles. Without Lockfiles, those of
// AgentSetupKnownLockfiles at the root of the commit are taken.
type AgentSetup struct {
	Run       string   `json:"run"`
	Lockfiles []string `json:"lockfiles,omitempty"`
}

// AgentSetupKnownLockfiles are the lockfiles a setup looks for when it names
// none.
var AgentSetupKnownLockfiles = []string{"package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "uv.lock", "poetry.lock",
	"requirements.txt", "go.sum", "Cargo.lock", "Gemfile.lock"}

// Validate checks the command and the lockfiles' paths.
func (s AgentSetup) Validate() error {
	switch {
	case strings.TrimSpace(s.Run) == "":
		return errors.New("setup needs the command to run, such as npm ci")
	case len(s.Run) > AgentSetupCommandMaxBytes || !utf8.ValidString(s.Run) || strings.ContainsRune(s.Run, 0):
		return fmt.Errorf("setup.run must be text of at most %d bytes", AgentSetupCommandMaxBytes)
	case len(s.Lockfiles) > AgentSetupLockfilesMax:
		return fmt.Errorf("setup.lockfiles has %d entries; at most %d are allowed", len(s.Lockfiles), AgentSetupLockfilesMax)
	}
	for i, name := range s.Lockfiles {
		if !fs.ValidPath(name) || name == "." || len(name) > 512 || strings.ContainsFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return fmt.Errorf("setup.lockfiles[%d]: %q must be a file inside the repository, without . or .. parts", i, name)
		}
		if slices.Contains(s.Lockfiles[:i], name) {
			return fmt.Errorf("setup.lockfiles[%d]: %q is there twice", i, name)
		}
	}
	return nil
}

// States of a run's setup.
const (
	AgentRunSetupPreparing = "preparing"
	AgentRunSetupReady     = "ready"
	AgentRunSetupFailed    = "failed"
	// AgentRunSetupDeleted: it was used and is not stored any more.
	AgentRunSetupDeleted = "deleted"
)

// AgentRunSetup is the setup of a run whose agent has one. LogTail is the end
// of a failed setup's output. FilesNotKept are files of the repository that
// the command changed: a run gets them as they are in its commit.
type AgentRunSetup struct {
	State        string   `json:"state"`
	LogTail      string   `json:"log_tail,omitempty"`
	FilesNotKept []string `json:"files_not_kept,omitempty"`
}
