package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// buildInlineDockerfileDir holds a Compose build.dockerfile_inline
// (ADR-20261207190000) as dir/Dockerfile on the builder's RAM-backed /tmp.
// buildctl reads the Dockerfile from here and the context from the source,
// as docker compose does.
const buildInlineDockerfileDir = "/tmp/gregale-inline-dockerfile"

// writeInlineDockerfile writes the manifest's inline Dockerfile, if any, as
// dir/Dockerfile.
func writeInlineDockerfile(m api.BuildManifest, dir string) error {
	inline := m.DockerfileBuild.InlineDockerfile()
	if inline == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("stage build.dockerfile_inline: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(inline), 0o600); err != nil {
		return fmt.Errorf("stage build.dockerfile_inline: %w", err)
	}
	return nil
}

// buildDockerfileDir is the directory buildctl reads the Dockerfile from.
func buildDockerfileDir(m api.BuildManifest) string {
	if m.DockerfileBuild.InlineDockerfile() != "" {
		return buildInlineDockerfileDir
	}
	return m.Workdir
}
