package mcpmanagement

// gregale_sync_sandbox_workspace (ADR-20261218140941 slice 5): keep a local
// directory and a sandbox workspace directory in step, through the serving
// CLI's `sandbox session sync`. The directory is the caller's, so the tool
// is listed on local connections only. So is gregale_undo_sandbox_sync,
// through `sandbox session undo`.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxSyncTool     = "gregale_sync_sandbox_workspace"
	sandboxSyncUndoTool = "gregale_undo_sandbox_sync"
)

func init() {
	toolsetOf[sandboxSyncTool] = ToolsetSandbox
	toolsetOf[sandboxSyncUndoTool] = ToolsetSandbox
}

type syncSandboxWorkspaceArgs struct {
	SandboxID    string                  `json:"sandbox_id" jsonschema:"Ready or frozen sandbox session ID"`
	Path         string                  `json:"path" jsonschema:"Absolute local directory to sync"`
	To           string                  `json:"to,omitempty" jsonschema:"Directory inside the sandbox workspace; defaults to /workspace"`
	Direction    string                  `json:"direction,omitempty" jsonschema:"both (default), push (local to sandbox only) or pull (sandbox to local only)"`
	OnConflict   string                  `json:"on_conflict,omitempty" jsonschema:"A path changed on both sides: fail (default, nothing changes), local, remote or keep-both"`
	AllowDeletes bool                    `json:"allow_deletes,omitempty" jsonschema:"Make deletes a sync otherwise refuses: more than 50 files, or over a quarter of the synced files. Ask the user first"`
	DryRun       bool                    `json:"dry_run,omitempty" jsonschema:"Report what would change without changing anything"`
	Resolved     []sandboxSyncResolution `json:"resolved,omitempty" jsonschema:"Conflicts you resolved by editing the local file: each path with the remote version its conflict reported. The sync sends your file over that version, and reports the conflict again if the sandbox changed since"`
	NoGit        bool                    `json:"no_git,omitempty" jsonschema:"Send the whole tree on a first sync instead of letting the sandbox fetch the repository's commit from origin"`
}

// sandboxSyncResolution is a conflict the agent resolved in the local file.
type sandboxSyncResolution struct {
	Path   string `json:"path" jsonschema:"The conflict's path"`
	Remote string `json:"remote" jsonschema:"The conflict's remote version, as reported"`
}

func registerSandboxSync(s *mcp.Server, m *management) {
	// The directory and its state live on the caller's machine: local
	// connections only, as for local deploys.
	if m.opts.LocalCLI == nil || m.remote() || m.sandboxAccess() != nil || !m.sandboxWrites() {
		return
	}
	registerTool(s, m, sandboxSyncUndoTool, "List or bring back the local files workspace syncs replaced or deleted. Without from it lists the last 7 days' syncs of the directory, newest first; with from (an ID, or latest) it restores what that sync replaced, or only path. A file changed since that sync stops the restore, which then changes nothing. The next sync sends the restored files to the sandbox. Files a sync replaced in the sandbox are not kept.", false, m.undoSandboxSync)
	registerTool(s, m, sandboxSyncTool, "Sync a local directory with a sandbox session's workspace directory, sending only what changed each way since the last sync (content hashes, .gitignore respected, .git never sent; large files as chunks). A text file edited on both sides is merged when the edits are on different lines, and listed in merged. Any other path changed on both sides stops the sync and is reported in sync_conflicts unless on_conflict says which version to keep. A fork's first sync starts from its source session's last one, so its edits are not conflicts. A first sync of a Git repository lets the sandbox fetch its commit from origin. Conflicts come back as applied=false with each path's conflicting lines (base, local and remote): edit the local file to what both sides should hold and call again with resolved, or use on_conflict to pick a side; detail says whether files pulled from the sandbox were kept. A sync that would delete many files changes nothing and answers applied=false with code sandbox_sync_bulk_delete. Run it again after changes.", false, m.syncSandboxWorkspace)
}

