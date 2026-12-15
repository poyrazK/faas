package workspacearchive

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// CreateSource archives a local source directory. When it is inside a Git
// worktree, Git chooses the tracked and unignored paths and the archive
// reads their current working-tree contents.
func CreateSource(ctx context.Context, w io.Writer, source string, maxBytes int64, maxEntries int) error {
	_, err := CreateSourceWithSize(ctx, w, source, maxBytes, maxEntries)
	return err
}

// CreateSourceWithSize also reports the unpacked bytes selected for the archive.
func CreateSourceWithSize(ctx context.Context, w io.Writer, source string, maxBytes int64, maxEntries int) (int64, error) {
	absolute, err := filepath.Abs(source)
	if err != nil {
		return 0, err
	}
	info, err := os.Lstat(absolute)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, errors.New("the sandbox source must be a directory")
	}
	// A directory reached through an ancestor symlink can still be inside
	// a worktree. Discover Git and read files from the same physical path.
	absolute, err = filepath.EvalSymlinks(absolute)
	if err != nil {
		return 0, err
	}
	inside, err := hasGitWorktree(absolute)
	if err != nil {
		return 0, err
	}
	var selected []string
	if inside {
		selected, err = gitSourcePaths(ctx, absolute, maxEntries)
		if err != nil {
			return 0, err
		}
	}
	return createArchive(w, absolute, maxBytes, maxEntries, selected, true)
}

func hasGitWorktree(dir string) (bool, error) {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

func gitSourcePaths(ctx context.Context, source string, maxEntries int) ([]string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-C", source,
		"ls-files", "--cached", "--others", "--exclude-standard", "-z", "--", ".")
	cmd.Env = gitSourceEnvironment(cmd.Environ())
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("list Git working-tree files: %w", err)
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Split(splitGitPath)
	selected := []string{}
	seen := make(map[string]bool)
	for scanner.Scan() {
		name := scanner.Text()
		if strings.HasSuffix(name, "/") || seen[name] {
			continue
		}
		if len(selected) == maxEntries || name == "." || !fs.ValidPath(name) {
			cancel()
			_ = cmd.Wait()
			return nil, errors.New("source paths from Git exceed the archive limits or are invalid")
		}
		seen[name] = true
		selected = append(selected, name)
	}
	if err := scanner.Err(); err != nil {
		cancel()
		_ = cmd.Wait()
		return nil, fmt.Errorf("read Git working-tree paths: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("list Git working-tree files: %w", err)
	}
	slices.Sort(selected)
	return selected, nil
}

// Drop Git's repository-local environment (git rev-parse --local-env-vars)
// and discovery overrides. Git should discover the worktree named by -C.
func gitSourceEnvironment(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
			"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
			"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
			"GIT_COMMON_DIR", "GIT_CEILING_DIRECTORIES", "GIT_DISCOVERY_ACROSS_FILESYSTEM":
			return true
		}
		return false
	})
}

func splitGitPath(data []byte, eof bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, 0); i >= 0 {
		return i + 1, data[:i], nil
	}
	if eof && len(data) != 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	return 0, nil, nil
}

func visitSelected(root *os.Root, selected []string, visit fs.WalkDirFunc) error {
	dirs := make(map[string]bool)
	for _, name := range selected {
		local, err := filepath.Localize(name)
		if err != nil {
			return fmt.Errorf("invalid Git source path %q", name)
		}
		if err := checkSourceParents(root, filepath.Dir(local), dirs); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		info, err := root.Lstat(local)
		if errors.Is(err, fs.ErrNotExist) {
			// A tracked deletion has no bytes to upload.
			continue
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			// Gitlinks name another worktree rather than a file in this one.
			continue
		}
		if err := visit(name, fs.FileInfoToDirEntry(info), nil); err != nil {
			return err
		}
	}
	return nil
}

func checkSourceParents(root *os.Root, dir string, checked map[string]bool) error {
	if dir == "." || checked[dir] {
		return nil
	}
	if err := checkSourceParents(root, filepath.Dir(dir), checked); err != nil {
		return err
	}
	info, err := root.Lstat(dir)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return fs.ErrNotExist
	}
	if !info.IsDir() {
		return fmt.Errorf("source parent %q from Git must be a directory", dir)
	}
	checked[dir] = true
	return nil
}
