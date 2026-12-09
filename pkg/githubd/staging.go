// staging.go — per-app source staging for the githubd push-dispatch
// path (issue #432 phase 5).
//
// The githubd dispatcher fetches the full repo tree via Source.Fetch
// (codeload archive for the bound installation). After the reconcile
// step fans out the touched apps, each app gets a repository snapshot
// on disk as a per-app .tar.gz. The archive intentionally keeps the
// repository-relative paths intact; the app's RootDir is carried on the
// deployment row as SourceRoot so workspace manifests, lockfiles, and
// sibling packages remain visible to the builder.
//
// This file owns:
//
//   - stageAppSource: Service method that stages one repository
//     snapshot into <WorkDir>/build-sources/<account>/<app>/
//     <commit_sha>/source.tar.gz.
//   - RepackageRepositoryTree: the workspace-preserving gzip-tar walk.
//   - RepackageRootTree: the legacy subtree/rebase walk used by
//     independent source-ref callers.
//
// The staging path is stable for the daemon's lifetime (keyed
// on commit SHA), so a re-push of the same SHA atomically replaces the
// tarball. The gitfetch temp dir is consumed by the
// deferred tree.Close() AFTER staging (the staging step happens
// in the dispatch loop while tree.FS() is still live).

package githubd

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// stageAppSource stages the full repository tree into the
// githubd workdir and returns:
//
//   - sourcePath: the absolute path to the staged .tar.gz on disk
//   - sourceBytes: the on-disk size of the tarball
//   - sourceURL: the upstream archive URL (codeload) for provenance
//   - err: non-nil on staging failure (the caller logs + skips)
//
// The codeload URL is the only URL githubd actually fetches;
// builderd never reads it (pkg/builderd/builderd.go:321 reads
// SourcePath as a local file). The URL is the provenance-only
// source_url the apid bridge stamps on the deployment row.
//
// WorkDir empty is a test-only condition: the production wiring
// in cmd/githubd/main.go sets WorkDir to githubdWorkDir() before
// the dispatcher runs. Empty WorkDir returns an error so the
// test that forgot to wire it surfaces a clear failure (instead
// of staging into the wrong directory).
func (s *Service) stageAppSource(ctx context.Context, tree SourceTree, app state.App, project state.Project, commitSHA, branch string) (sourcePath string, sourceBytes int64, sourceURL string, err error) {
	if s.WorkDir == "" {
		return "", 0, "", errors.New("githubd: Service.WorkDir is empty (production wiring sets it to FAAS_GITHUBD_WORK_DIR)")
	}
	if tree == nil {
		return "", 0, "", errors.New("githubd: stageAppSource: nil tree (caller bug)")
	}
	// The staging directory is keyed on (account_id, app_id,
	// commit_sha) so a re-push of the same SHA replaces the tarball
	// without changing a reader already held by a builder. The layout mirrors
	// cmd/apid/deploy_inputs.go:192-195 (per-deployment dir
	// under the spool root).
	stagingDir := filepath.Join(s.WorkDir, "build-sources", project.AccountID, app.ID, commitSHA)
	if mkErr := os.MkdirAll(stagingDir, 0o750); mkErr != nil {
		return "", 0, "", fmt.Errorf("githubd: create staging dir %q: %w", stagingDir, mkErr)
	}
	dstTarball := filepath.Join(stagingDir, "source.tar.gz")

	// Honor ctx cancellation by short-circuiting the walk. The
	// RepackageRepositoryTree walker checks ctx between files (cheap;
	// inotify-style). A cancelled attempt leaves any published tarball
	// intact so a previously queued build can still consume it.
	if err := ValidateRootDir(tree.FS(), app.RootDir); err != nil {
		return "", 0, "", fmt.Errorf("githubd: validate source root: %w", err)
	}
	if err := RepackageRepositoryTree(ctx, tree.FS(), dstTarball); err != nil {
		return "", 0, "", fmt.Errorf("githubd: repackage repository tree: %w", err)
	}
	// Stat the tarball for the size the apid bridge will
	// stamp on the deployment row's SourceBytes.
	st, statErr := os.Stat(dstTarball)
	if statErr != nil {
		return "", 0, "", fmt.Errorf("githubd: stat staged tarball %q: %w", dstTarball, statErr)
	}
	// Build the provenance URL. The codeload archive URL is
	// the upstream githubd fetched; builderd never reads it,
	// but the §11 audit trail records it. The exact shape
	// matches what githubd's installationSourceFetcher
	// effectively downloads (cmd/githubd/source_fetcher.go);
	// the URL stays stable for a given (repo, ref).
	sourceURL = buildCodeloadURL("https://codeload.github.com", project.RepoFullName, branch, commitSHA)
	return dstTarball, st.Size(), sourceURL, nil
}

