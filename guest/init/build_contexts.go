package main

import (
	"archive/tar"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Named build contexts (ADR-20261209090000). A stager that narrows the source
// to the service's build context copies each local context under
// api.DockerfileBuildContextsDir/<index>; the guest moves that directory out
// of the build context before the build, so the main context neither sends
// nor shows it. An archive that was not narrowed holds the whole source, so a
// local context is read in place.
const buildContextsRoot = "/build/contexts"

// extractBuildContexts moves the staged local contexts out of contextDir to
// root. An archive without them is left as it is.
func extractBuildContexts(contextDir, root string) error {
	staged := filepath.Join(contextDir, api.DockerfileBuildContextsDir)
	info, err := os.Lstat(staged)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("staged build contexts: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("staged build contexts: %s is not a directory", api.DockerfileBuildContextsDir)
	}
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("clear build contexts: %w", err)
	}
	if err := os.Rename(staged, root); err != nil {
		return fmt.Errorf("move build contexts: %w", err)
	}
	return nil
}

// buildContextLocalDir is the directory of the local context at index i: its
// staged copy under root, else its path in the unnarrowed source.
func buildContextLocalDir(root, sourceDir string, i int, c api.DockerfileBuildContext) string {
	staged := filepath.Join(root, strconv.Itoa(i))
	if info, err := os.Stat(staged); err == nil && info.IsDir() {
		return staged
	}
	return filepath.Join(sourceDir, filepath.FromSlash(c.Local))
}

// buildContextArgs returns the buildctl flags of the build's named contexts.
func buildContextArgs(m api.BuildManifest) []string {
	sourceDir := m.BuildContext
	if sourceDir == "" {
		sourceDir = m.Workdir
	}
	return m.DockerfileBuild.ContextBuildKitArgs(func(i int, c api.DockerfileBuildContext) string {
		return buildContextLocalDir(buildContextsRoot, sourceDir, i, c)
	}, func(i int, _ api.DockerfileBuildContext) (string, string) {
		dir := serviceContextLayoutDir(api.DockerfileBuildServiceContextsDir, i)
		// unpackServiceContexts checked the layout before the build; an
		// empty digest fails buildctl rather than reading another image.
		digest, _ := ociLayoutDigest(dir)
		return dir, digest
	})
}

// Service contexts (ADR-20261209221722): builderd stages the image archive
// of each service:<name> context at api.DockerfileBuildServiceContextArchive;
// the guest unpacks it to an OCI layout directory beside it, which BuildKit
// reads as oci-layout://.
func serviceContextLayoutDir(root string, i int) string {
	return filepath.Join(root, strconv.Itoa(i))
}

// unpackServiceContexts unpacks each staged service context archive under
// root and checks that it names exactly one image.
func unpackServiceContexts(m api.BuildManifest, root string) error {
	if m.DockerfileBuild == nil {
		return nil
	}
	for i, c := range m.DockerfileBuild.Contexts {
		if c.Service == "" {
			continue
		}
		archive := filepath.Join(root, strconv.Itoa(i)+".tar")
		dir := serviceContextLayoutDir(root, i)
		if err := unpackOCIArchive(archive, dir); err != nil {
			return fmt.Errorf("build context %s (service %s): %w", c.Name, c.Service, err)
		}
		if _, err := ociLayoutDigest(dir); err != nil {
			return fmt.Errorf("build context %s (service %s): %w", c.Name, c.Service, err)
		}
		_ = os.Remove(archive)
	}
	return nil
}

// unpackOCIArchive extracts the regular files and directories of an OCI
// image archive into dir. Any other entry, or a path outside dir, fails.
func unpackOCIArchive(archive, dir string) error {
	f, err := os.Open(archive) //nolint:forbidigo // builderd staged this fixed path on the builder drive; entries are checked below
	if err != nil {
		return fmt.Errorf("open image archive: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read image archive: %w", err)
		}
		if err := unpackOCIArchiveEntry(tr, hdr, dir); err != nil {
			return err
		}
	}
}

func unpackOCIArchiveEntry(tr *tar.Reader, hdr *tar.Header, dir string) error {
	name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
	if name == "." {
		return nil
	}
	if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
		return fmt.Errorf("image archive entry %q leaves the archive", hdr.Name)
	}
	target := filepath.Join(dir, filepath.FromSlash(name))
	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, 0o755)
	case tar.TypeReg:
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, tr)
		if closeErr := out.Close(); copyErr == nil {
			copyErr = closeErr
		}
		return copyErr
	default:
		return fmt.Errorf("image archive entry %q is not a file or directory", hdr.Name)
	}
}

// ociLayoutDigest returns the digest of the one image an OCI layout's
// index.json names.
func ociLayoutDigest(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "index.json"))
	if err != nil {
		return "", fmt.Errorf("image archive has no index.json: %w", err)
	}
	var index struct {
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return "", fmt.Errorf("image archive index.json: %w", err)
	}
	if len(index.Manifests) != 1 || !ociDigest.MatchString(index.Manifests[0].Digest) {
		return "", errors.New("image archive must name exactly one image")
	}
	return index.Manifests[0].Digest, nil
}

var ociDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
