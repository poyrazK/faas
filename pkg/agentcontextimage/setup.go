package agentcontextimage

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/rootfs"
)

// An agent's setup build (ADR-20261231150500 §4) runs the command where the
// run has the repository, as the run's user and with its home, so a path that
// a package manager writes into its files is right in the run too.

const (
	setupRepoDir = "/input/" + agentrunproto.CheckoutDir
	// setupHomeLink names the run user's home for the last stage's COPY, which
	// cannot read the base image's passwd file. BuildKit follows it.
	setupHomeLink = "/gregale-setup-home"
	setupExitMark = "gregale-setup-exit="
)

// setupDockerfile is the builder VM's recipe for a setup.
func setupDockerfile(baseImage string) string {
	uid := strconv.Itoa(agentrunproto.ContextOwnerID)
	return "FROM " + baseImage + " AS setup\n" +
		"USER root\n" +
		"COPY --chown=" + uid + ":" + uid + " . " + setupRepoDir + "\n" +
		"WORKDIR " + setupRepoDir + "\n" +
		`RUN ["/bin/sh", "-e", "` + setupRepoDir + "/" + BuildDir + `/prepare.sh"]` + "\n" +
		"USER " + uid + ":" + uid + "\n" +
		`RUN ["/bin/sh", "` + setupRepoDir + "/" + BuildDir + `/run.sh"]` + "\n" +
		"FROM scratch\n" +
		"COPY --from=setup " + setupRepoDir + "/ /" + agentrunproto.SetupRepo + "/\n" +
		"COPY --from=setup " + setupHomeLink + "/ /" + agentrunproto.SetupHome + "/\n"
}

// setupPrepare finds the run user's home as guest-init does: from the image's
// passwd file, or /home/app.
var setupPrepare = `home=$(awk -F: '$3 == ` + strconv.Itoa(agentrunproto.ContextOwnerID) + ` { print $6; exit }' /etc/passwd)
case "$home" in ""|/) home=/home/app ;; esac
mkdir -p "$home"
chown ` + strconv.Itoa(agentrunproto.ContextOwnerID) + `:` + strconv.Itoa(agentrunproto.ContextOwnerID) + ` "$home" ` + setupRepoDir + `
ln -s "$home" ` + setupHomeLink + `
`

// setupRun runs the command and says how it ended. Download caches go to /tmp,
// which the image does not keep: they would double its size.
const setupRun = `HOME=$(readlink ` + setupHomeLink + `)
export HOME CI=1 npm_config_cache=/tmp/npm-cache npm_config_update_notifier=false PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1
cd ` + setupRepoDir + `
/bin/sh -e ` + setupRepoDir + "/" + BuildDir + `/command.sh </dev/null
code=$?
echo "` + setupExitMark + `$code"
exit $code
`

// SetupBuildSource writes the builder VM's build context: the staged
// repository and the recipe.
func SetupBuildSource(dir, command, baseImage string, out io.Writer) error {
	return buildSource(dir, map[string]string{
		"Dockerfile": setupDockerfile(baseImage),
		"prepare.sh": setupPrepare,
		"run.sh":     setupRun,
		"command.sh": command + "\n",
	}, out)
}

var (
	setupExit     = regexp.MustCompile(setupExitMark + `(\d{1,3})\b|did not complete successfully: exit code: (\d{1,3})\b`)
	buildkitStamp = regexp.MustCompile(`^#\d+ \d+\.\d+ ?`)
)

// SetupExit finds the command's exit code in a build's log. ok is false when
// the command did not end: the build failed before or after it.
func SetupExit(log string) (code int, ok bool) {
	for _, m := range setupExit.FindAllStringSubmatch(log, -1) {
		code, _ = strconv.Atoi(m[1] + m[2])
		ok = true
	}
	return code, ok
}

// SetupLog keeps the command's own lines of a BuildKit log. When it finds
// none, it returns the log as it is.
func SetupLog(log string) string {
	var own []string
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		stamp := buildkitStamp.FindString(line)
		if stamp == "" || strings.Contains(line, setupExitMark) {
			continue
		}
		own = append(own, line[len(stamp):])
	}
	if len(own) == 0 {
		return log
	}
	return strings.Join(own, "\n") + "\n"
}

