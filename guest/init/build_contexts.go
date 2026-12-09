package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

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
	})
}
