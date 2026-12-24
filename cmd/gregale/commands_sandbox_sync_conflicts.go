package main

// Resolving sync conflicts (ADR-20261218140941 amendment 9). A stopped sync
// names the paths both sides changed; `sync --show-conflicts` answers the
// text of each, changing nothing. Whoever resolves a path edits the local
// file and names the sandbox version the edit takes into account with
// `--resolved VERSION=PATH`: the sync then sends the local file over that
// version, and over no newer one.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/textmerge"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// sandboxSyncConflictTextMax bounds the text --show-conflicts answers in
// all, so an agent's context holds it; paths past it are listed without.
const sandboxSyncConflictTextMax = 64 << 10

// sandboxSyncConflictView is one conflicting path with its text.
type sandboxSyncConflictView struct {
	api.SandboxSyncConflict
	Kind string `json:"kind"`
	// Places are where a text file's versions disagree. Base is unset when
	// the version both sides last agreed on is not known.
	Places []sandboxSyncConflictPlace `json:"places,omitempty"`
	// NoText says why there are no places.
	NoText string `json:"no_text,omitempty"`
}

type sandboxSyncConflictPlace struct {
	LocalLine  int     `json:"local_line"`
	RemoteLine int     `json:"remote_line"`
	Base       *string `json:"base,omitempty"`
	Local      string  `json:"local"`
	Remote     string  `json:"remote"`
}

type sandboxSyncConflictReport struct {
	SandboxID string                    `json:"sandbox_id"`
	Local     string                    `json:"local"`
	Remote    string                    `json:"remote"`
	Conflicts []sandboxSyncConflictView `json:"conflicts"`
	Total     int                       `json:"total"`
}

// parseSandboxSyncResolved reads --resolved VERSION=PATH values.
func parseSandboxSyncResolved(values []string) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range values {
		version, p, ok := strings.Cut(v, "=")
		if !ok || !wsync.ValidPath(p) || (version != wsync.Absent && !wsync.ValidVersion(version)) {
			return nil, fmt.Errorf("--resolved %q is not VERSION=PATH, as --show-conflicts prints it", v)
		}
		out[p] = version
	}
	return out, nil
}

// resolveSandboxSyncConflicts answers the base as it is once the sandbox
// versions the caller resolved are agreed on: the local file is then an edit
// of that version, which the sync pushes. A path that is no conflict, or
// that changed in the sandbox since, is left as it was.
func resolveSandboxSyncConflicts(o sandboxSyncOptions, base, local, remote wsync.Index) wsync.Index {
	if len(o.Resolved) == 0 {
		return base
	}
	out := maps.Clone(base)
	if out == nil {
		out = wsync.Index{}
	}
	for _, c := range wsync.PlanSync(base, local, remote, o.Direction, wsync.OnConflictFail).Conflicts {
		if v, ok := o.Resolved[c.Path]; !ok || v != c.Remote {
			continue
		}
		if r, ok := remote[c.Path]; ok {
			out[c.Path] = r
		} else {
			delete(out, c.Path)
		}
	}
	return out
}

