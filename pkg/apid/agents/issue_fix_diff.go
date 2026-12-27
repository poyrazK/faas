// adr: 20261226173000
package agents

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // Git's object IDs, see gitBlob
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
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
// it is large, over a limit a patch is made for.
type sourceFile struct {
	mode    string
	content []byte
	large   bool
	// object is the Git ID of the content, and differs says that the commit
	// has something else at the path.
	object  string
	differs bool
}

// gitBlob hashes a file of size bytes into its Git object ID.
func gitBlob(size int64) hash.Hash {
	h := sha1.New() //nolint:gosec // Git's object IDs are SHA-1; changes_sha256 is what authorizes a pull request.
	_, _ = fmt.Fprintf(h, "blob %d\x00", size)
	return h
}

// readSourceFiles reads the files of a GitHub archive that want names. GitHub
// puts everything in one top-level directory. maxBytes counts the files alone,
// as the run's checkout does.
func readSourceFiles(ctx context.Context, archive io.Reader, want map[string]bool, maxBytes int64) (map[string]sourceFile, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("read the source archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	out := make(map[string]sourceFile, len(want))
	entries, total, kept := 0, int64(0), int64(0)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		switch {
		case errors.Is(err, io.EOF):
			return out, nil
		case err != nil:
			return nil, fmt.Errorf("read the source archive: %w", err)
		case h.Typeflag == tar.TypeXGlobalHeader:
			continue
		}
		if h.Typeflag == tar.TypeReg {
			total += h.Size
		}
		if entries++; entries > api.AgentCheckoutEntriesMax || total > maxBytes {
			return nil, errors.New("the source archive is over the limit")
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink {
			continue
		}
		_, name, _ := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !want[name] {
			continue
		}
		f := sourceFile{mode: agentrunproto.ModeFile}
		switch h.Typeflag {
		case tar.TypeSymlink:
			f.mode, f.content = agentrunproto.ModeSymlink, []byte(h.Linkname)
			id := gitBlob(int64(len(h.Linkname)))
			_, _ = id.Write(f.content)
			f.object = hex.EncodeToString(id.Sum(nil))
		default:
			id := gitBlob(h.Size)
			f.large = h.Size > api.AgentRepositoryChangesMaxBytes || kept+h.Size > api.IssueFixSourceMaxBytes
			if f.large {
				_, err = io.CopyN(id, tr, h.Size)
			} else {
				kept += h.Size
				f.content, err = io.ReadAll(io.TeeReader(tr, id))
			}
			if err != nil {
				return nil, fmt.Errorf("read the source archive: %w", err)
			}
			f.object = hex.EncodeToString(id.Sum(nil))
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
		if tracked && !c.Deleted && !old.differs && old.mode != c.Mode {
			f.OldMode = old.mode
		}
		switch {
		case source == nil:
			f.PatchOmitted = api.IssueFixPatchSourceUnavailable
		case old.differs:
			f.PatchOmitted = api.IssueFixPatchSourceDiffers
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
