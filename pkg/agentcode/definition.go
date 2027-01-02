package agentcode

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Definition is what the build of an agent wrote: the settings, unchecked,
// and a digest of the program and them.
type Definition struct{ JSON, BundleDigest string }

// ReadDefinition reads it from the root of a built image, whose files the
// build chose: links that leave the root and large files are refused.
func ReadDefinition(dir string) (Definition, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Definition{}, fmt.Errorf("agentcode: open image: %w", err)
	}
	defer func() { _ = root.Close() }()
	settings, err := open(root, DefinitionPath)
	if err != nil {
		return Definition{}, err
	}
	defer func() { _ = settings.Close() }()
	raw, err := io.ReadAll(io.LimitReader(settings, int64(api.AgentDefinitionMaxBytes)+1))
	switch {
	case err != nil:
		return Definition{}, fmt.Errorf("agentcode: read settings: %w", err)
	case len(raw) > api.AgentDefinitionMaxBytes:
		return Definition{}, fmt.Errorf("agentcode: the agent's settings exceed %d bytes", api.AgentDefinitionMaxBytes)
	case !utf8.Valid(raw) || strings.ContainsRune(string(raw), 0):
		return Definition{}, errors.New("agentcode: the agent's settings are not text")
	}
	bundle, err := open(root, BundlePath)
	if err != nil {
		return Definition{}, err
	}
	defer func() { _ = bundle.Close() }()
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "gregale-agent-bundle-v1\n%d\n%s\n", len(raw), raw)
	if _, err := io.Copy(sum, bundle); err != nil {
		return Definition{}, fmt.Errorf("agentcode: read bundle: %w", err)
	}
	return Definition{JSON: string(raw), BundleDigest: hex.EncodeToString(sum.Sum(nil))}, nil
}

func open(root *os.Root, path string) (*os.File, error) {
	name := strings.TrimPrefix(path, "/")
	info, err := root.Stat(name)
	if err != nil {
		return nil, fmt.Errorf("agentcode: the image has no %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("agentcode: %s is not a file: %w", path, fs.ErrInvalid)
	}
	return root.Open(name)
}