// showSandboxSyncConflicts prints the conflicts' text.
func showSandboxSyncConflicts(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root, bases sandboxSyncBases,
	report sandboxSyncReport, base, local, remote wsync.Index) int {
	out := sandboxSyncConflictReport{SandboxID: report.SandboxID, Local: report.Local, Remote: report.Remote,
		Conflicts: []sandboxSyncConflictView{}, Total: len(report.Conflicts)}
	listed := report.Conflicts[:min(len(report.Conflicts), sandboxSyncMaxListed)]
	var fetch []string
	for _, c := range listed {
		if mergeableSandboxSyncEntry(entryAt(local, c.Path)) && mergeableSandboxSyncEntry(entryAt(remote, c.Path)) {
			fetch = append(fetch, c.Path)
		}
	}
	theirs := map[string][]byte{}
	if len(fetch) > 0 {
		slices.Sort(fetch)
		var err error
		if theirs, err = fetchSandboxSyncTexts(ctx, client, session, rel, root, fetch); err != nil {
			return printErr("Could not read the sandbox's versions", err)
		}
	}
	left := sandboxSyncConflictTextMax
	for _, c := range listed {
		v := sandboxSyncConflictView{SandboxSyncConflict: c, Kind: sandboxSyncConflictKind(c)}
		places, why := sandboxSyncConflictPlaces(root, bases, entryAt(base, c.Path), entryAt(local, c.Path), entryAt(remote, c.Path), theirs[c.Path])
		size := 0
		for _, p := range places {
			size += len(p.Local) + len(p.Remote)
			if p.Base != nil {
				size += len(*p.Base)
			}
		}
		if size > left {
			places, why = nil, "the conflicting text is too long to show with the others"
		} else {
			left -= size
		}
		v.Places, v.NoText = places, why
		out.Conflicts = append(out.Conflicts, v)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printSandboxSyncConflictText(osStdout, out)
	return 0
}

// sandboxSyncConflictPlaces answers where one path's versions disagree, or
// why that cannot be shown.
func sandboxSyncConflictPlaces(root *os.Root, bases sandboxSyncBases, base, local, remote *wsync.Entry, theirs []byte) ([]sandboxSyncConflictPlace, string) {
	switch {
	case local == nil || remote == nil:
		return nil, "one side deleted it"
	case local.Type != wsync.TypeFile || remote.Type != wsync.TypeFile:
		return nil, "it is a link"
	case !mergeableSandboxSyncEntry(local) || !mergeableSandboxSyncEntry(remote):
		return nil, "it is too large to show"
	}
	ours, ok := readSandboxSyncFile(root, *local)
	if !ok || hashSandboxSyncText(theirs) != remote.Hash {
		return nil, "it changed while it was read; run this again"
	}
	if !isSandboxSyncText(ours) || !isSandboxSyncText(theirs) {
		return nil, "it is not text"
	}
	var found []textmerge.Conflict
	var known bool
	if base != nil && base.Type == wsync.TypeFile {
		var was []byte
		if was, known = bases.get(base.Hash); known {
			found, ok = textmerge.Conflicts(was, ours, theirs)
		}
	}
	if !known {
		found, ok = textmerge.Differences(ours, theirs)
	}
	if !ok {
		return nil, "the versions are too far apart to compare"
	}
	if len(found) == 0 {
		return nil, "the edits are on different lines, but joining them would break the file"
	}
	places := make([]sandboxSyncConflictPlace, 0, len(found))
	for _, f := range found {
		p := sandboxSyncConflictPlace{LocalLine: f.LocalLine, RemoteLine: f.RemoteLine, Local: string(f.Local), Remote: string(f.Remote)}
		if known {
			was := string(f.Base)
			p.Base = &was
		}
		places = append(places, p)
	}
	return places, ""
}

func printSandboxSyncConflictText(w io.Writer, r sandboxSyncConflictReport) {
	if r.Total == 0 {
		_, _ = fmt.Fprintln(w, "No conflicts: a sync can go ahead.")
		return
	}
	text := func(s string) {
		if s != "" && !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		_, _ = io.WriteString(w, s)
	}
	for _, c := range r.Conflicts {
		_, _ = fmt.Fprintf(w, "%s: %s\n", c.Path, c.Kind)
		if c.NoText != "" {
			_, _ = fmt.Fprintf(w, "  No text to show: %s.\n", c.NoText)
		}
		for _, p := range c.Places {
			_, _ = fmt.Fprintf(w, "<<<<<<< here, line %d\n", p.LocalLine)
			text(p.Local)
			if p.Base != nil {
				_, _ = fmt.Fprintln(w, "||||||| after the last sync")
				text(*p.Base)
			}
			_, _ = fmt.Fprintln(w, "=======")
			text(p.Remote)
			_, _ = fmt.Fprintf(w, ">>>>>>> sandbox, line %d\n", p.RemoteLine)
		}
		_, _ = fmt.Fprintf(w, "  Edit %s here to what both should hold, then sync with --resolved '%s=%s'\n\n", c.Path, c.Remote, c.Path)
	}
	if n := r.Total - len(r.Conflicts); n > 0 {
		_, _ = fmt.Fprintf(w, "and %d more\n", n)
	}
}

// errSandboxSyncResolve refuses options that say who wins in another way.
var errSandboxSyncResolve = errors.New("--show-conflicts and --resolved need a two-way or push sync with --on-conflict=fail, and do not go with --watch")