// StageSetup reads the builder's OCI archive and stages into dst what the
// setup command created: repo/ without the paths the repository has, and
// home/. repoDir is the staged repository that source lists. It returns the
// repository's files that the command changed or deleted, which a run has as
// the commit has them.
func StageSetup(exportTar, tmpDir, repoDir string, source Tree, dst string, maxBytes int64) (changed []string, err error) {
	s := &setupStager{repoDir: repoDir, source: source, dst: dst, seen: Tree{}, staged: map[string]bool{}, changed: map[string]bool{}, budget: &budget{left: maxBytes}}
	for _, dir := range []string{agentrunproto.SetupRepo, agentrunproto.SetupHome} {
		if err := os.MkdirAll(filepath.Join(dst, dir), 0o755); err != nil {
			return nil, err
		}
	}
	if err := eachLayer(exportTar, tmpDir, s.layer); err != nil {
		return nil, err
	}
	for rel := range source {
		if !s.seen[rel] {
			s.changed[rel] = true
		}
	}
	for rel := range s.changed {
		if info, err := os.Lstat(filepath.Join(repoDir, filepath.FromSlash(rel))); err == nil && !info.IsDir() {
			changed = append(changed, rel)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

type setupStager struct {
	repoDir, dst string
	source       Tree
	seen         Tree
	// staged are the regular files that entry returned. The disk does not
	// tell: another goroutine writes them.
	staged  map[string]bool
	changed map[string]bool
	budget  *budget
}

func (s *setupStager) layer(tr *tar.Reader) error {
	return apply(s.dst, func() (*tar.Header, io.Reader, error) {
		for {
			hdr, err := tr.Next()
			if err != nil {
				return nil, nil, err
			}
			out, body, err := s.entry(hdr, tr)
			if err != nil {
				return nil, nil, err
			}
			if out != nil {
				return out, body, nil
			}
		}
	})
}

// entry returns what to stage for one entry of the layer, or nil to skip it.
func (s *setupStager) entry(hdr *tar.Header, body io.Reader) (*tar.Header, io.Reader, error) {
	full := clean(hdr.Name)
	top, rel, _ := strings.Cut(full, "/")
	if rel == "" || top != agentrunproto.SetupRepo && top != agentrunproto.SetupHome {
		return nil, nil, nil
	}
	out := *hdr
	if hdr.Typeflag == tar.TypeLink {
		var err error
		if out, body, err = s.link(hdr); err != nil || body == nil && out.Name == "" {
			return nil, nil, err
		}
	}
	if top == agentrunproto.SetupRepo {
		if s.source[rel] {
			s.seen.add(rel)
			same, err := s.unchanged(rel, hdr, body)
			if !same {
				s.changed[rel] = true
			}
			return nil, nil, err
		}
		if !keepSetup(&out, rel) {
			return nil, nil, nil
		}
		// A file where the repository has a folder, or under what it has as a
		// file: the commit's entry wins, and this one could not be staged.
		for p := path.Dir(rel); p != "."; p = path.Dir(p) {
			if info, err := os.Lstat(filepath.Join(s.repoDir, filepath.FromSlash(p))); err == nil && !info.IsDir() {
				return nil, nil, nil
			}
		}
	} else if !keepSetup(&out, rel) {
		return nil, nil, nil
	}
	if err := s.budget.take(out.Size + 512); err != nil {
		return nil, nil, err
	}
	s.staged[full] = out.Typeflag == tar.TypeReg || out.Typeflag == tar.TypeLink
	out.Name = full
	// The image's owner is set when it is assembled. The builder must be able
	// to write into a folder and read a file that the command left read-only,
	// such as Go's module cache.
	out.Uid, out.Gid, out.Uname, out.Gname = 0, 0, "", ""
	out.Mode |= 0o400
	if out.Typeflag == tar.TypeDir {
		out.Name += "/"
		out.Mode |= 0o700
	}
	return &out, body, nil
}

func keepSetup(hdr *tar.Header, rel string) bool {
	if hdr.Typeflag != tar.TypeLink {
		return keep(hdr, rel)
	}
	as := *hdr
	as.Typeflag = tar.TypeReg
	return keep(&as, rel)
}

// link resolves a hard link. Package managers link one file into many places.
// When the first place was staged the link stays a link; when it is a file of
// the repository, which is not staged, the link becomes a copy of it.
func (s *setupStager) link(hdr *tar.Header) (tar.Header, io.Reader, error) {
	target := clean(strings.TrimPrefix(hdr.Linkname, "/"))
	if target == "" {
		return tar.Header{}, nil, nil
	}
	out := *hdr
	out.Linkname, out.Size = target, 0
	if s.staged[target] {
		return out, bytes.NewReader(nil), nil
	}
	rel, inRepo := strings.CutPrefix(target, agentrunproto.SetupRepo+"/")
	if !inRepo || !s.source[rel] || s.changed[rel] {
		return tar.Header{}, nil, nil
	}
	root, err := os.OpenRoot(s.repoDir)
	if err != nil {
		return tar.Header{}, nil, err
	}
	defer func() { _ = root.Close() }()
	data, err := root.ReadFile(filepath.FromSlash(rel))
	if err != nil {
		return tar.Header{}, nil, fmt.Errorf("agentcontextimage: linked file %s: %w", rel, err)
	}
	out.Typeflag, out.Linkname, out.Size = tar.TypeReg, "", int64(len(data))
	return out, bytes.NewReader(data), nil
}

// unchanged reports whether an entry is what the repository has at rel.
func (s *setupStager) unchanged(rel string, hdr *tar.Header, body io.Reader) (bool, error) {
	at := filepath.Join(s.repoDir, filepath.FromSlash(rel))
	info, err := os.Lstat(at)
	if err != nil {
		return false, err
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		return info.IsDir(), nil
	case tar.TypeSymlink:
		if info.Mode()&fs.ModeSymlink == 0 {
			return false, nil
		}
		link, err := os.Readlink(at)
		return link == hdr.Linkname, err
	case tar.TypeReg, tar.TypeLink:
		if !info.Mode().IsRegular() {
			return false, nil
		}
		was, err := fileSum(at)
		if err != nil {
			return false, err
		}
		h := sha256.New()
		if _, err := io.Copy(h, body); err != nil {
			return false, fmt.Errorf("%w: %w", ErrBadOutput, err)
		}
		return bytes.Equal(h.Sum(nil), was), nil
	}
	return false, nil
}

func fileSum(name string) ([]byte, error) {
	f, err := os.Open(name) //nolint:forbidigo // a regular file of the tree the builder staged, just checked with Lstat
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return h.Sum(nil), err
}

// AssembleSetup makes the setup image of a staged tree at out.
func AssembleSetup(ctx context.Context, run rootfs.Runner, dir, out string, maxBytes int64) (int64, error) {
	n, err := Assemble(ctx, run, dir, out, "agentsetup")
	if err == nil && n > maxBytes {
		err = ErrTooLarge
	}
	return n, err
}
