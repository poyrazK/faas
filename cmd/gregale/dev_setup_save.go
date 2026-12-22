package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"gopkg.in/yaml.v3"
)

type devSetupSavedConfig struct {
	Path    string         `json:"path"`
	DryRun  bool           `json:"dry_run"`
	Changed bool           `json:"changed"`
	Values  map[string]any `json:"dev"`
}

func saveDevSetup(receipt devSetupReceipt, postgres bool, region, from string, dryRun bool) (*devSetupSavedConfig, error) {
	env, err := portableDevFile(receipt.Path, receipt.EnvFile)
	if err != nil {
		return nil, err
	}
	services, err := portableDevFile(receipt.Path, receipt.ServiceOverridesFile)
	if err != nil {
		return nil, err
	}
	values := map[string]any{"ttl": receipt.TTL, "postgres": postgres, "postgres_region": region, "postgres_from": from, "env_file": env, "service_override_file": services, "buckets": receipt.Buckets}
	edit, exists, err := devSetupManifestEdit(receipt.Path, values)
	if err != nil {
		return nil, err
	}
	result := &devSetupSavedConfig{Path: edit.path, DryRun: dryRun, Changed: !bytes.Equal(edit.before, edit.after), Values: values}
	if dryRun || !result.Changed {
		return result, nil
	}
	if exists {
		err = applyStartFileEdit(receipt.Path, edit)
	} else {
		err = createDevSetupManifest(edit)
	}
	if err != nil {
		return nil, fmt.Errorf("save developer defaults: %w", err)
	}
	return result, nil
}

func portableDevFile(source, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	rel, err := filepath.Rel(source, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", errors.New("saved setup files must be inside the source directory; move the env or service override file there before using --save")
	}
	// Resolve symlinks as well, so a portable-looking path cannot depend on
	// another checkout or the original developer's home directory.
	if _, _, err := readStartEditableFile(source, path); err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

func devSetupManifestEdit(source string, values map[string]any) (startFileEdit, bool, error) {
	edit, exists, err := manifestFileEdit(source, "--save supports gregale.yaml or gregale.yml; migrate gregale.toml explicitly before saving developer defaults")
	if err != nil {
		return edit, false, err
	}
	after, err := mergeDevSetupYAML(edit.before, values)
	edit.after = after
	return edit, exists, err
}

// manifestFileEdit finds source's gregale.yaml (or .yml) and reads it for a
// guided edit; a missing file is a new gregale.yaml. A gregale.toml is
// refused with tomlRefusal.
func manifestFileEdit(source, tomlRefusal string) (startFileEdit, bool, error) {
	edit := startFileEdit{path: filepath.Join(source, "gregale.yaml"), mode: 0644}
	for _, filename := range []string{"gregale.yaml", "gregale.yml", "gregale.toml"} {
		path := filepath.Join(source, filename)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return edit, false, err
		}
		if filename == "gregale.toml" {
			return edit, false, errors.New(tomlRefusal)
		}
		var err error
		edit.path = path
		edit.before, edit.mode, err = readStartEditableFile(source, path)
		if err != nil {
			return edit, false, err
		}
		return edit, true, nil
	}
	return edit, false, nil
}

func mergeDevSetupYAML(before []byte, values map[string]any) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(before, &document); err != nil {
		return nil, fmt.Errorf("read manifest YAML: %w", err)
	}
	if len(document.Content) == 0 {
		document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("manifest must be a YAML mapping")
	}
	dev := devSetupMappingValue(root, "dev")
	if dev == nil {
		dev = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "dev"}, dev)
	}
	if dev.Kind != yaml.MappingNode {
		return nil, errors.New("manifest dev must be a direct YAML mapping to save setup choices")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		old := devSetupMappingValue(dev, key)
		if old == nil && devSetupZero(values[key]) {
			// Do not write empty choices (env_file: "", buckets: null) that the
			// manifest never had; an existing key is still updated.
			continue
		}
		var value yaml.Node
		if err := value.Encode(values[key]); err != nil {
			return nil, err
		}
		if old != nil {
			value.HeadComment, value.LineComment, value.FootComment = old.HeadComment, old.LineComment, old.FootComment
			*old = value
		} else {
			dev.Content = append(dev.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &value)
		}
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	// Keep the file's own indentation; re-encoding with a different width
	// would rewrite every nested line of the user's manifest.
	encoder.SetIndent(devSetupIndent(before))
	if err := encoder.Encode(&document); err != nil {
		return nil, err
	}
	if err := encoder.Close(); err != nil {
		return nil, err
	}
	manifest, err := gregalemanifest.ParseBytes(output.Bytes())
	if err != nil {
		return nil, fmt.Errorf("validate saved setup: %w", err)
	}
	if err := manifest.Validate(); err != nil {
		return nil, fmt.Errorf("validate saved setup: %w", err)
	}
	return output.Bytes(), nil
}

// devSetupZero reports a choice with nothing to save.
func devSetupZero(value any) bool {
	switch v := value.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case bool:
		return !v
	case []string:
		return len(v) == 0
	}
	rv := reflect.ValueOf(value)
	return (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Map) && rv.Len() == 0
}

// devSetupIndent returns the indentation width the manifest already uses
// (the first indented mapping line), or 2 for a new or flat file.
func devSetupIndent(before []byte) int {
	for _, line := range strings.Split(string(before), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		width := len(line) - len(trimmed)
		if width == 0 || trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "- ") {
			continue
		}
		if width >= 2 && width <= 8 {
			return width
		}
		break
	}
	return 2
}

func devSetupMappingValue(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func createDevSetupManifest(edit startFileEdit) error {
	file, err := os.CreateTemp(filepath.Dir(edit.path), ".gregale-setup-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = file.Close(); _ = os.Remove(file.Name()) }()
	if err := file.Chmod(edit.mode); err != nil {
		return err
	}
	if _, err := file.Write(edit.after); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Linking the completed file refuses to overwrite a file created since
	// the preview. The temporary name is removed by the deferred cleanup.
	return os.Link(file.Name(), edit.path)
}
