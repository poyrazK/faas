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
	"github.com/onebox-faas/faas/pkg/reposcan"
)

// composeFileSecretSet is what a deploy reads for the Compose secrets
// declared with file: (ADR-20261213183620): each value as the app secret
// api.ComposeFileSecretName names, the files to keep out of the source, and
// the services (lower-case workload names) each key goes to.
type composeFileSecretSet struct {
	pairs  []secretsPair
	paths  []string
	owners map[string][]string
}

// composeFileSecrets reads the file: secrets the scan of root finds. The scan
// interpolates the paths as Compose does and keeps only files inside the
// source, so a cloned project cannot point a deploy at a file elsewhere on
// the machine; a symlink out of the source is refused here too. A key
// --secrets-file already gives is left to it. A file that is missing is
// skipped with a note, as the guest then writes no file; one over the largest
// plan's value size, or not text, fails the deploy, as does one key read from
// two different files.
func composeFileSecrets(root string, given []secretsPair) (composeFileSecretSet, error) {
	var out composeFileSecretSet
	scan, err := reposcan.Scan(os.DirFS(root))
	if err != nil {
		// The server's scan reports the same problem with the upload.
		return out, nil //nolint:nilerr // the scan owns this error.
	}
	sources := map[string]string{}
	out.owners = map[string][]string{}
	for _, workload := range scan.Workloads {
		for key, rel := range workload.SecretFileSources {
			if other, seen := sources[key]; seen && other != rel {
				return out, fmt.Errorf("%s is read from both %s and %s; give the Compose secrets different names", key, other, rel)
			}
			sources[key] = rel
			out.owners[key] = append(out.owners[key], strings.ToLower(workload.Name))
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return out, fmt.Errorf("resolve source: %w", err)
	}
	limits, _ := api.LimitsFor(api.PlanScale)
	for _, key := range slices.Sorted(maps.Keys(sources)) {
		path := filepath.Join(root, filepath.FromSlash(sources[key]))
		out.paths = append(out.paths, path)
		if slices.ContainsFunc(given, func(p secretsPair) bool { return p.Key == key }) {
			continue
		}
		value, readErr := readSourceFile(realRoot, path)
		if os.IsNotExist(readErr) {
			_, _ = fmt.Fprintf(osStderr, "Compose secret file %s does not exist; set %s with `gregale env set` or create the file.\n", sources[key], key)
			continue
		}
		if readErr != nil {
			return out, fmt.Errorf("%s: %w", sources[key], readErr)
		}
		if len(value) > limits.SecretValueMaxBytes {
			return out, fmt.Errorf("%s is %d bytes; a secret holds at most %d", sources[key], len(value), limits.SecretValueMaxBytes)
		}
		if !utf8.Valid(value) || strings.ContainsRune(string(value), 0) {
			return out, fmt.Errorf("%s is not text; secrets hold text such as a password, key or PEM file", sources[key])
		}
		out.pairs = append(out.pairs, secretsPair{Key: key, Value: string(value)})
	}
	return out, nil
}

// readSourceFile reads path only when it resolves inside realRoot.
func readSourceFile(realRoot, path string) ([]byte, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(realRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("it links outside the project; keep secret files inside it")
	}
	return os.ReadFile(resolved)
}

// addTo adds the services each file: secret goes to, so a key reaches only
// the services that declare it.
func (s composeFileSecretSet) addTo(owners projectSecretOwners) projectSecretOwners {
	if len(s.owners) == 0 {
		return owners
	}
	if owners == nil {
		owners = projectSecretOwners{}
	}
	for key, services := range s.owners {
		if owners[key] == nil {
			owners[key] = map[string]bool{}
		}
		for _, service := range services {
			owners[key][service] = true
		}
	}
	return owners
}
