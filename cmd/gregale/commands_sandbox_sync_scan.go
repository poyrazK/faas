package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// scanSandboxSyncLocal reads the local tree of a sync. An ignored file that
// Git tracks (one added with git add -f) is part of the repository, so it
// syncs too: without it the sandbox's checkout shows it as deleted, and a
// commit made there would delete it here. note says why such files stay out.
func scanSandboxSyncLocal(ctx context.Context, root *os.Root, dir string, matcher *wsync.Matcher, hashes *wsync.FileCache) (res wsync.ScanResult, note string, err error) {
	hashes.Begin()
	opts := wsync.ScanOptions{Matcher: matcher, ReadIgnoreFiles: true, Cache: hashes, Dirs: true, SkipUnreadable: true,
		Limits: wsync.ScanLimits{MaxEntries: api.SandboxArchiveEntriesMax, MaxBytes: sandboxTransferMaxBytes()}}
	res, err = wsync.Scan(ctx, root, ".", opts)
	if err != nil {
		return res, "", err
	}
	tracked := localGitRepo{dir: dir}.trackedButIgnored(ctx, res.Matcher)
	if len(tracked) == 0 {
		return res, "", nil
	}
	kept, err := res.Matcher.KeepTracked(tracked)
	if err != nil {
		return res, fmt.Sprintf("%d files are in Git although your ignore files name them. They are too many to sync, so the sandbox does not have them", len(tracked)), nil //nolint:nilerr // the note says it
	}
	// The matcher now holds the nested ignore files, and its last lines are
	// the tracked files': the scan must not read the ignore files after them.
	opts.Matcher, opts.ReadIgnoreFiles = kept, false
	res, err = wsync.Scan(ctx, root, ".", opts)
	return res, "", err
}

// saySkipped names the files that stay here although no rule skips them.
func (o sandboxSyncOptions) saySkipped(skipped []wsync.Skipped) {
	const most = 5
	var said strings.Builder
	for i, s := range skipped {
		if i == most {
			_, _ = fmt.Fprintf(&said, "Not synced: %d more path(s) like these.\n", len(skipped)-most)
			break
		}
		_, _ = fmt.Fprintf(&said, "Not synced: %q, because %s.\n", s.Path, s.Reason)
	}
	if o.Told != nil {
		if *o.Told == said.String() {
			return
		}
		*o.Told = said.String()
	}
	_, _ = fmt.Fprint(osStderr, said.String())
}

// trackedButIgnored lists the tracked files under r.dir that m skips; none
// outside a repository. A submodule is a directory, not a file of this one.
func (r localGitRepo) trackedButIgnored(ctx context.Context, m *wsync.Matcher) []string {
	var out bytes.Buffer
	if err := r.stream(ctx, nil, &out, "ls-files", "-z"); err != nil {
		return nil
	}
	return slices.DeleteFunc(strings.Split(out.String(), "\x00"), func(p string) bool {
		if p == "" || !m.Ignored(p, false) {
			return true
		}
		info, err := os.Lstat(filepath.Join(r.dir, filepath.FromSlash(p)))
		return err == nil && info.IsDir()
	})
}

// sandboxSyncRepoTop answers the top of the repository dir is in, or "".
func sandboxSyncRepoTop(dir string) string {
	top, err := runGitCmd(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(top)
}

// checkSandboxSyncCommits refuses --commits where no commit could come back.
func checkSandboxSyncCommits(dir string) error {
	if _, ok := openLocalGitRepo(dir); ok {
		return nil
	}
	if top := sandboxSyncRepoTop(dir); top != "" {
		return fmt.Errorf("--commits works on a whole repository: sync %s instead, or leave out --commits", top)
	}
	return errors.New("--commits needs a Git repository, and " + dir + " is not one")
}
