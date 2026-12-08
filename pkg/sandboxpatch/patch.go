package sandboxpatch

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Build returns a bounded diff and the paths it describes. It appends only
// entire file diffs, so a preview always stops at a file boundary.
func Build(ctx context.Context, before, after Tree, preview bool) (api.SandboxJobPatch, error) {
	result := api.SandboxJobPatch{Files: []api.SandboxJobPatchFile{}, Preview: preview}
	paths := make(map[string]file, len(before)+len(after))
	maps.Copy(paths, before)
	maps.Copy(paths, after)
	maxPatch, maxFiles, maxSummary := api.SandboxJobPatchMaxBytes, api.SandboxJobPatchMaxFiles, api.SandboxJobPatchMaxSummaryBytes
	if preview {
		maxPatch, maxFiles, maxSummary = api.SandboxJobPatchPreviewMaxBytes, api.SandboxJobPatchPreviewMaxFiles, api.SandboxJobPatchPreviewSummaryBytes
	}
	var patch bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(paths)) {
		if err := ctx.Err(); err != nil {
			return api.SandboxJobPatch{}, err
		}
		left, right := before[name], after[name]
		if left.kind == right.kind && left.digest == right.digest && left.exec == right.exec {
			continue
		}
		change := api.SandboxJobPatchFile{Path: name, Change: "modified", Format: fileFormat(name, left, right)}
		switch {
		case left.kind == 0:
			change.Change = "added"
		case right.kind == 0:
			change.Change = "deleted"
		}
		result.ChangedFiles++
		if !result.FilesTruncated {
			encoded, _ := json.Marshal(change)
			if len(result.Files) >= maxFiles || len(encoded)+1 > maxSummary {
				result.FilesTruncated = true
			} else {
				result.Files = append(result.Files, change)
				maxSummary -= len(encoded) + 1
			}
		}
		if change.Format != "text" {
			result.UnsupportedFiles++
			continue
		}
		if !result.PatchTruncated {
			section := filePatch(name, left, right)
			if len(section) > maxPatch-patch.Len() {
				result.PatchTruncated = true
			} else {
				patch.WriteString(section)
			}
		}
	}
	result.Patch = patch.String()
	result.Complete = !result.PatchTruncated && result.UnsupportedFiles == 0
	return result, nil
}

func fileFormat(name string, left, right file) string {
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, ".git") {
			return "unsupported_path"
		}
	}
	if left.kind == tar.TypeSymlink || right.kind == tar.TypeSymlink {
		return "unsupported_type"
	}
	// A mode-only change needs no content.
	if left.kind == right.kind && left.digest == right.digest {
		return "text"
	}
	for _, item := range []file{left, right} {
		if item.kind == 0 {
			continue
		}
		if item.binaryPrefix {
			return "binary"
		}
		if item.data == nil {
			return "file_too_large"
		}
		if !textFile(item.data) {
			return "binary"
		}
	}
	return "text"
}

func filePatch(name string, before, after file) string {
	left, right := gitPath("a/"+name), gitPath("b/"+name)
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "diff --git %s %s\n", left, right)
	switch {
	case before.kind == 0:
		_, _ = fmt.Fprintf(&out, "new file mode %s\n", gitMode(after))
		left = "/dev/null"
	case after.kind == 0:
		_, _ = fmt.Fprintf(&out, "deleted file mode %s\n", gitMode(before))
		right = "/dev/null"
	case before.exec != after.exec:
		_, _ = fmt.Fprintf(&out, "old mode %s\nnew mode %s\n", gitMode(before), gitMode(after))
	}
	if before.kind != 0 && after.kind != 0 && before.digest == after.digest || len(before.data) == 0 && len(after.data) == 0 {
		return out.String()
	}
	_, _ = fmt.Fprintf(&out, "--- %s\n+++ %s\n", left, right)
	writeHunk(&out, fileLines(before.data), fileLines(after.data))
	return out.String()
}

func gitMode(f file) string {
	if f.exec {
		return "100755"
	}
	return "100644"
}

// Git uses octal escapes for non-ASCII bytes in its quoted path syntax.
func gitPath(name string) string {
	var out strings.Builder
	out.WriteByte('"')
	for i := 0; i < len(name); i++ {
		b := name[i]
		switch {
		case b == '"' || b == '\\':
			out.WriteByte('\\')
			out.WriteByte(b)
		case b < 32 || b >= 127:
			_, _ = fmt.Fprintf(&out, "\\%03o", b)
		default:
			out.WriteByte(b)
		}
	}
	out.WriteByte('"')
	return out.String()
}

func fileLines(data []byte) [][]byte {
	lines := bytes.SplitAfter(data, []byte{'\n'})
	if len(lines[len(lines)-1]) == 0 {
		return lines[:len(lines)-1]
	}
	return lines
}

// writeHunk retains three surrounding lines and replaces the span between
// the first and last differing lines. No edit-distance work is needed.
func writeHunk(out *strings.Builder, before, after [][]byte) {
	head := 0
	for head < min(len(before), len(after)) && bytes.Equal(before[head], after[head]) {
		head++
	}
	tail := 0
	for tail < min(len(before), len(after))-head && bytes.Equal(before[len(before)-1-tail], after[len(after)-1-tail]) {
		tail++
	}
	start := max(0, head-3)
	oldEnd, newEnd := len(before)-tail, len(after)-tail
	contextEnd := min(tail, 3)
	oldCount, newCount := oldEnd+contextEnd-start, newEnd+contextEnd-start
	oldStart, newStart := start, start
	if oldCount > 0 {
		oldStart++
	}
	if newCount > 0 {
		newStart++
	}
	_, _ = fmt.Fprintf(out, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
	writeLines(out, ' ', before[start:head])
	writeLines(out, '-', before[head:oldEnd])
	writeLines(out, '+', after[head:newEnd])
	writeLines(out, ' ', before[oldEnd:oldEnd+contextEnd])
}

func writeLines(out *strings.Builder, prefix byte, lines [][]byte) {
	for _, line := range lines {
		out.WriteByte(prefix)
		out.Write(line)
		if line[len(line)-1] != '\n' {
			out.WriteString("\n\\ No newline at end of file\n")
		}
	}
}