func (m *management) syncSandboxWorkspace(ctx context.Context, a syncSandboxWorkspaceArgs) (any, error) {
	if strings.TrimSpace(a.SandboxID) == "" || strings.HasPrefix(a.SandboxID, "-") {
		return nil, invalid("invalid_argument", "sandbox_id is required")
	}
	dir, err := localSyncDir(a.Path)
	if err != nil {
		return nil, err
	}
	args := []string{"sandbox", "session", "sync", a.SandboxID, dir}
	if a.To != "" {
		args = append(args, "--to", a.To)
	}
	if a.Direction != "" {
		args = append(args, "--direction", a.Direction)
	}
	if a.OnConflict != "" {
		args = append(args, "--on-conflict", a.OnConflict)
	}
	if a.AllowDeletes {
		args = append(args, "--allow-deletes")
	}
	for _, r := range a.Resolved {
		args = append(args, "--resolved", r.Remote+"="+r.Path)
	}
	if a.DryRun {
		args = append(args, "--dry-run")
	}
	if a.NoGit {
		args = append(args, "--git=false")
	}
	out, err := m.runCLI(ctx, args, nil)
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncConflict {
		// Conflicts are an answer, not a failure: the agent picks
		// on_conflict or resolves the paths. The detail says what changed:
		// nothing, or (when the push met the conflict) the pulled files.
		return map[string]any{"applied": false, "code": api.CodeSandboxSyncConflict, "detail": apiErr.Problem.Detail,
			"conflicts": m.sandboxSyncConflictText(ctx, a, dir, apiErr.Problem.SyncConflicts),
			"next":      "edit each local file to what both sides should hold and call again with resolved (its path and remote version), or call again with on_conflict local, remote or keep-both"}, nil
	}
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncBulkDelete {
		return map[string]any{"applied": false, "code": api.CodeSandboxSyncBulkDelete, "detail": apiErr.Problem.Detail,
			"next": "check with the user that these files were meant to be deleted, then call again with allow_deletes true"}, nil
	}
	if err != nil {
		return nil, err
	}
	var report map[string]any
	if err := json.Unmarshal(out, &report); err != nil {
		return nil, invalid("cli_failed", "gregale sandbox session sync did not answer JSON")
	}
	return report, nil
}

// sandboxSyncConflictText answers the conflicts with their text, or, when
// that cannot be read, as they were reported.
func (m *management) sandboxSyncConflictText(ctx context.Context, a syncSandboxWorkspaceArgs, dir string, reported []api.SandboxSyncConflict) any {
	if a.Direction == "pull" || a.OnConflict != "" && a.OnConflict != "fail" {
		return reported // a file edited here while the pull ran
	}
	args := []string{"sandbox", "session", "sync", a.SandboxID, dir, "--show-conflicts"}
	if a.To != "" {
		args = append(args, "--to", a.To)
	}
	if a.Direction != "" {
		args = append(args, "--direction", a.Direction)
	}
	for _, r := range a.Resolved {
		args = append(args, "--resolved", r.Remote+"="+r.Path)
	}
	out, err := m.runCLI(ctx, args, nil)
	var shown struct {
		Conflicts []json.RawMessage `json:"conflicts"`
	}
	if err != nil || json.Unmarshal(out, &shown) != nil || len(shown.Conflicts) == 0 {
		return reported
	}
	return shown.Conflicts
}

type undoSandboxSyncArgs struct {
	Path  string `json:"path" jsonschema:"Absolute local directory that was synced"`
	From  string `json:"from,omitempty" jsonschema:"The sync to undo: an ID from the list, or latest; omit to list"`
	File  string `json:"file,omitempty" jsonschema:"Restore this file or directory only, relative to path"`
	Force bool   `json:"force,omitempty" jsonschema:"Restore files that changed since that sync too; what they replace is kept as well"`
}

func (m *management) undoSandboxSync(ctx context.Context, a undoSandboxSyncArgs) (any, error) {
	dir, err := localSyncDir(a.Path)
	if err != nil {
		return nil, err
	}
	if a.From == "" && (a.File != "" || a.Force) {
		return nil, invalid("invalid_argument", "file and force need from, the sync to undo")
	}
	args := []string{"sandbox", "session", "undo", dir}
	if a.From != "" {
		args = append(args, "--from="+a.From)
	}
	if a.File != "" {
		args = append(args, "--path="+a.File)
	}
	if a.Force {
		args = append(args, "--force")
	}
	out, err := m.runCLI(ctx, args, nil)
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncConflict {
		return map[string]any{"restored": 0, "code": api.CodeSandboxSyncConflict, "detail": apiErr.Problem.Detail,
			"next": "check with the user, then call again with force true to restore them anyway"}, nil
	}
	if err != nil {
		return nil, err
	}
	var report map[string]any
	if err := json.Unmarshal(out, &report); err != nil {
		return nil, invalid("cli_failed", "gregale sandbox session undo did not answer JSON")
	}
	return report, nil
}

// localSyncDir accepts an existing, absolute directory that is not the
// filesystem root or the home directory or one of its ancestors.
func localSyncDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", invalid("invalid_path", "path must be an absolute directory path")
	}
	dir := filepath.Clean(path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", invalid("invalid_path", "path must be an existing directory, not a file or symbolic link")
	}
	home, _ := os.UserHomeDir()
	if dir == filepath.Dir(dir) || home != "" && (dir == home || strings.HasPrefix(home, dir+string(filepath.Separator))) {
		return "", invalid("invalid_path", "refusing to sync the filesystem root or the home directory; choose the project directory")
	}
	return dir, nil
}
