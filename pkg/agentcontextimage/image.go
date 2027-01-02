// Package agentcontextimage assembles agent context images on the host
// (ADR-20261027090019 §2, rollout step 3): the source image from a pinned
// commit's archive, and the dependency image from what a deps command
// created inside a builder microVM. Everything here is pure Go except
// mkfs.ext4 -d, which populates an image from a staging tree without
// mounting it. Nothing here runs customer code: the deps command runs only
// inside the builder VM, through DepsBuildSource's Dockerfile.
package agentcontextimage

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/ociarchive"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

// Errors a caller maps to a version's error code.
var (
	// ErrTooLarge: the staged tree exceeds the byte budget.
	ErrTooLarge = errors.New("agentcontextimage: image exceeds its size limit")
	// ErrLockfileMissing: a declared lockfile is not in the tree.
	ErrLockfileMissing = errors.New("agentcontextimage: lockfile missing")
	// ErrPathMissing: a git source's path selects nothing in the archive.
	ErrPathMissing = errors.New("agentcontextimage: path not in the archive")
	// ErrBadOutput: the builder's output is not the expected image.
	ErrBadOutput = errors.New("agentcontextimage: unexpected builder output")
)

// BuildDir is the reserved directory DepsBuildSource adds to the build
// context. Archives may not carry it, and it never reaches an image.
const BuildDir = ".gregale-context"

// Tree is the set of slash-separated relative paths a staged source holds,
// directories included.
type Tree map[string]bool

func (t Tree) add(rel string) {
	for p := rel; p != "." && p != "" && !t[p]; p = path.Dir(p) {
		t[p] = true
	}
}

// budget counts bytes written into a staging tree.
type budget struct{ left int64 }

func (b *budget) take(n int64) error {
	b.left -= n
	if b.left < 0 {
		return ErrTooLarge
	}
	return nil
}

// apply streams filtered entries into rootfs.ApplyLayer, which refuses any
// path that escapes dst. next returns the next entry and its body; it
// returns io.EOF at the end.
func apply(dst string, next func() (*tar.Header, io.Reader, error)) error {
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := rootfs.ApplyLayer(dst, tar.NewReader(pr))
		_, _ = io.Copy(io.Discard, pr)
		done <- err
	}()
	tw := tar.NewWriter(pw)
	var werr error
	for {
		hdr, body, err := next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			werr = err
			break
		}
		if werr = tw.WriteHeader(hdr); werr != nil {
			break
		}
		if body != nil {
			if _, werr = io.Copy(tw, body); werr != nil {
				break
			}
		}
	}
	if werr == nil {
		werr = tw.Close()
	}
	_ = pw.CloseWithError(werr)
	aerr := <-done
	if werr != nil {
		return werr
	}
	return aerr
}

// clean returns a safe relative path, or "" for an entry to skip.
func clean(name string) string {
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsRune(name, 0) {
		return ""
	}
	c := path.Clean(name)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return ""
	}
	return c
}

// ownable reports whether the ownership pass can name rel in a debugfs
// command file: debugfs splits on whitespace and honours double quotes only.
func ownable(rel string) bool {
	for _, r := range rel {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// keep reports whether an entry of this type and name may enter an image.
// Whiteout names are dropped: ApplyLayer would read them as deletions; so
// are names with quotes, backslashes or control characters, which the
// ownership pass cannot address.
func keep(hdr *tar.Header, rel string) bool {
	if !ownable(rel) {
		return false
	}
	if strings.HasPrefix(path.Base(rel), ".wh.") || rel == BuildDir || strings.HasPrefix(rel, BuildDir+"/") {
		return false
	}
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
		return true
	}
	return false
}

// StageArchive extracts a GitHub commit archive (a gzip tar whose entries
// share one top-level directory) into dst. A non-empty sub keeps only that
// directory of the repository, re-rooted at dst. Hard links, devices and
// whiteout names are dropped. It returns the staged tree.
func StageArchive(r io.Reader, sub, dst string, maxBytes int64) (Tree, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("agentcontextimage: archive: %w", err)
	}
	defer func() { _ = zr.Close() }()
	tr := tar.NewReader(zr)
	tree := Tree{}
	b := &budget{left: maxBytes}
	err = apply(dst, func() (*tar.Header, io.Reader, error) {
		for {
			hdr, err := tr.Next()
			if err != nil {
				return nil, nil, err
			}
			if hdr.Typeflag == tar.TypeXGlobalHeader {
				continue
			}
			rel := clean(hdr.Name)
			if _, rest, ok := strings.Cut(rel, "/"); ok {
				rel = rest
			} else {
				continue // the top-level directory itself
			}
			if sub != "" {
				if rel != sub && !strings.HasPrefix(rel, sub+"/") {
					continue
				}
				rel = strings.TrimPrefix(strings.TrimPrefix(rel, sub), "/")
				if rel == "" {
					continue
				}
			}
			if !keep(hdr, rel) {
				continue
			}
			if err := b.take(hdr.Size + 512); err != nil {
				return nil, nil, err
			}
			tree.add(rel)
			out := *hdr
			out.Name = rel
			if hdr.Typeflag == tar.TypeDir {
				out.Name += "/"
			}
			return &out, tr, nil
		}
	})
	if err != nil {
		return nil, err
	}
	if len(tree) == 0 && sub != "" {
		return nil, ErrPathMissing
	}
	return tree, nil
}