// RepackageRootTree walks the fs.FS subtree under rootDir and
// writes a gzip-compressed tar archive to dstTarball. The
// output is byte-for-byte what builderd's gzip.NewReader
// (pkg/builderd/detect.go:48) expects to read.
//
// The walk is depth-first; ordering is sorted by path so the
// output is deterministic — a re-stage of the same tree
// produces the same tarball bytes (modulo file mtimes that
// fs.FS typically doesn't expose; the apid bridge's
// SourceBytes check is on size, not content hash).
//
// Empty rootDir ("") walks the repo root — that's the
// "single-app project" case where the whole repo IS the app's
// source. RootDir "/foo" walks everything under that prefix
// (the tar entry names are rebased to "/" so the resulting
// tarball is rooted at the app, not the repo).
//
// ctx cancellation is honored between files (not within a
// single file — io.Copy would block on a slow read). The
// walker checks ctx.Err() at the top of each iteration.
func RepackageRootTree(ctx context.Context, src fs.FS, rootDir, dstTarball string) error {
	walkRoot := rootDir
	if walkRoot == "" {
		walkRoot = "."
	}
	return repackageTree(ctx, src, walkRoot, walkRoot, dstTarball)
}

// RepackageRepositoryTree writes the complete repository tree to a
// gzip-compressed tar archive without rebasing paths. It is the staging
// primitive for project/GitHub builds: builderd uses the deployment's
// SourceRoot to select the workload while package managers can still walk
// upward to the repository workspace manifest and lockfile.
func RepackageRepositoryTree(ctx context.Context, src fs.FS, dstTarball string) error {
	return repackageTree(ctx, src, ".", ".", dstTarball)
}

// ValidateRootDir confirms that a workload root exists in a repository tree.
// Full-repository staging cannot rely on the archive walk itself to catch a
// missing workload directory, so callers use this check to preserve the
// partial-success behavior of the old subtree staging path.
func ValidateRootDir(src fs.FS, rootDir string) error {
	if rootDir == "" || rootDir == "." {
		return nil
	}
	info, err := fs.Stat(src, rootDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("source root %q is not a directory", rootDir)
	}
	return nil
}

// repackageTree walks walkRoot and writes entries relative to pathBase.
// Keeping the walk/encoding implementation shared makes the legacy
// subtree-rebasing path and the workspace-preserving path behave identically
// for cancellation, directory entries, and file metadata. Publish only a
// complete archive; retries must not truncate an archive a builder is reading.
func repackageTree(ctx context.Context, src fs.FS, walkRoot, pathBase, dstTarball string) error {
	return repackageTrees(ctx, src, []stagedTree{{walkRoot: walkRoot, pathBase: pathBase}}, dstTarball)
}

// RepackageRootTreeWithContexts writes RepackageRootTree's archive plus each
// named build context directory (ADR-20261209090000): contexts[i], a
// repository-relative directory, under api.DockerfileBuildContextsDir/<i>.
// An empty contexts[i] is not a local context and is skipped.
func RepackageRootTreeWithContexts(ctx context.Context, src fs.FS, rootDir string, contexts []string, dstTarball string) error {
	walkRoot := rootDir
	if walkRoot == "" {
		walkRoot = "."
	}
	trees := []stagedTree{{walkRoot: walkRoot, pathBase: walkRoot}}
	for i, dir := range contexts {
		if dir != "" {
			trees = append(trees, stagedTree{walkRoot: dir, pathBase: dir, prefix: path.Join(api.DockerfileBuildContextsDir, strconv.Itoa(i))})
		}
	}
	return repackageTrees(ctx, src, trees, dstTarball)
}

// stagedTree is one directory of a staged archive: walkRoot's entries, named
// relative to pathBase under prefix.
type stagedTree struct {
	walkRoot, pathBase, prefix string
}

