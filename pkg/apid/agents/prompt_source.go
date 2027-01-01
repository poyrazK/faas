package agents

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// PromptFile is an agent's prompt file in a repository.
type PromptFile struct {
	Path       string
	Executable bool
}

// FindPromptFile looks in a repository archive for the prompt file of an
// agent: the one that a gregale.yaml names for it and that holds exactly
// base, the prompt it was tested against. archive is read twice, because a
// prompt may come before the file that names it.
func FindPromptFile(archive io.ReadSeeker, agent, base string) (PromptFile, error) {
	named := map[string]bool{}
	manifests := 0
	err := eachSourceFile(archive, func(name string, h *tar.Header, r io.Reader) error {
		if file := path.Base(name); file != "gregale.yaml" && file != "gregale.yml" || h.Size > api.EnvironmentGitOpsMaxDefinitionBytes {
			return nil
		}
		if manifests++; manifests > api.AgentPromptFixManifestsMax {
			return &PromptRefused{fmt.Sprintf("the repository has more than %d gregale.yaml files; change the prompt file yourself", api.AgentPromptFixManifestsMax)}
		}
		raw, err := io.ReadAll(io.LimitReader(r, api.EnvironmentGitOpsMaxDefinitionBytes))
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		m, err := gregalemanifest.ParseBytes(raw)
		if err != nil {
			return nil //nolint:nilerr // another kind of manifest, or one that cannot be deployed
		}
		for _, a := range m.Agents {
			if a.Name == agent {
				named[path.Join(path.Dir(name), a.Prompt)] = true
			}
		}
		return nil
	})
	if err != nil {
		return PromptFile{}, err
	}
	if len(named) == 0 {
		return PromptFile{}, &PromptRefused{fmt.Sprintf("no gregale.yaml on the branch declares an agent named %s", agent)}
	}
	var found []PromptFile
	err = eachSourceFile(archive, func(name string, h *tar.Header, r io.Reader) error {
		if !named[name] || h.Size != int64(len(base)) {
			return nil
		}
		raw, err := io.ReadAll(io.LimitReader(r, h.Size))
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if string(raw) == base {
			found = append(found, PromptFile{Path: name, Executable: h.Mode&0o111 != 0})
		}
		return nil
	})
	switch {
	case err != nil:
		return PromptFile{}, err
	case len(found) == 0:
		return PromptFile{}, &PromptRefused{"the prompt file on the branch has changed since the version that was tested; explain the failure again after the next release"}
	case len(found) > 1:
		return PromptFile{}, &PromptRefused{fmt.Sprintf("more than one gregale.yaml declares the agent %s with this prompt; change the prompt file yourself", agent)}
	}
	return found[0], nil
}

// eachSourceFile calls visit for each regular file of a gzipped repository
// archive, by its path below the archive's one root folder. Nothing is
// written to the host.
func eachSourceFile(archive io.ReadSeeker, visit func(name string, h *tar.Header, r io.Reader) error) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind the repository: %w", err)
	}
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("open the repository: %w", err)
	}
	defer func() { _ = gz.Close() }()
	expanded := &io.LimitedReader{R: gz, N: api.EnvironmentGitOpsMaxExpandedArchiveBytes}
	tr := tar.NewReader(expanded)
	for count := 0; ; count++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if expanded.N <= 0 || count >= api.SourceArchiveMaxEntries {
			return &PromptRefused{"the repository is too large to read; change the prompt file yourself"}
		}
		if err != nil {
			return fmt.Errorf("read the repository: %w", err)
		}
		_, name, ok := strings.Cut(path.Clean(h.Name), "/")
		if h.Typeflag != tar.TypeReg || !ok || !path.IsAbs("/"+name) || strings.HasPrefix(name, "../") || strings.ContainsAny(name, "\\\x00") {
			continue
		}
		if err := visit(name, h, tr); err != nil {
			return err
		}
	}
}
