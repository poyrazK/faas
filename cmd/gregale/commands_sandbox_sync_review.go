package main

// Reviewing a sync (ADR-20261218140941 amendment 15). `sync --diff` prints
// what the sandbox would change here, as a diff, and changes nothing.
// `sync --only PATH` then takes some of it: every other path stays as it is
// on both sides and is still a change to the next sync. An agent names the
// version it reviewed, `--only VERSION=PATH`, so an edit made in the sandbox
// since is never taken unseen.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/textmerge"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncDiffTextMax bounds the diffs a --json answer holds in all, so
// an agent's context holds them; changes past it are listed without.
const sandboxSyncDiffTextMax = 64 << 10

// sandboxSyncIncoming is one change a sync would make here.
type sandboxSyncIncoming struct {
	Path string `json:"path"`
	// CopyOf is the path --only takes for a keep-both copy.
	CopyOf string `json:"copy_of,omitempty"`
	// Op is put, delete, merge (your edits joined with the sandbox's) or,
	// for an empty directory, mkdir or rmdir.
	Op string `json:"op"`
	// Version is the sandbox's version, for --only VERSION=PATH.
	Version string `json:"version,omitempty"`
	// Diff is the change to the file here, as unified diff hunks.
	Diff string `json:"diff,omitempty"`
	// NoDiff says why there is none.
	NoDiff string `json:"no_diff,omitempty"`
}

type sandboxSyncReview struct {
	SandboxID string `json:"sandbox_id"`
	Local     string `json:"local"`
	Remote    string `json:"remote"`
	// Changes are what the sync would change here; Total counts them when
	// the list is cut.
	Changes []sandboxSyncIncoming `json:"changes"`
	Total   int                   `json:"total"`
	// Outgoing counts what it would change in the sandbox.
	Outgoing int `json:"outgoing"`
	// Conflicts are paths both sides changed, which stop a sync that
	// takes them.
	Conflicts []api.SandboxSyncConflict `json:"conflicts,omitempty"`
}

// parseSandboxSyncOnly reads --only [VERSION=]PATH values.
func parseSandboxSyncOnly(values []string) (wsync.Selection, error) {
	var out wsync.Selection
	for _, v := range values {
		var s wsync.Selected
		s.Path = v
		if version, p, ok := strings.Cut(v, "="); ok && wsync.ValidVersion(version) {
			s.Path, s.Version = p, version
		}
		s.Path = strings.TrimSuffix(strings.TrimPrefix(s.Path, "./"), "/")
		if s.Path != "." && !wsync.ValidPath(s.Path) {
			return nil, fmt.Errorf("--only %q is not a path in the synced directory, or VERSION=PATH as --diff --json reports it", v)
		}
		out = append(out, s)
	}
	return out, nil
}

var errSandboxSyncReview = errors.New("--diff and --only do not go with --watch or --show-conflicts, and --diff not with --dry-run")

// checkSandboxSyncReviewed refuses a sync of paths the sandbox changed since
// they were reviewed.
func checkSandboxSyncReviewed(only wsync.Selection, remote wsync.Index) error {
	changed := only.ChangedSince(remote)
	if len(changed) == 0 {
		return nil
	}
	return fmt.Errorf("the sandbox changed %s since the reviewed version; nothing was changed here. Review it again with --diff", strings.Join(changed, ", "))
}

