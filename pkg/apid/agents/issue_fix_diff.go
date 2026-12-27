// adr: 20261226173000
package agents

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rogpeppe/go-internal/diff"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// sourceFile is a file of the commit a fix changes. Its content is nil when
// it is over the limit a patch is made for.
type sourceFile struct {
	mode    string
	content []byte
	large   bool
}

// readSourceFiles reads the files of a GitHub archive that want names. GitHub
// puts everything in one top-level directory.
func readSourceFiles(ctx context.Context, archive io.Reader, want map[string]bool, maxBytes int64) (map[string]sourceFile, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("read the source archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	limited := &io.LimitedReader{R: gz, N: maxBytes + 1}
	tr := tar.NewReader(limited)
	out := make(map[string]sourceFile, len(want))
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		switch {
		case limited.N <= 0: // Also where it falls between two files and reads as the end.
			return nil, errors.New("the source archive is over the limit")
		case errors.Is(err, io.EOF):
			return out, nil
		case err != nil:
			return nil, fmt.Errorf("read the source archive: %w", err)
		case h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink:
			continue
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !want[name] {
			continue
		}
		f := sourceFile{mode: agentrunproto.ModeFile}
		switch {
		case h.Typeflag == tar.TypeSymlink:
			f.mode, f.content = agentrunproto.ModeSymlink, []byte(h.Linkname)
		case h.Size > api.AgentRepositoryChangesMaxBytes:
			f.large = true
		default:
			if f.content, err = io.ReadAll(tr); err != nil {
				return nil, fmt.Errorf("read the source archive: %w", err)
			}
		}
		if h.Typeflag == tar.TypeReg && h.Mode&0o111 != 0 {
			f.mode = agentrunproto.ModeExecutable
		}
		out[name] = f
	}
}

// fixFiles is what the run changed, as a reader sees it. source is nil when
// the commit could not be read. A patch is never cut: past the limit a file
// says so instead.
func fixFiles(changes []agentrunproto.RepositoryChange, source map[string]sourceFile) []api.IssueFixFile {
	out := make([]api.IssueFixFile, 0, len(changes))
	left := api.IssueFixPatchMaxBytes
	for _, c := range changes {
		old, tracked := source[c.Path]
		f := api.IssueFixFile{Path: showHidden(c.Path), Change: api.IssueFixFileModified, Mode: c.Mode, SizeBytes: len(c.Content)}
		from, to := patchLabel("a/", c.Path), patchLabel("b/", c.Path)
		switch {
		case c.Deleted:
			f.Change, to = api.IssueFixFileDeleted, "/dev/null"
		case source != nil && !tracked:
			f.Change, from = api.IssueFixFileAdded, "/dev/null"
		}
		if tracked && !c.Deleted && old.mode != c.Mode {
			f.OldMode = old.mode
		}
		switch {
		case source == nil:
			f.PatchOmitted = api.IssueFixPatchSourceUnavailable
		case old.large:
			f.PatchOmitted = api.IssueFixPatchTooLarge
		case !isText(old.content) || !isText(c.Content):
			f.PatchOmitted = api.IssueFixPatchBinary
		case tracked && !c.Deleted && bytes.Equal(old.content, c.Content):
			f.PatchOmitted = api.IssueFixPatchModeOnly
		case len(old.content) == 0 && len(c.Content) == 0:
			f.PatchOmitted = api.IssueFixPatchEmpty
		default:
			patch := showHidden(string(diff.Diff(from, old.content, to, c.Content)))
			if len(patch) > left {
				f.PatchOmitted = api.IssueFixPatchTooLarge
				break
			}
			left -= len(patch)
			f.Patch = patch
		}
		out = append(out, f)
	}
	return out
}

func isText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

// patchLabel keeps line breaks in a name out of the patch's headers.
func patchLabel(prefix, name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || r == '"' || r == '\\' }) {
		return strconv.Quote(prefix + name)
	}
	return prefix + name
}

// showHidden writes the characters a reader cannot see, or that reorder what
// they see, as <U+202E>, so a change cannot hide in the diff.
func showHidden(s string) string {
	if !strings.ContainsFunc(s, hiddenRune) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if hiddenRune(r) {
			fmt.Fprintf(&b, "<U+%04X>", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hiddenRune(r rune) bool {
	if r == '\n' || r == '\t' || r >= ' ' && r <= '~' {
		return false
	}
	return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Z, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}
