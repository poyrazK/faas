package main

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/rogpeppe/go-internal/diff"

	"github.com/onebox-faas/faas/pkg/api"
)

// compare orders changes before grouping them, so a single cursor works
// across additions, modifications and deletions. The baseline never moves.
func (q *workspaceScan) compare(base *workspaceBaseline, req api.SandboxWorkspaceDiffRequest) (api.SandboxWorkspaceDiff, error) {
	out := api.SandboxWorkspaceDiff{BaselineID: req.BaselineID, Added: []string{}, Modified: []string{}, Deleted: []string{}}
	var names []string
	for name, old := range base.files {
		if current := q.tree.files[name]; current == nil || old.meta != current.meta {
			names = append(names, name)
		}
	}
	for name := range q.tree.files {
		if base.files[name] == nil {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	out.TotalChanges = len(names)
	limit := req.Limit
	if limit == 0 {
		limit = api.SandboxWorkspaceMaxChanges
	}
	// Reserve space for the envelope. Account for JSON escaping in each
	// path, optional detail and the potential cursor. Never split a patch.
	used := 512
	last := ""
	for _, name := range names {
		if name <= req.After {
			continue
		}
		if limit == 0 {
			out.NextAfter = last
			break
		}
		if err := q.check(); err != nil {
			return out, err
		}
		old, current := base.files[name], q.tree.files[name]
		pathJSON, err := json.Marshal(name)
		if err != nil {
			return out, err
		}
		cost := len(pathJSON) + 1
		var detail api.SandboxWorkspaceChange
		if req.IncludePatches {
			detail = workspaceChange(name, old, current)
			raw, err := json.Marshal(detail)
			if err != nil {
				return out, err
			}
			// A single oversized change must still advance the cursor.
			if last == "" && used+cost+len(raw)+1+len(pathJSON) > api.SandboxWorkspaceMaxResponseBytes {
				detail.Patch, detail.PatchOmitted = "", "patch_too_large"
				raw, err = json.Marshal(detail)
				if err != nil {
					return out, err
				}
			}
			cost += len(raw) + 1
		}
		if used+cost+len(pathJSON) > api.SandboxWorkspaceMaxResponseBytes {
			out.NextAfter = last
			break
		}
		if req.IncludePatches {
			out.Details = append(out.Details, detail)
		}
		switch {
		case old == nil:
			out.Added = append(out.Added, name)
		case current == nil:
			out.Deleted = append(out.Deleted, name)
		default:
			out.Modified = append(out.Modified, name)
		}
		last = name
		used += cost
		limit--
	}
	return out, q.check()
}

func workspaceChange(name string, old, current *trackedFile) api.SandboxWorkspaceChange {
	change := api.SandboxWorkspaceChange{Path: name}
	from, to := "/dev/null", "/dev/null"
	var before, after []byte
	if old != nil {
		change.Before = &old.meta
		change.PatchOmitted = old.omitted
		before = old.text
		from = workspaceDiffLabel("a/" + name)
	}
	if current != nil {
		change.After = &current.meta
		if change.PatchOmitted == "" {
			change.PatchOmitted = current.omitted
		}
		after = current.text
		to = workspaceDiffLabel("b/" + name)
	}
	switch {
	case old != nil && current != nil && old.meta.SHA256 == current.meta.SHA256:
		change.PatchOmitted = "permissions_only"
	case change.PatchOmitted != "":
		// Neither a binary file nor missing retained text is an empty file.
	case len(before) == 0 && len(after) == 0:
		change.PatchOmitted = "empty_file"
	default:
		change.Patch = string(diff.Diff(from, before, to, after))
	}
	return change
}

func diffForWorkspaceEdit(name string, before, after []byte) string {
	return string(diff.Diff(workspaceDiffLabel("a/"+name), before, workspaceDiffLabel("b/"+name), after))
}

// Keep control characters in filenames out of the unified diff headers.
func workspaceDiffLabel(label string) string {
	if strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) || r == '"' || r == '\\' }) {
		return strconv.Quote(label)
	}
	return label
}