func repackageTrees(ctx context.Context, src fs.FS, trees []stagedTree, dstTarball string) error {
	dst, err := os.CreateTemp(filepath.Dir(dstTarball), ".source-*.tar.gz")
	if err != nil {
		return fmt.Errorf("create tarball: %w", err)
	}
	committed := false
	defer func() {
		_ = dst.Close()
		if !committed {
			_ = os.Remove(dst.Name())
		}
	}()
	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)

	var walkErr error
	for _, tree := range trees {
		if walkErr = writeTree(ctx, tw, src, tree); walkErr != nil {
			break
		}
	}
	if walkErr != nil {
		_ = tw.Close()
		_ = gz.Close()
		return walkErr
	}
	return publishTarball(ctx, dst, tw, gz, dstTarball, &committed)
}

// writeTree writes one staged tree's entries to tw. A prefixed tree's
// directories come first, so a context directory exists even when empty.
func writeTree(ctx context.Context, tw *tar.Writer, src fs.FS, tree stagedTree) error {
	if tree.prefix != "" {
		for _, dir := range []string{path.Dir(tree.prefix), tree.prefix} {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir + "/", Mode: 0o755}); err != nil {
				return err
			}
		}
	}
	walkRoot, pathBase := tree.walkRoot, tree.pathBase
	return fs.WalkDir(src, walkRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			// A missing entry under rootDir is a
			// githubd-side bug (the reconcile step
			// produced a RootDir that doesn't exist in
			// the tree). Surface it as a hard error.
			return err
		}
		// Honor ctx cancellation between entries.
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		// Skip the walk root itself (it's the entry we
		// walked into; emitting it as a directory entry
		// would add a leading "/" to the tarball that
		// builderd doesn't expect).
		if p == walkRoot {
			return nil
		}
		// Relativize against pathBase. For the workspace path both
		// values are ".", preserving repository-relative names; for
		// the legacy path they are the selected subtree, rebasing the
		// app contents to the archive root.
		rel, relErr := filepath.Rel(pathBase, p)
		if relErr != nil {
			return relErr
		}
		// Normalize to forward slashes for tar
		// (filepath.Rel on Unix yields forward
		// slashes already; this is belt-and-suspenders
		// for future cross-platform support).
		rel = path.Clean(filepath.ToSlash(rel))
		if rel == "." {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		hdr, herr := tar.FileInfoHeader(info, "")
		if herr != nil {
			return herr
		}
		hdr.Name = path.Join(tree.prefix, rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		// Regular file — copy the body. fs.FS.Open
		// returns a fresh handle each call, so we
		// can defer Close inside the loop body.
		f, ferr := src.Open(p)
		if ferr != nil {
			return ferr
		}
		if _, cerr := io.Copy(tw, f); cerr != nil {
			_ = f.Close()
			return cerr
		}
		if cerr := f.Close(); cerr != nil {
			return cerr
		}
		return nil
	})
}

// publishTarball finishes the archive and renames it into place.
func publishTarball(ctx context.Context, dst *os.File, tw *tar.Writer, gz *gzip.Writer, dstTarball string, committed *bool) error {
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	// builderd runs as a separate user in the shared faas group.
	if err := dst.Chmod(0o640); err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(dst.Name(), dstTarball); err != nil {
		return fmt.Errorf("publish tarball: %w", err)
	}
	*committed = true
	return nil
}

// buildCodeloadURL constructs the upstream archive URL for
// provenance. The format mirrors GitHub's codeload endpoint:
//
//	https://codeload.github.com/{owner}/{repo}/tar.gz/{ref}
//
// The URL is provenance-only (builderd reads SourcePath, not
// SourceURL). Kept as a free function so a future gitfetch
// variant can swap the host (e.g. a self-hosted mirror).
func buildCodeloadURL(host, repoFullName, ref, commitSHA string) string {
	// Prefer the commit SHA when available — the SHA
	// reference is stable across force-pushes; the branch
	// reference can move. githubd already has the SHA from
	// the push event (ev.After).
	if commitSHA != "" {
		return fmt.Sprintf("%s/%s/tar.gz/%s", host, repoFullName, commitSHA)
	}
	return fmt.Sprintf("%s/%s/tar.gz/%s", host, repoFullName, ref)
}
