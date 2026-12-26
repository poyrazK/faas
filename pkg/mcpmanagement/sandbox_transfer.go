package mcpmanagement

// gregale_transfer_sandbox_files (ADR-20261218140941 amendment 16): bring one
// session's file changes into another. It needs no local directory, so
// remote connections list it too.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const transferSandboxFilesTool = "gregale_transfer_sandbox_files"

// sandboxTransferListed bounds each path list of an answer.
const sandboxTransferListed = 200

type transferSandboxFilesArgs struct {
	From         string                `json:"from_sandbox_id" jsonschema:"Session whose changes to take; it is not changed"`
	To           string                `json:"to_sandbox_id" jsonschema:"Session to change"`
	FromDir      string                `json:"from_dir,omitempty" jsonschema:"Directory in the first session; defaults to /workspace"`
	ToDir        string                `json:"to_dir,omitempty" jsonschema:"Directory in the second session; defaults to from_dir"`
	OnConflict   string                `json:"on_conflict,omitempty" jsonschema:"A path changed in both: fail (default, nothing changes), from (take the first session's) or to (keep the second's); it decides what does not merge"`
	Only         []sandboxSyncSelected `json:"only,omitempty" jsonschema:"Take only these paths, each a file or a directory with everything under it, relative to from_dir; other changes are listed in left_out"`
	AllowDeletes bool                  `json:"allow_deletes,omitempty" jsonschema:"Make deletes a transfer otherwise refuses: more than 50 files, or over a quarter of the common files. Ask the user first"`
	NoMerge      bool                  `json:"no_merge,omitempty" jsonschema:"Report a text file edited in both as a conflict instead of merging edits on different lines"`
	DryRun       bool                  `json:"dry_run,omitempty" jsonschema:"Report the changes and conflicts without changing anything"`
}

func registerSandboxTransfer(s *mcp.Server, m *management) {
	registerTool(s, m, transferSandboxFilesTool, "Bring the file changes of one sandbox session into another, such as a fork's work back into the session it was forked from. Only files that changed in the first session since the two last had the same files are written or deleted; the second session's own edits stay and are listed in kept. A text file edited in both is merged when the edits are on different lines, and listed in merged. Any other file changed in both is a conflict: applied is then false, nothing was changed, and conflicts lists the paths. Read both versions with gregale_read_sandbox_file, write the joined text to the second session, and call again with only that path, on_conflict to and no_merge true; or pick a side for all of them, which still merges what is in merged unless no_merge is given. With first true the sessions have no common starting point on record, so every file that differs is a conflict. .git, node_modules and paths the first session's .gitignore files name are skipped. Of a file of 256 KiB or more only the parts the second session lacks are sent, and chunks counts them. Changes also holds empty directories, as mkdir and rmdir, unless only is given.", false, m.transferSandboxFiles)
}

func (m *management) transferSandboxFiles(ctx context.Context, a transferSandboxFilesArgs) (any, error) {
	o := sandboxtransfer.Options{OnConflict: a.OnConflict, AllowDeletes: a.AllowDeletes, NoMerge: a.NoMerge, DryRun: a.DryRun,
		MaxEntries: api.SandboxTransferEntriesMax, MaxBytes: api.SandboxTransferBytesMax}
	switch a.OnConflict {
	case "", sandboxtransfer.OnConflictFail, sandboxtransfer.OnConflictFrom, sandboxtransfer.OnConflictTo:
	default:
		return nil, invalid("invalid_argument", "on_conflict must be fail, from or to")
	}
	for _, p := range a.Only {
		s, err := sandboxtransfer.CheckOnly(wsync.Selected{Path: p.Path, Version: p.Version})
		if err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
		o.Only = append(o.Only, s)
	}
	if a.FromDir == "" {
		a.FromDir = "/workspace"
	}
	if a.ToDir == "" {
		a.ToDir = a.FromDir
	}
	if a.From == a.To {
		return nil, invalid("invalid_argument", "from_sandbox_id and to_sandbox_id must differ")
	}
	var err error
	if o.From, err = m.transferEnd(ctx, a.From, a.FromDir); err != nil {
		return nil, err
	}
	if o.To, err = m.transferEnd(ctx, a.To, a.ToDir); err != nil {
		return nil, err
	}
	res, err := sandboxtransfer.Run(ctx, m.edgeClient(), o)
	if err != nil {
		var refused sandboxtransfer.Refused
		switch {
		case errors.As(err, &refused):
			return nil, invalid("invalid_argument", string(refused))
		case errors.Is(err, wsync.ErrChanged):
			return nil, invalid("sandbox_changed", "the first session changed while its files were read; nothing was changed. Call again")
		}
		return nil, m.sandboxDataError(a.From, err)
	}
	return res.Capped(sandboxTransferListed), nil
}

func (m *management) transferEnd(ctx context.Context, id, dir string) (sandboxtransfer.End, error) {
	rel, inside := sandboxproto.WorkspacePath("/workspace", dir)
	if !inside {
		return sandboxtransfer.End{}, invalid("invalid_argument", "from_dir and to_dir must be inside /workspace")
	}
	token, err := m.sessionToken(ctx, strings.TrimSpace(id))
	return sandboxtransfer.End{SandboxID: strings.TrimSpace(id), Token: token, Dir: rel}, err
}

// markSandboxFork records a running session's files before it is forked, so
// a transfer can tell a fork's edits from its source's. A fork does without
// when that fails, or when the session is paused.
func (m *management) markSandboxFork(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if token, err := m.sessionToken(ctx, id); err == nil {
		_ = sandboxtransfer.MarkFork(ctx, m.edgeClient(), id, token, api.SandboxTransferEntriesMax)
	}
}