// LockfileDigest is the digest of a deps source's lockfiles in a staged
// tree, in sorted order. A missing lockfile is ErrLockfileMissing.
func LockfileDigest(dir string, lockfiles []string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	names := append([]string(nil), lockfiles...)
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		f, err := root.Open(filepath.FromSlash(name))
		if errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %s", ErrLockfileMissing, name)
		}
		if err != nil {
			return "", err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			return "", fmt.Errorf("%w: %s is not a regular file", ErrLockfileMissing, name)
		}
		fh := sha256.New()
		_, err = io.Copy(fh, f)
		_ = f.Close()
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%s\x00%x\n", name, fh.Sum(nil))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%d:%s\n", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SourceKey keys a source image: the archive's digest and the path kept.
func SourceKey(archiveSHA256, sub string) string { return digest("src/v1", archiveSHA256, sub) }

// DepsKey keys a dependency image: the base image, the command and the
// lockfile digest. A new commit with the same lockfiles reuses it.
func DepsKey(baseImage, command, lockfileDigest string) string {
	return digest("deps/v1", baseImage, command, lockfileDigest)
}

// PackagesKey keys a package image (ADR-20261218233807 §2): where each
// package source sits and the digest of its resolution, in any order.
func PackagesKey(entries []string) string {
	sorted := append([]string(nil), entries...)
	sort.Strings(sorted)
	return digest(append([]string{"pkg/v1"}, sorted...)...)
}

// IndexName is the generated index at the top of a package tree.
const IndexName = "INDEX.md"

// PackageFile is one file of a resolved context package.
type PackageFile struct {
	Path string
	Data []byte
}

// StagePackages writes a resolution's files under dst with the generated
// index as INDEX.md, which replaces a file of that name, and returns how
// many files it left out because the image cannot name their paths. The
// tree may take at most maxBytes; more is ErrTooLarge.
func StagePackages(dst, index string, files []PackageFile, maxBytes int64) (dropped int, err error) {
	b := budget{left: maxBytes}
	write := func(rel string, data []byte) error {
		if err := b.take(int64(len(data))); err != nil {
			return err
		}
		p := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, data, 0o644)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return 0, err
	}
	for _, f := range files {
		if f.Path == IndexName {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(f.Path)) || path.Clean(f.Path) != f.Path || !ownable("/"+f.Path) {
			dropped++
			continue
		}
		if err := write(f.Path, f.Data); err != nil {
			return dropped, fmt.Errorf("agentcontextimage: stage %s: %w", f.Path, err)
		}
	}
	if err := write(IndexName, []byte(index)); err != nil {
		return dropped, fmt.Errorf("agentcontextimage: stage %s: %w", IndexName, err)
	}
	return dropped, nil
}

// Dockerfile is the builder VM's recipe for a deps command: run it over
// the source tree on the agent base image, as root, and export the tree it
// leaves. The host keeps only the paths the command created (StageDeps).
func Dockerfile(baseImage string) string {
	return "FROM " + baseImage + " AS deps\n" +
		"USER root\n" +
		"COPY . /work\n" +
		"WORKDIR /work\n" +
		`RUN ["/bin/sh", "-e", "/work/` + BuildDir + `/install.sh"]` + "\n" +
		"FROM scratch\n" +
		"COPY --from=deps /work/ /\n"
}

// DepsBuildSource writes the builder VM's build context as a gzip tar: the
// staged source tree plus BuildDir/Dockerfile and BuildDir/install.sh.
func DepsBuildSource(dir, command, baseImage string, out io.Writer) error {
	return buildSource(dir, map[string]string{
		"Dockerfile": Dockerfile(baseImage),
		"install.sh": "cd /work\n" + command + "\n",
	}, out)
}

// wholeContext is the recipe's own ignore file. BuildKit takes it instead of
// the repository's .dockerignore, which would leave out files of the commit or
// the recipe itself.
const wholeContext = "# Every file of the source is in the build.\n"

