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
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/tarball"
)

// Code is an agent written in TypeScript in a source archive
// (ADR-20261226200000 §3): what Gregale builds its image from.
type Code struct {
	// Dir is the folder of the nearest package.json, and File the agent's
	// file in it.
	Dir, File string
	// Digest names the content of the folder, the file and the recipe.
	Digest string
	// dockerfile is the recipe.
	dockerfile string
}

// CodeError is a source an agent cannot be built from, as its author reads it.
type CodeError struct{ File, Reason string }

func (e *CodeError) Error() string { return fmt.Sprintf("code %s: %s", e.File, e.Reason) }

// generated are the files at the folder's root that the recipe replaces.
var generated = []string{Dockerfile, ".dockerignore", agentcode.EntryFile}

// skipped reports whether the build leaves out a file of the package folder:
// installed packages and the history, which a checkout does not have.
func skipped(name string) bool {
	return slices.Contains(generated, name) || slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool {
		return part == "node_modules" || part == ".git"
	})
}

// Codes finds the agents in files, which are paths in a gzip-compressed
// source archive below root.
func Codes(archive io.Reader, root string, files []string) (map[string]Code, error) {
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, fmt.Errorf("agentimage: read source: %w", err)
	}
	defer func() { _ = gz.Close() }()
	entries := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("agentimage: read source: %w", err)
		}
		name, in := within(root, path.Clean(tarball.TrimLeadingDotSlash(h.Name)))
		if !in {
			continue
		}
		line, err := describe(tr, h)
		if err != nil {
			return nil, err
		}
		if line != "" {
			entries[name] = line
		}
	}
	out := make(map[string]Code, len(files))
	for _, file := range files {
		code, err := findCode(entries, file)
		if err != nil {
			return nil, err
		}
		code.Dir = path.Join(root, code.Dir)
		out[file] = code
	}
	return out, nil
}

func findCode(entries map[string]string, file string) (Code, error) {
	regular := func(name string) bool { return strings.HasPrefix(entries[name], "f") }
	if !regular(file) {
		return Code{}, &CodeError{File: file, Reason: "is not a file in the source"}
	}
	dir := path.Dir(file)
	for !regular(path.Join(dir, "package.json")) {
		if dir == "." {
			return Code{}, &CodeError{File: file, Reason: "there is no package.json in its folder or above it"}
		}
		dir = path.Dir(dir)
	}
	recipe, ok := agentcode.Dockerfile(func(name string) bool { return regular(path.Join(dir, name)) })
	if !ok {
		return Code{}, &CodeError{File: file, Reason: fmt.Sprintf("the folder of its package.json (%s) has no lockfile; commit one of %s",
			dir, strings.Join(agentcode.Lockfiles(), ", "))}
	}
	code := Code{Dir: dir, dockerfile: recipe}
	code.File, _ = within(dir, file)
	contents := map[string]string{}
	for name, line := range entries {
		if rel, in := within(dir, name); in && !skipped(rel) {
			contents[rel] = line
		}
	}
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "gregale-agent-code-v1\n%s\n%q\n%q\n", digest(contents), code.dockerfile, agentcode.Entry(code.File))
	code.Digest = hex.EncodeToString(sum.Sum(nil))
	return code, nil
}

// WriteContext writes the build context of c: the files of the
// gzip-compressed archive folder, which has the content of c.Dir at its root,
// and the recipe. The caller has checked the archive's expanded size.
func (c Code) WriteContext(folder io.Reader, out io.Writer) error {
	gz, err := gzip.NewReader(folder)
	if err != nil {
		return fmt.Errorf("agentimage: read source: %w", err)
	}
	defer func() { _ = gz.Close() }()
	zw := gzip.NewWriter(out)
	tw := tar.NewWriter(zw)
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("agentimage: read source: %w", err)
		}
		if name := path.Clean(tarball.TrimLeadingDotSlash(h.Name)); name == "." || skipped(name) {
			continue
		}
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("agentimage: write context: %w", err)
		}
		if _, err := io.Copy(tw, tr); err != nil { //nolint:gosec // G110: the caller checked the archive's expanded size.
			return fmt.Errorf("agentimage: write context: %w", err)
		}
	}
	for _, f := range []struct{ name, content string }{{Dockerfile, c.dockerfile}, {agentcode.EntryFile, agentcode.Entry(c.File)}} {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.name, Mode: 0o644, Size: int64(len(f.content))}); err != nil {
			return fmt.Errorf("agentimage: write context: %w", err)
		}
		if _, err := io.WriteString(tw, f.content); err != nil {
			return fmt.Errorf("agentimage: write context: %w", err)
		}
	}
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		return fmt.Errorf("agentimage: write context: %w", err)
	}
	return nil
}
