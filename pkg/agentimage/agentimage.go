// Package agentimage names the images Gregale builds for hosted agents from
// their repositories (ADR-20261223120000 §6). An image is named by the
// content of its build context, so an unchanged context is built once.
package agentimage

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/tarball"
)

// Dockerfile is the file every build context holds at its root.
const Dockerfile = "Dockerfile"

// refPrefix marks an agent version's image as one Gregale built.
const refPrefix = "build:sha256:"

var digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ErrNoDockerfile is a build context without a Dockerfile at its root.
var ErrNoDockerfile = errors.New("agentimage: the build folder has no Dockerfile")

// ValidDigest reports whether s is a lowercase SHA-256.
func ValidDigest(s string) bool { return digestPattern.MatchString(s) }

// Ref is the image reference an agent version records for a context digest.
func Ref(digest string) string { return refPrefix + digest }

// Digest returns the context digest of a reference made by Ref.
func Digest(ref string) (string, bool) {
	digest, ok := strings.CutPrefix(ref, refPrefix)
	return digest, ok && ValidDigest(digest)
}

// ContextDigests names the build contexts dirs of a gzip-compressed source
// archive; "." is the whole archive. It covers file names, contents, links
// and the executable bit, not times, owners or empty directories, which
// differ between a checkout and a working copy of the same commit.
func ContextDigests(archive io.Reader, dirs []string) (map[string]string, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("agentimage: read source: %w", err)
	}
	defer func() { _ = gz.Close() }()
	entries := make(map[string]map[string]string, len(dirs))
	for _, dir := range dirs {
		entries[dir] = map[string]string{}
	}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("agentimage: read source: %w", err)
		}
		name := path.Clean(tarball.TrimLeadingDotSlash(h.Name))
		if !slices.ContainsFunc(dirs, func(dir string) bool { _, in := within(dir, name); return in }) {
			continue
		}
		line, err := describe(tr, h)
		if err != nil {
			return nil, err
		}
		if line == "" {
			continue
		}
		for _, dir := range dirs {
			if rel, in := within(dir, name); in {
				entries[dir][rel] = line // as on extraction, the last entry wins
			}
		}
	}
	out := make(map[string]string, len(dirs))
	for dir, files := range entries {
		if !strings.HasPrefix(files[Dockerfile], "f") {
			return nil, fmt.Errorf("%w: %s", ErrNoDockerfile, dir)
		}
		out[dir] = digest(files)
	}
	return out, nil
}

// describe is one entry's content, or "" for an entry that has none.
func describe(tr *tar.Reader, h *tar.Header) (string, error) {
	switch h.Typeflag {
	case tar.TypeReg:
		sum := sha256.New()
		n, err := io.Copy(sum, tr)
		if err != nil {
			return "", fmt.Errorf("agentimage: read %s: %w", h.Name, err)
		}
		return fmt.Sprintf("f %t %d %x", h.Mode&0o111 != 0, n, sum.Sum(nil)), nil
	case tar.TypeSymlink, tar.TypeLink:
		return fmt.Sprintf("l%c %q", h.Typeflag, h.Linkname), nil
	}
	return "", nil
}

func digest(files map[string]string) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	sum := sha256.New()
	_, _ = io.WriteString(sum, "gregale-agent-image-v1\n")
	for _, name := range names {
		_, _ = fmt.Fprintf(sum, "%q %s\n", name, files[name])
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// within returns name relative to dir.
func within(dir, name string) (string, bool) {
	if dir == "." {
		return name, name != "."
	}
	return strings.CutPrefix(name, dir+"/")
}
