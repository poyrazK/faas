package agentrunproto

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// Repository changes (ADR-20261224190100). A run whose version opens pull
// requests returns what it changed in its checkout as one output file,
// api.AgentRepositoryChangesFile. The checkout has no Git history, so
// guest-init compares it with the version of each file it unpacked.

// Changes asks for the checkout's changes, within these bounds.
type Changes struct {
	MaxFiles int `json:"max_files"`
	MaxBytes int `json:"max_bytes"`
}

func (c Changes) validate() error {
	if c.MaxFiles < 1 || c.MaxFiles > api.AgentRepositoryChangesMaxFiles || c.MaxBytes < 1 || c.MaxBytes > api.AgentRepositoryChangesMaxBytes {
		return fmt.Errorf("%w: the repository change limits are outside 1-%d files and 1-%d bytes", ErrInvalidRequest,
			api.AgentRepositoryChangesMaxFiles, api.AgentRepositoryChangesMaxBytes)
	}
	return nil
}

// Git file modes a change may have.
const (
	ModeFile       = "100644"
	ModeExecutable = "100755"
	ModeSymlink    = "120000"
)

// RepositoryChange is one added, changed or deleted file. A symlink's
// content is its target.
type RepositoryChange struct {
	Path    string `json:"path"`
	Mode    string `json:"mode,omitempty"`
	Content []byte `json:"content,omitempty"`
	Deleted bool   `json:"deleted,omitempty"`
}

// RepositoryChanges is the content of api.AgentRepositoryChangesFile. Error
// says why Files does not hold the changes.
type RepositoryChanges struct {
	Files []RepositoryChange `json:"files"`
	Error string             `json:"error,omitempty"`
}

// CheckoutBaseline is each unpacked file's version by its path.
type CheckoutBaseline map[string]string

func (b CheckoutBaseline) add(name, mode string, sum []byte) {
	if b != nil {
		b[name] = mode + ":" + hex.EncodeToString(sum)
	}
}

func (b CheckoutBaseline) addSymlink(name, target string) {
	sum := sha256.Sum256([]byte(target))
	b.add(name, ModeSymlink, sum[:])
}

var errChangesTooLarge = errors.New("the changes are over the limit")

// CollectChanges compares the tree in dir with base. New files that the
// repository's .gitignore files name are left out; files it already tracked
// never are. Special files are skipped, and links are not followed. Changes
// past the limits are reported as an Error, not cut.
func CollectChanges(ctx context.Context, dir string, base CheckoutBaseline, limits Changes) (RepositoryChanges, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return RepositoryChanges{}, fmt.Errorf("agentrunproto: open the checkout: %w", err)
	}
	defer func() { _ = root.Close() }()
	c := changeCollector{ctx: ctx, root: root, base: base, limits: limits, matcher: &wsync.Matcher{}}
	err = c.tracked()
	if err == nil {
		err = fs.WalkDir(root.FS(), ".", c.untracked)
	}
	if errors.Is(err, errChangesTooLarge) {
		return RepositoryChanges{Error: fmt.Sprintf("the run changed more than %d files or %d bytes", limits.MaxFiles, limits.MaxBytes)}, nil
	}
	if err != nil {
		return RepositoryChanges{}, fmt.Errorf("agentrunproto: compare the checkout: %w", err)
	}
	return RepositoryChanges{Files: c.files}, nil
}

type changeCollector struct {
	ctx      context.Context
	root     *os.Root
	base     CheckoutBaseline
	limits   Changes
	patterns []string
	matcher  *wsync.Matcher
	files    []RepositoryChange
	bytes    int
}

func (c *changeCollector) add(change RepositoryChange) error {
	c.bytes += len(change.Content)
	if len(c.files) == c.limits.MaxFiles || c.bytes > c.limits.MaxBytes {
		return errChangesTooLarge
	}
	c.files = append(c.files, change)
	return nil
}

