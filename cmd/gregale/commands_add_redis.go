package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"gopkg.in/yaml.v3"
)

// addRedisResult is `gregale add redis --json`.
type addRedisResult struct {
	Cache        string `json:"cache"`
	App          string `json:"app,omitempty"`
	EnvKey       string `json:"env_key"`
	CacheCreated bool   `json:"cache_created"`
	Bound        bool   `json:"bound"`
	// Saved is the gregale.yaml that now declares the cache; empty with
	// --no-save or when it already did.
	Saved  string `json:"saved,omitempty"`
	DryRun bool   `json:"dry_run,omitempty"`
}

type addRedisOptions struct {
	cache, app, envKey string
	create             gregalemanifest.CacheCreate
	noSave, dryRun     bool
}

// cmdAddRedis declares a managed Redis cache for an app in gregale.yaml and,
// when the app exists, creates and binds the cache now
// (ADR-20261116192126 amendment 3). For an app not deployed yet it only
// writes the entry: its first deploy creates the cache and binds it before
// the upload, so the app starts with REDIS_URL.
func cmdAddRedis(args []string) int {
	fs := newFlagSet("add redis", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	envKey := fs.String("environment-key", api.ManagedValkeyDefaultBindingEnv, "variable that gets the cache's URL")
	memory := fs.Int("memory", 0, "data size in MB for a new cache, a multiple of 32 up to 512 (default 128)")
	policy := fs.String("eviction-policy", "", "maxmemory policy for a new cache (default allkeys-lru)")
	idle := fs.Int("idle-timeout", 0, "seconds without traffic before a new cache parks (default 900)")
	noSave := fs.Bool("no-save", false, "create and bind only; do not declare the cache in gregale.yaml")
	dryRun := fs.Bool("dry-run", false, "show what would change without changing anything")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	fillLinkedApp(app)
	opts := addRedisOptions{app: strings.TrimSpace(*app), envKey: strings.TrimSpace(*envKey), noSave: *noSave, dryRun: *dryRun,
		create: gregalemanifest.CacheCreate{MemoryMB: *memory, EvictionPolicy: strings.TrimSpace(*policy), IdleTimeoutS: *idle}}
	if fs.NArg() == 1 {
		opts.cache = strings.TrimSpace(fs.Arg(0))
	} else if fs.NArg() == 0 && opts.app != "" {
		opts.cache = opts.app + "-redis"
	}
	if problem := opts.validate(); problem != "" || fs.NArg() > 1 {
		if problem != "" {
			PrintFail(os.Stderr, "%s", problem)
		}
		PrintUsage(os.Stderr, "usage: gregale add redis [NAME] [--app APP] [--environment-key KEY] [--memory MB] [--eviction-policy POLICY] [--idle-timeout SECONDS] [--no-save] [--dry-run]", "add")
		return 1
	}
	cwd, err := os.Getwd()
	if err != nil {
		return printErr("Could not read the current directory", err)
	}
	result, err := addRedis(context.Background(), cwd, opts)
	if err != nil {
		return printErr("Could not add Redis", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	printAddRedis(result)
	return 0
}

func (o addRedisOptions) validate() string {
	switch {
	case o.cache == "":
		return "name the cache, or run this in an app's checkout (or with --app) to name it <app>-redis"
	case !api.ValidAppSlug(o.cache):
		return fmt.Sprintf("%q is not a cache name; use lowercase letters, digits and dashes", o.cache)
	case o.app != "" && !api.ValidAppSlug(o.app):
		return fmt.Sprintf("%q is not an app name", o.app)
	case o.noSave && o.app == "":
		return "--no-save binds now, which needs --app or a linked app"
	}
	if problem := api.ValidateManagedValkeyBindingEnvKey(o.envKey); problem != nil {
		return problem.Detail
	}
	m := gregalemanifest.Manifest{Caches: []gregalemanifest.CacheDependency{o.dependency("")}}
	if err := m.Validate(); err != nil {
		return err.Error()
	}
	return ""
}

// dependency is the caches: entry; app is set only when the checkout
// deploys another app.
func (o addRedisOptions) dependency(app string) gregalemanifest.CacheDependency {
	create := o.create
	entry := gregalemanifest.CacheDependency{Cache: o.cache, App: app, Create: &create}
	if o.envKey != api.ManagedValkeyDefaultBindingEnv {
		entry.EnvironmentKey = o.envKey
	}
	return entry
}

func addRedis(ctx context.Context, cwd string, opts addRedisOptions) (addRedisResult, error) {
	result := addRedisResult{Cache: opts.cache, App: opts.app, EnvKey: opts.envKey, DryRun: opts.dryRun}
	linked, _ := linkedAppSlug(cwd)
	if !opts.noSave {
		saved, err := saveManifestRedisEntry(cwd, linked, opts)
		if err != nil {
			return result, err
		}
		result.Saved = saved
	}
	if opts.app == "" {
		return result, nil
	}
	client, err := authedClient()
	if err != nil {
		return result, fmt.Errorf("not logged in: %w", err)
	}
	if _, err := client.GetApp(ctx, opts.app); isNotFound(err) {
		// Not deployed yet: its first deploy creates and binds the cache.
		result.App = opts.app
		return result, nil
	} else if err != nil {
		return result, err
	}
	// Only the checkout's own app deploys this gregale.yaml, so only its
	// binding is the manifest's: a manifest binding on another app would be
	// removed by that app's next deploy from its own checkout.
	manifestOwned := !opts.noSave && linked != "" && linked == opts.app
	return bindAddRedis(ctx, client, opts, manifestOwned, result)
}

// bindAddRedis creates the cache when missing and binds it to the app.
func bindAddRedis(ctx context.Context, client *api.Client, opts addRedisOptions, manifestOwned bool, result addRedisResult) (addRedisResult, error) {
	if _, err := client.GetRedisCache(ctx, opts.cache); isNotFound(err) {
		result.CacheCreated = true
		if !opts.dryRun {
			if _, err := client.CreateRedisCache(ctx, opts.create.Request(opts.cache)); err != nil {
				return result, fmt.Errorf("create Redis cache %s: %w", opts.cache, err)
			}
		}
	} else if err != nil {
		return result, err
	}
	source := "" // a hand binding; sent only when it is the manifest's
	if manifestOwned {
		source = api.RedisBindingSourceManifest
	}
	result.Bound = true
	if opts.dryRun {
		return result, nil
	}
	if err := bindRedisCacheCompat(ctx, client, opts.cache, api.BindRedisCacheRequest{App: opts.app, EnvKey: opts.envKey, Source: source}); err != nil {
		return result, fmt.Errorf("bind Redis cache %s to %s: %w", opts.cache, opts.app, redisBindError(ctx, client, opts.cache, opts.app, err))
	}
	return result, nil
}

// saveManifestRedisEntry adds the caches: entry to the checkout's
// gregale.yaml, creating the file when there is none. It returns the path,
// or "" when the manifest already declares the cache for the app.
func saveManifestRedisEntry(cwd, linked string, opts addRedisOptions) (string, error) {
	edit, exists, err := manifestFileEdit(cwd, "gregale add redis edits gregale.yaml or gregale.yml; add the caches: entry to gregale.toml by hand, or rerun with --no-save")
	if err != nil {
		return "", err
	}
	entryApp := ""
	if linked != "" && opts.app != "" && linked != opts.app {
		entryApp = opts.app
	}
	after, changed, err := mergeManifestRedisEntry(edit.before, opts.dependency(entryApp))
	if err != nil || !changed {
		return "", err
	}
	edit.after = after
	if opts.dryRun {
		return edit.path, nil
	}
	if exists {
		err = applyStartFileEdit(cwd, edit)
	} else {
		err = createDevSetupManifest(edit)
	}
	if err != nil {
		return "", fmt.Errorf("save gregale.yaml: %w", err)
	}
	return edit.path, nil
}

// mergeManifestRedisEntry appends entry to the manifest's caches: list,
// keeping the rest of the file. An entry for the same cache and app leaves
// the file unchanged.
func mergeManifestRedisEntry(before []byte, entry gregalemanifest.CacheDependency) ([]byte, bool, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(before, &document); err != nil {
		return nil, false, fmt.Errorf("read gregale.yaml: %w", err)
	}
	if len(document.Content) == 0 {
		document = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, false, errors.New("gregale.yaml must be a YAML mapping")
	}
	if current, err := gregalemanifest.ParseBytes(before); err == nil && current != nil {
		for _, existing := range current.Caches {
			if strings.TrimSpace(existing.Cache) != entry.Cache {
				continue
			}
			// An entry without app: applies to every app deployed from here.
			if existing.App == entry.App || existing.App == "" || entry.App == "" {
				return before, false, nil
			}
			if existing.Create != nil {
				// Another app's entry already creates it; create once.
				entry.Create = nil
			}
		}
	}
	caches := devSetupMappingValue(root, "caches")
	if caches == nil {
		caches = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "caches"}, caches)
	}
	if caches.Kind != yaml.SequenceNode {
		return nil, false, errors.New("gregale.yaml caches must be a list")
	}
	var value yaml.Node
	if err := value.Encode(entry); err != nil {
		return nil, false, err
	}
	caches.Content = append(caches.Content, &value)
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(devSetupIndent(before))
	if err := encoder.Encode(&document); err != nil {
		return nil, false, err
	}
	if err := encoder.Close(); err != nil {
		return nil, false, err
	}
	manifest, err := gregalemanifest.ParseBytes(output.Bytes())
	if err != nil {
		return nil, false, fmt.Errorf("check gregale.yaml: %w", err)
	}
	if err := manifest.Validate(); err != nil {
		if strings.Contains(err.Error(), "already sets") {
			return nil, false, fmt.Errorf("check gregale.yaml: %w; give this cache another variable with --environment-key", err)
		}
		return nil, false, fmt.Errorf("check gregale.yaml: %w", err)
	}
	return output.Bytes(), true, nil
}

func printAddRedis(result addRedisResult) {
	prefix := ""
	if result.DryRun {
		prefix = "Would have: "
	}
	if result.Saved != "" {
		PrintOK(osStdout, "%sdeclared Redis cache %s in %s", prefix, result.Cache, result.Saved)
	}
	if result.CacheCreated {
		PrintOK(osStdout, "%screated Redis cache %s", prefix, result.Cache)
	}
	switch {
	case result.Bound:
		PrintOK(osStdout, "%sbound %s to %s as %s; it takes effect at the app's next deploy or wake", prefix, result.Cache, result.App, result.EnvKey)
	case result.App != "":
		_, _ = fmt.Fprintf(osStdout, "%s is not deployed yet: `gregale deploy` creates %s and sets %s before the app first starts.\n", result.App, result.Cache, result.EnvKey)
	default:
		_, _ = fmt.Fprintf(osStdout, "The next `gregale deploy` from here creates %s and sets %s before the app starts.\n", result.Cache, result.EnvKey)
	}
}