// buildSource writes dir and the recipe's files, which go into BuildDir.
func buildSource(dir string, recipe map[string]string, out io.Writer) error {
	zw := gzip.NewWriter(out)
	tw := tar.NewWriter(zw)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		link := ""
		if info.Mode()&fs.ModeSymlink != 0 {
			if link, err = os.Readlink(p); err != nil {
				return err
			}
		} else if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			hdr.Name += "/"
		}
		hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(p) //nolint:forbidigo // p walks the source tree builderd itself staged; symlinks are tar headers, never followed
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			_ = f.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	recipe["Dockerfile.dockerignore"] = wholeContext
	for name, body := range recipe {
		if err := tw.WriteHeader(&tar.Header{Name: BuildDir + "/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, body); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return zw.Close()
}

// StageDeps reads the builder's OCI archive and stages into dst every path
// of its image that the source tree did not hold: what the deps command
// created. Files the command changed in place stay as the source has them.
// The export is first rewritten as the canonical archive ociarchive.Inspect
// verifies, in tmpDir, so BuildKit's layout details do not matter.
func StageDeps(exportTar, tmpDir string, source Tree, dst string, maxBytes int64) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	b := &budget{left: maxBytes}
	return eachLayer(exportTar, tmpDir, func(tr *tar.Reader) error { return stageLayer(tr, source, dst, b) })
}

// eachLayer calls do with each layer of the builder's OCI archive in order.
func eachLayer(exportTar, tmpDir string, do func(*tar.Reader) error) error {
	imageTar := filepath.Join(tmpDir, "canonical.tar")
	out, err := os.Create(imageTar)
	if err != nil {
		return err
	}
	_, err = ociarchive.Convert(exportTar, "", tmpDir, out)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadOutput, err)
	}
	f, err := os.Open(imageTar) //nolint:forbidigo // imageTar is the canonical archive this function just wrote in tmpDir
	if err != nil {
		return err
	}
	summary, err := ociarchive.Inspect(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadOutput, err)
	}
	if len(summary.LayerDescriptors) == 0 {
		return fmt.Errorf("%w: the image has no layers", ErrBadOutput)
	}
	for _, layer := range summary.LayerDescriptors {
		if err := openLayer(imageTar, "blobs/sha256/"+strings.TrimPrefix(string(layer.Digest), "sha256:"), do); err != nil {
			return err
		}
	}
	return nil
}

func openLayer(imageTar, blob string, do func(*tar.Reader) error) error {
	f, err := os.Open(imageTar) //nolint:forbidigo // imageTar is the canonical archive eachLayer wrote in tmpDir
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	outer := tar.NewReader(f)
	for {
		hdr, err := outer.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: layer %s missing", ErrBadOutput, blob)
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrBadOutput, err)
		}
		if strings.TrimPrefix(hdr.Name, "./") == blob {
			break
		}
	}
	lr, err := rootfs.OpenCompressedLayer(outer)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBadOutput, err)
	}
	defer func() { _ = lr.Close() }()
	return do(tar.NewReader(lr))
}

func stageLayer(tr *tar.Reader, source Tree, dst string, b *budget) error {
	return apply(dst, func() (*tar.Header, io.Reader, error) {
		for {
			hdr, err := tr.Next()
			if err != nil {
				return nil, nil, err
			}
			rel := clean(hdr.Name)
			if rel == "" || source[rel] || !keep(hdr, rel) {
				continue
			}
			if err := b.take(hdr.Size + 512); err != nil {
				return nil, nil, err
			}
			out := *hdr
			out.Name = rel
			if hdr.Typeflag == tar.TypeDir {
				out.Name += "/"
			}
			return &out, tr, nil
		}
	})
}

const scanMaxBytes = 1 << 20

// scanSkipped are the directories app layers' secret scan skips
// (pkg/imaged/secretscan.go); context images follow the same rule.
func scanSkipped(name string) bool {
	switch name {
	case ".git", "node_modules", "vendor", "__pycache__", ".venv", "venv", "target", "dist", "build":
		return true
	}
	return false
}

// Scan runs the ADR-101 secret scan over a staged tree and returns the
// blocking findings.
func Scan(dir string) ([]secretscan.Finding, error) {
	return scan(dir, func(_, name string) bool { return scanSkipped(name) })
}