// tracked compares every file the checkout came with.
func (c *changeCollector) tracked() error {
	names := make([]string, 0, len(c.base))
	for name := range c.base {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		mode, sum, err := c.version(name)
		if err != nil {
			return err
		}
		switch {
		case mode == "":
			err = c.add(RepositoryChange{Path: name, Deleted: true})
		case mode+":"+sum != c.base[name]:
			err = c.addFile(name, mode)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// version is the file's mode and content digest; mode is "" when there is no
// file or link at name.
func (c *changeCollector) version(name string) (mode, sum string, err error) {
	// What is now behind a link is not in the checkout any more, even when
	// the link leads to a file of that name.
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if info, err := c.root.Lstat(dir); err != nil || !info.IsDir() {
			return "", "", nil //nolint:nilerr // not a file of the checkout any more
		}
	}
	info, err := c.root.Lstat(name)
	if err != nil {
		// Gone, or a parent is now a file or a link out of the tree.
		return "", "", nil //nolint:nilerr // not a file of the checkout any more
	}
	if mode = gitMode(info.Mode()); mode == "" {
		return "", "", nil
	}
	h := sha256.New()
	if mode == ModeSymlink {
		target, err := c.root.Readlink(name)
		if err != nil {
			return "", "", err
		}
		_, _ = io.WriteString(h, target)
	} else {
		f, err := c.root.Open(name) //nolint:forbidigo // the os.Root of the run's checkout; name is a regular file by Lstat, and a link cannot leave the root
		if err != nil {
			return "", "", err
		}
		_, err = io.Copy(h, f)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", "", err
		}
	}
	return mode, hex.EncodeToString(h.Sum(nil)), nil
}

func gitMode(mode fs.FileMode) string {
	switch {
	case mode&fs.ModeSymlink != 0:
		return ModeSymlink
	case !mode.IsRegular():
		return ""
	case mode.Perm()&0o111 != 0:
		return ModeExecutable
	}
	return ModeFile
}

func (c *changeCollector) addFile(name, mode string) error {
	if mode == ModeSymlink {
		target, err := c.root.Readlink(name)
		if err != nil {
			return err
		}
		return c.add(RepositoryChange{Path: name, Mode: mode, Content: []byte(target)})
	}
	content, tooBig, err := readRootFile(c.root, name, c.limits.MaxBytes-c.bytes)
	if err != nil {
		return err
	}
	if tooBig {
		return errChangesTooLarge
	}
	return c.add(RepositoryChange{Path: name, Mode: mode, Content: content})
}

func readRootFile(root *os.Root, name string, limit int) (data []byte, tooBig bool, err error) {
	f, err := root.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()
	data, err = io.ReadAll(io.LimitReader(f, int64(limit)+1))
	return data, len(data) > limit, err
}

// untracked visits what the checkout did not come with.
func (c *changeCollector) untracked(name string, entry fs.DirEntry, walkErr error) error {
	if walkErr != nil {
		return walkErr
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if name != "." && c.matcher.IgnoredEntry(name, entry.IsDir()) {
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	}
	if entry.IsDir() {
		return c.readIgnore(name)
	}
	if _, tracked := c.base[name]; tracked {
		return nil
	}
	mode := gitMode(entry.Type())
	if mode == "" {
		return nil
	}
	if mode == ModeFile {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode = gitMode(info.Mode())
	}
	return c.addFile(name, mode)
}

// readIgnore adds dir's .gitignore, when it has a readable one.
func (c *changeCollector) readIgnore(dir string) error {
	name := path.Join(dir, ".gitignore")
	info, err := c.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		return nil //nolint:nilerr // no ignore file here
	}
	data, tooBig, err := readRootFile(c.root, name, wsync.MaxPatternListBytes)
	if err != nil {
		return err
	}
	lines, parseErr := wsync.ParseIgnoreFile(dir, data)
	if tooBig || parseErr != nil {
		return fmt.Errorf("%s cannot be read", name)
	}
	c.patterns = append(c.patterns, lines...)
	c.matcher, err = wsync.NewMatcher(c.patterns)
	return err
}

// WriteBaseline keeps b for a run that continues this one, and ReadBaseline
// reads it back.
func WriteBaseline(w io.Writer, b CheckoutBaseline) error { return json.NewEncoder(w).Encode(b) }

// ReadBaseline reads what WriteBaseline wrote.
func ReadBaseline(r io.Reader) (CheckoutBaseline, error) {
	var b CheckoutBaseline
	if err := json.NewDecoder(io.LimitReader(r, maxBaselineBytes)).Decode(&b); err != nil {
		return nil, fmt.Errorf("agentrunproto: read the checkout baseline: %w", err)
	}
	for name := range b {
		if !fs.ValidPath(name) || strings.ContainsRune(name, 0) {
			return nil, errors.New("agentrunproto: the checkout baseline names an invalid path")
		}
	}
	return b, nil
}

// maxBaselineBytes fits api.AgentCheckoutEntriesMax entries with long names.
const maxBaselineBytes = 64 << 20
