package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
)

// Only the runner images carry /opt/gregale/tracing. An app built from a
// Dockerfile, or on an upstream base, has its own root filesystem without it,
// so tracing used to be on and silently record nothing (ADR-958 amendment
// 2026-12-24). guest-init therefore carries the Node bootstrap as one bundled
// file (`make tracing-bundle`) and writes it out for those apps.
//
// Customer stack traces treat node_modules frames as library code, so the file
// sits under that name, like the issue-capture hook.
const tracingNodeBundlePath = "/run/guest-init/tracing/node_modules/gregale/node-tracing.cjs"

// tracingNodeLoader is the preloaded file. The bundle needs Node 18: an older
// Node fails to parse it, and an error in a --require file stops the app from
// starting, so the loader catches it and the app runs untraced.
const tracingNodeLoader = "'use strict';\ntry { require('./node-tracing-bundle.cjs'); } catch (_) { /* tracing never stops the app */ }\n"

//go:embed tracingbundle/node-tracing.cjs.gz
var tracingNodeBundle []byte

// ensureTracingNodeBundle writes the bundle to target when tracing is on and
// the root filesystem has no bootstrap of its own at imagePath.
func ensureTracingNodeBundle(cfg *api.TracingConfig, imagePath, target string) error {
	if cfg == nil || !cfg.Enabled || pathExists(imagePath) || pathExists(target) {
		return nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(tracingNodeBundle))
	if err != nil {
		return fmt.Errorf("open node tracing bundle: %w", err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		return fmt.Errorf("unpack node tracing bundle: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("mkdir node tracing bundle: %w", err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(target), "node-tracing-bundle.cjs"), body, 0o444); err != nil {
		return fmt.Errorf("write node tracing bundle: %w", err)
	}
	// Last: NODE_OPTIONS names the loader only once it exists.
	if err := os.WriteFile(target, []byte(tracingNodeLoader), 0o444); err != nil {
		return fmt.Errorf("write node tracing loader: %w", err)
	}
	return nil
}

// tracingNodeBootstrap is the preload to stamp: the image's own when present,
// else guest-init's bundle.
func tracingNodeBootstrap(exists func(string) bool, imagePath, bundlePath string) string {
	if exists(imagePath) {
		return imagePath
	}
	return bundlePath
}