// setupPackages are the folders of a setup where package managers put what
// they downloaded. Published packages hold test keys, which are no secrets of
// the customer, so they are skipped like node_modules.
var setupPackages = map[string]bool{
	"home/.bun/install": true, "home/.bundle/cache": true, "home/.cache": true, "home/.cargo/git": true, "home/.cargo/registry": true,
	"home/.composer/cache": true, "home/.gem": true, "home/.gradle/caches": true, "home/.gradle/wrapper": true, "home/.ivy2/cache": true,
	"home/.local/share/gem": true, "home/.local/share/mise/installs": true, "home/.local/share/pnpm": true, "home/.local/share/uv": true,
	"home/.local/share/virtualenvs": true, "home/.m2/repository": true, "home/.npm": true, "home/.nuget/packages": true, "home/.nvm": true,
	"home/.pub-cache": true, "home/.pyenv/versions": true, "home/.rbenv/versions": true, "home/.rustup/toolchains": true, "home/.yarn": true,
	"home/go/pkg/mod": true,
}

// ScanSetup is Scan for a staged setup.
func ScanSetup(dir string) ([]secretscan.Finding, error) {
	return scan(dir, func(rel, name string) bool {
		return scanSkipped(name) || setupPackages[rel] || name == "site-packages" || name == ".pnpm-store"
	})
}

func scan(dir string, skip func(rel, name string) bool) ([]secretscan.Finding, error) {
	var findings []secretscan.Finding
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if p != dir && skip(rel, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > scanMaxBytes {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if secretscan.IsTextFile(rel, data) {
			findings = append(findings, secretscan.ScanFile(rel, data)...)
		}
		return nil
	})
	return secretscan.Blocking(findings), err
}

// ownershipScript is the debugfs command file that gives every entry of a
// staged tree to agentrunproto.ContextOwnerID. mkfs.ext4 -d copies the
// staging owner, the builder's service user, and a run's harness must be
// able to edit the tree it sees through its overlay.
func ownershipScript(dir string) ([]byte, error) {
	var script bytes.Buffer
	err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		name := "/"
		if rel != "." {
			name += filepath.ToSlash(rel)
		}
		if !ownable(name) {
			return fmt.Errorf("agentcontextimage: %q cannot be named in the image", name)
		}
		fmt.Fprintf(&script, "sif \"%s\" uid %d\nsif \"%s\" gid %d\n", name, agentrunproto.ContextOwnerID, name, agentrunproto.ContextOwnerID)
		return nil
	})
	return script.Bytes(), err
}

// combinedOutputRunner is a Runner that also returns a command's output.
// debugfs reports a failed request on stderr and still exits 0.
type combinedOutputRunner interface {
	CombinedOutput(ctx context.Context, argv []string) ([]byte, error)
}

// debugfsError returns the first line of debugfs output that is neither its
// banner nor an echoed request: each such line is a failed request.
func debugfsError(out []byte) error {
	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 64<<10), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "debugfs ") || strings.HasPrefix(line, "debugfs:") {
			continue
		}
		return fmt.Errorf("debugfs: %s", line)
	}
	return scanner.Err()
}

// Assemble makes an ext4 image of a staged tree at out with mkfs.ext4 -d,
// without mounting anything, gives its entries to the run user with
// debugfs, and returns the image's size in bytes.
func Assemble(ctx context.Context, run rootfs.Runner, dir, out, label string) (int64, error) {
	stats, err := rootfs.InspectStaging(dir)
	if err != nil {
		return 0, fmt.Errorf("agentcontextimage: inspect staging: %w", err)
	}
	cmd := rootfs.FullRootfsMkfsCommand(dir, out, rootfs.BasePaddedSizeMB(stats.ContentBytes, stats.SmallRatio))
	for i := range cmd {
		if cmd[i] == "-L" && i+1 < len(cmd) {
			cmd[i+1] = label
		}
	}
	if err := run.Run(ctx, cmd); err != nil {
		return 0, fmt.Errorf("agentcontextimage: mkfs: %w", err)
	}
	if err := own(ctx, run, dir, out); err != nil {
		return 0, err
	}
	info, err := os.Stat(out)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func own(ctx context.Context, run rootfs.Runner, dir, image string) error {
	script, err := ownershipScript(dir)
	if err != nil {
		return err
	}
	path := image + ".owners"
	if err := os.WriteFile(path, script, 0o600); err != nil {
		return fmt.Errorf("agentcontextimage: ownership script: %w", err)
	}
	defer func() { _ = os.Remove(path) }()
	argv := []string{"debugfs", "-w", "-f", path, image}
	if runner, ok := run.(combinedOutputRunner); ok {
		out, err := runner.CombinedOutput(ctx, argv)
		if err == nil {
			err = debugfsError(out)
		}
		if err != nil {
			return fmt.Errorf("agentcontextimage: set owners: %w", err)
		}
		return nil
	}
	if err := run.Run(ctx, argv); err != nil {
		return fmt.Errorf("agentcontextimage: set owners: %w", err)
	}
	return nil
}
