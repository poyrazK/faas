package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"gopkg.in/yaml.v3"
)

// composeFileSecretSet is what a deploy reads for the Compose secrets
// declared with file: (ADR-20261213183620): each value as the app secret
// api.ComposeFileSecretName names, and the files to keep out of the source.
type composeFileSecretSet struct {
	pairs []secretsPair
	paths []string
}

// composeFileSecrets reads the file: secrets a service of the Compose file in
// root uses. A key --secrets-file already gives is left to it. A file that is
// missing is skipped with a note, as the guest then writes no file; one over
// the largest plan's value size, or not text, fails the deploy.
func composeFileSecrets(root string, given []secretsPair) (composeFileSecretSet, error) {
	var out composeFileSecretSet
	file := composeFileIn(root)
	if file == "" {
		return out, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		// The scan reports an unreadable Compose file; nothing to send here.
		return out, nil //nolint:nilerr // the scan owns this error.
	}
	var doc struct {
		Services map[string]struct {
			Secrets []any `yaml:"secrets"`
		} `yaml:"services"`
		Secrets map[string]struct {
			File string `yaml:"file"`
		} `yaml:"secrets"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		// The scan reports a malformed file; nothing to send here.
		return out, nil //nolint:nilerr // the scan owns this error.
	}
	used := map[string]bool{}
	for _, service := range doc.Services {
		for _, entry := range service.Secrets {
			switch typed := entry.(type) {
			case string:
				used[strings.TrimSpace(typed)] = true
			case map[string]any:
				if source, ok := typed["source"].(string); ok {
					used[strings.TrimSpace(source)] = true
				}
			}
		}
	}
	limits, _ := api.LimitsFor(api.PlanScale)
	for _, name := range slices.Sorted(maps.Keys(doc.Secrets)) {
		path := strings.TrimSpace(doc.Secrets[name].File)
		if path == "" || !used[name] {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, filepath.Dir(file), filepath.FromSlash(path))
		}
		out.paths = append(out.paths, path)
		key := api.ComposeFileSecretName(name)
		if slices.ContainsFunc(given, func(p secretsPair) bool { return p.Key == key }) {
			continue
		}
		value, readErr := os.ReadFile(path)
		if os.IsNotExist(readErr) {
			_, _ = fmt.Fprintf(osStderr, "Compose secret %q: %s does not exist; set %s with `gregale secrets set` or create the file.\n", name, path, key)
			continue
		}
		if readErr != nil {
			return out, fmt.Errorf("secret %q: %w", name, readErr)
		}
		if len(value) > limits.SecretValueMaxBytes {
			return out, fmt.Errorf("secret %q: %s is %d bytes; a secret holds at most %d", name, path, len(value), limits.SecretValueMaxBytes)
		}
		if !utf8.Valid(value) || strings.ContainsRune(string(value), 0) {
			return out, fmt.Errorf("secret %q: %s is not text; secrets hold text such as a password, key or PEM file", name, path)
		}
		out.pairs = append(out.pairs, secretsPair{Key: key, Value: string(value)})
	}
	return out, nil
}
