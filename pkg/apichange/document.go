// Package apichange compares the OpenAPI document a source brings with the
// serving release's, and finds who calls what changed (ADR-20270101120000).
package apichange

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// documentDirs are the directories below the app root, nearest first, where an
// OpenAPI file describes the app itself.
var documentDirs = []string{".", "api", "docs", "doc", "spec", "specs", "openapi", "public", "static", "schema"}

var documentNames = []string{"openapi.json", "openapi.yaml", "openapi.yml"}

// documentRank orders the places an app's document may be in; -1 is none.
func documentRank(name string) int {
	lower := strings.ToLower(name)
	dir, base := slices.Index(documentDirs, path.Dir(lower)), slices.Index(documentNames, path.Base(lower))
	if dir < 0 || base < 0 {
		return -1
	}
	return dir*len(documentNames) + base
}

// Document is the OpenAPI file of a source archive.
type Document struct {
	Path string // in the archive; empty when there is none
	JSON []byte
}

var errDocumentTooLarge = errors.New("OpenAPI document is too large")

// ReadArchive returns the OpenAPI document of the app at root in a .tar.gz.
func ReadArchive(ctx context.Context, r io.Reader, root string) (Document, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return Document{}, fmt.Errorf("open source archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	prefix := strings.Trim(path.Clean("/"+root), "/")
	if prefix != "" {
		prefix += "/"
	}
	best, found := -1, Document{}
	var raw []byte
	for archive := tar.NewReader(gz); best != 0; {
		if err := ctx.Err(); err != nil {
			return Document{}, err
		}
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Document{}, fmt.Errorf("read source archive: %w", err)
		}
		name := strings.TrimPrefix(path.Clean("/"+header.Name), "/")
		inRoot, ok := strings.CutPrefix(name, prefix)
		rank := documentRank(inRoot)
		if !ok || header.Typeflag != tar.TypeReg || rank < 0 || best >= 0 && rank >= best {
			continue
		}
		raw, err = io.ReadAll(io.LimitReader(archive, api.APIChangeMaxDocumentBytes+1))
		if err != nil {
			return Document{}, fmt.Errorf("read %s: %w", name, err)
		}
		best, found = rank, Document{Path: name}
	}
	if best < 0 {
		return Document{}, nil
	}
	if len(raw) > api.APIChangeMaxDocumentBytes {
		return found, errDocumentTooLarge
	}
	found.JSON, err = documentJSON(raw)
	return found, err
}

// documentJSON turns YAML into JSON, so one parser reads every document.
func documentJSON(raw []byte) ([]byte, error) {
	if json.Valid(raw) {
		return raw, nil
	}
	var value any
	if err := yaml.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("parse OpenAPI document: %w", err)
	}
	out, err := json.Marshal(stringKeys(value))
	if err != nil {
		return nil, fmt.Errorf("convert OpenAPI document: %w", err)
	}
	if len(out) > api.APIChangeMaxDocumentBytes {
		return nil, errDocumentTooLarge
	}
	return out, nil
}

// stringKeys makes keys such as the response status 200 strings.
func stringKeys(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			v[key] = stringKeys(child)
		}
	case map[any]any:
		out := make(map[string]any, len(v))
		for key, child := range v {
			out[fmt.Sprint(key)] = stringKeys(child)
		}
		return out
	case []any:
		for i, child := range v {
			v[i] = stringKeys(child)
		}
	}
	return value
}
