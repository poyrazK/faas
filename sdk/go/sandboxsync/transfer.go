//go:build go1.25

package sandboxsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// TransferOptions says what Transfer brings.
type TransferOptions struct {
	// Dir is the directory to read in the first session, inside /workspace
	// (default all of it), and ToDir the one to change in the second
	// (default Dir).
	Dir, ToDir string
	// OnConflict decides a path changed in both: TransferFail (default,
	// nothing changes), TransferFrom or TransferTo. What merges is merged
	// first, unless NoMerge is set.
	OnConflict string
	// Only takes just these paths; Selected.Version is a TransferChange's.
	Only []Selected
	// AllowDeletes makes deletes a transfer otherwise stops at: more than 50
	// files, or over a quarter of the common ones.
	AllowDeletes bool
	// NoMerge reports a text file edited in both as a conflict instead of
	// merging edits on different lines.
	NoMerge bool
	DryRun  bool
}

// Conflict policies of a transfer.
const (
	TransferFail = "fail"
	// TransferFrom takes the first session's version.
	TransferFrom = "from"
	// TransferTo keeps the second's.
	TransferTo = "to"
)

// TransferChange is one change to the second session: put, delete or merge,
// and mkdir or rmdir for an empty directory.
type TransferChange struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	// Version is the first session's version of the file.
	Version string `json:"version,omitempty"`
}

// TransferConflict is a path that changed in both sessions since they last
// had the same version, Base.
type TransferConflict struct {
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`
	Base string `json:"base"`
}

// TransferResult is what a transfer did, or would do.
type TransferResult struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Applied is false on a dry run, and when conflicts or held deletes
	// stopped it: nothing changed.
	Applied bool `json:"applied"`
	// First is a transfer between sessions with no starting point on record:
	// every file that differs is then a conflict.
	First     bool               `json:"first,omitempty"`
	Changes   []TransferChange   `json:"changes"`
	Written   int                `json:"written"`
	Deleted   int                `json:"deleted"`
	Bytes     int64              `json:"bytes"`
	Conflicts []TransferConflict `json:"conflicts,omitempty"`
	// Merged are text files edited in both, whose edits were joined.
	Merged []string `json:"merged,omitempty"`
	// Kept are paths changed only in the second session, LeftOut those Only
	// did not pick.
	Kept        []string    `json:"kept,omitempty"`
	LeftOut     []string    `json:"left_out,omitempty"`
	HeldDeletes *HeldDelete `json:"held_deletes,omitempty"`
	// Totals is the whole length of each list over 1,000 paths, which are cut.
	Totals map[string]int `json:"totals,omitempty"`
	// Note says why the record of this transfer could not be kept.
	Note string `json:"note,omitempty"`
}

type transferPath struct {
	Path    string `json:"path"`
	Version string `json:"version,omitempty"`
}

type transferSource struct {
	SandboxID string `json:"sandbox_id"`
	Token     string `json:"token"`
	Path      string `json:"path"`
}

type transferRequest struct {
	From         transferSource `json:"from"`
	Path         string         `json:"path"`
	OnConflict   string         `json:"on_conflict,omitempty"`
	Only         []transferPath `json:"only,omitempty"`
	AllowDeletes bool           `json:"allow_deletes,omitempty"`
	NoMerge      bool           `json:"no_merge,omitempty"`
	DryRun       bool           `json:"dry_run,omitempty"`
}

// Transfer brings the file changes of one session into another, such as a
// fork's work back into its source. The platform makes it, so nothing passes
// through this process. One call compares up to 50,000 files a side and sends
// up to 256 MiB of changes.
func (c *Client) Transfer(ctx context.Context, fromID, toID string, o TransferOptions) (TransferResult, error) {
	if fromID == toID {
		return TransferResult{}, errors.New("choose two different sessions")
	}
	if o.ToDir == "" {
		o.ToDir = o.Dir
	}
	from, err := workspaceRel(o.Dir)
	if err != nil {
		return TransferResult{}, err
	}
	to, err := workspaceRel(o.ToDir)
	if err != nil {
		return TransferResult{}, err
	}
	only, err := selection(o.Only)
	if err != nil {
		return TransferResult{}, err
	}
	source := &session{c: c, id: fromID}
	if err := source.mint(ctx); err != nil {
		return TransferResult{}, err
	}
	req := transferRequest{From: transferSource{SandboxID: fromID, Token: source.token, Path: from}, Path: to,
		OnConflict: o.OnConflict, AllowDeletes: o.AllowDeletes, NoMerge: o.NoMerge, DryRun: o.DryRun}
	for _, s := range only {
		req.Only = append(req.Only, transferPath(s))
	}
	body, err := json.Marshal(req)
	if err != nil {
		return TransferResult{}, err
	}
	target := &session{c: c, id: toID}
	answer, err := target.data(ctx, http.MethodPost, "/files:transfer", nil, "application/json", "application/json", body)
	if err != nil {
		return TransferResult{}, err
	}
	defer func() { _ = answer.Close() }()
	var res TransferResult
	if err := json.NewDecoder(answer).Decode(&res); err != nil {
		return TransferResult{}, fmt.Errorf("read the transfer: %w", err)
	}
	return res, nil
}