// showSandboxSyncReview prints what the plan would change here.
func showSandboxSyncReview(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	report sandboxSyncReport, merged sandboxSyncMerged, local, remote wsync.Index) int {
	out := sandboxSyncReview{SandboxID: report.SandboxID, Local: report.Local, Remote: report.Remote, Changes: []sandboxSyncIncoming{}, Conflicts: report.Conflicts}
	var fetch []string
	for _, op := range report.Planned {
		if op.Side != wsync.DirectionPull {
			out.Outgoing++
			continue
		}
		out.Total++
		if len(out.Changes) == sandboxSyncMaxListed {
			continue
		}
		change := sandboxSyncIncoming{Path: op.Path, Op: op.Op, Version: op.Version}
		source := sandboxSyncSourcePath(op.Path, report.KeptBoth)
		if source != op.Path {
			change.CopyOf = source
		}
		if op.Op == wsync.OpPut && wsync.Mergeable(entryAt(remote, source)) {
			fetch = append(fetch, source)
		}
		out.Changes = append(out.Changes, change)
	}
	theirs := map[string][]byte{}
	if len(fetch) > 0 {
		slices.Sort(fetch)
		var err error
		if theirs, err = fetchSandboxSyncTexts(ctx, client, session, rel, root, slices.Compact(fetch)); err != nil {
			return printErr("Could not read the sandbox's versions", err)
		}
	}
	left := sandboxSyncDiffTextMax
	for i := range out.Changes {
		c := &out.Changes[i]
		source := sandboxSyncSourcePath(c.Path, report.KeptBoth)
		now := theirs[source]
		if c.Op == "merge" {
			now = merged.data[c.Path]
		}
		c.Diff, c.NoDiff = sandboxSyncIncomingDiff(root, *c, entryAt(local, c.Path), entryAt(remote, source), now)
		if !jsonOutput {
			continue
		}
		if len(c.Diff) > left {
			c.Diff, c.NoDiff = "", "the diff is too long to show with the others; review it alone with --only"
		}
		left -= len(c.Diff)
	}
	if len(out.Conflicts) > sandboxSyncMaxListed {
		out.Conflicts = out.Conflicts[:sandboxSyncMaxListed]
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxSyncReview(osStdout, out)
	return 0
}

// sandboxSyncSourcePath is the sandbox path a pulled one comes from: a
// keep-both copy's is the path it is a copy of.
func sandboxSyncSourcePath(p string, keptBoth []string) string {
	if source, ok := strings.CutSuffix(p, wsync.ConflictCopySuffix); ok && slices.Contains(keptBoth, source) {
		return source
	}
	return p
}

// sandboxSyncIncomingDiff answers one change's diff, or why there is none.
func sandboxSyncIncomingDiff(root *os.Root, c sandboxSyncIncoming, local, remote *wsync.Entry, now []byte) (string, string) {
	switch {
	case c.Op == wsync.OpMakeDir || c.Op == wsync.OpRemoveDir:
		return "", "it is an empty directory"
	case c.Op == wsync.OpDelete:
		return "", "the sandbox deleted it"
	case remote == nil || remote.Type != wsync.TypeFile || (local != nil && local.Type != wsync.TypeFile):
		return "", "it is a link"
	case !wsync.Mergeable(remote) || (local != nil && !wsync.Mergeable(local)):
		return "", "it is too large to show"
	case c.Op == wsync.OpPut && hashSandboxSyncText(now) != remote.Hash:
		return "", "it changed while it was read; run this again"
	}
	var was []byte
	if local != nil {
		var ok bool
		if was, ok = wsync.ReadEntry(root, *local); !ok {
			return "", "it changed while it was read; run this again"
		}
	}
	if !wsync.IsText(was) || !wsync.IsText(now) {
		return "", "it is not text"
	}
	diff, ok := textmerge.Unified(was, now)
	switch {
	case !ok:
		return "", "the versions are too far apart to compare"
	case len(diff) == 0 && len(now) == 0:
		return "", "it is an empty file"
	case len(diff) == 0:
		return "", "only whether it is executable changes"
	}
	return string(diff), ""
}

func printSandboxSyncReview(w io.Writer, r sandboxSyncReview) {
	if r.Total == 0 {
		_, _ = fmt.Fprintf(w, "Nothing in %s changes %s.\n", r.Remote, r.Local)
	}
	for _, c := range r.Changes {
		_, _ = fmt.Fprintf(w, "%s %s\n", c.Op, c.Path)
		if c.NoDiff != "" {
			_, _ = fmt.Fprintf(w, "  No diff: %s.\n", c.NoDiff)
		}
		_, _ = io.WriteString(w, c.Diff)
	}
	if n := r.Total - len(r.Changes); n > 0 {
		_, _ = fmt.Fprintf(w, "and %d more\n", n)
	}
	for _, c := range r.Conflicts {
		_, _ = fmt.Fprintf(w, "conflict %s (%s)\n", c.Path, sandboxSyncConflictKind(c))
	}
	if r.Outgoing > 0 {
		_, _ = fmt.Fprintf(w, "The sync would also make %d change(s) in the sandbox.\n", r.Outgoing)
	}
	if r.Total > 0 {
		_, _ = fmt.Fprintln(w, "Take all of it with the same sync without --diff, or some with --only PATH (repeatable).")
	}
}
