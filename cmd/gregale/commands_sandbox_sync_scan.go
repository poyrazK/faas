package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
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
// commit made there would delete it here. base is the last sync's record: such
// a file it holds that Git no longer tracks and is gone here is deleted there
// too. tracked are the files kept so, and note says why they stay out.
func scanSandboxSyncLocal(ctx context.Context, root *os.Root, dir string, matcher *wsync.Matcher, hashes *wsync.FileCache, base sandboxSyncBase) (res wsync.ScanResult, tracked []string, note string, err error) {
	hashes.Begin()
	opts := wsync.ScanOptions{Matcher: matcher, ReadIgnoreFiles: true, Cache: hashes, Dirs: true, SkipUnreadable: true,
		Limits: wsync.ScanLimits{MaxEntries: api.SandboxArchiveEntriesMax, MaxBytes: sandboxTransferMaxBytes()}}
	res, err = wsync.Scan(ctx, root, ".", opts)
	if err != nil {
		return res, nil, "", err
	}
	// Rules, not Matcher: the next scan finds again what cannot be read, and
	// names it.
	tracked = localGitRepo{dir: dir}.trackedButIgnored(ctx, res.Rules)
	keep := append(slices.Clone(tracked), removedTracked(root, res.Rules, base, tracked)...)
	if len(keep) == 0 {
		return res, nil, "", nil
	}
	kept, err := res.Rules.KeepTracked(root, keep)
	if err != nil && !errors.Is(err, wsync.ErrScanLimit) {
		return res, nil, "", err
	}
	if err != nil {
		return res, nil, fmt.Sprintf("%d files are in Git although your ignore files name them. They are too many to sync, so the sandbox does not have them", len(keep)), nil //nolint:nilerr // the note says it
	}
	// The matcher now holds the nested ignore files, and its last lines are
	// the tracked files': the scan must not read the ignore files after them.
	opts.Matcher, opts.ReadIgnoreFiles = kept, false
	res, err = wsync.Scan(ctx, root, ".", opts)
	return res, tracked, "", err
}

// removedTracked are the ignored files the last sync carried because Git
// tracked them that Git no longer does (git rm) and that are gone here.
func removedTracked(root *os.Root, rules *wsync.Matcher, base sandboxSyncBase, tracked []string) []string {
	if len(base.Tracked) == 0 {
		return nil
	}
	now := map[string]bool{}
	for _, p := range tracked {
		now[p] = true
	}
	agreed := wsync.NewIndex(base.Entries)
	return slices.DeleteFunc(slices.Clone(base.Tracked), func(p string) bool {
		if _, ok := agreed[p]; !ok || now[p] || !rules.Ignored(p, false) {
			return true
		}
		_, err := root.Lstat(filepath.FromSlash(p))
		return !errors.Is(err, fs.ErrNotExist)
	})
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
	kept := m.Walk()
	return slices.DeleteFunc(strings.Split(out.String(), "\x00"), func(p string) bool {
		if p == "" || !kept.Ignored(p, false) {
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
