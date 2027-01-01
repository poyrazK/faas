//go:build linux


// adr: 20270102110000 — an app's own compiler output, kept between its builds
// beside its dependency cache. Railpack mounts it as BuildKit cache mounts,
// which a cache export leaves out, so small solves copy it in and out.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	compilerCacheHelperValue = "compiler-cache"
	// compilerCacheDir, beside the plan, holds the recipe that packs the
	// output (save/Dockerfile) and the name of its archive.
	compilerCacheDir  = "compiler-cache"
	compilerCacheName = "archive-name"
	buildctlPath      = "/usr/local/bin/buildctl"
	cargoTargetCache  = "target"
	goBuildCache      = "/root/.cache/go-build"
)

// compilerCacheBuild reports whether a build keeps its compiler output: a
// Railpack build with an app dependency cache. A warm builder keeps its
// BuildKit state, and with it the cache mounts.
func compilerCacheBuild(m api.BuildManifest) bool {
	return m.CompilerCache && m.DependencyCache && !m.KeepWarm && m.DevWatchCommand == "" && m.Framework != api.FrameworkDockerfile
}

// compilerCacheIgnored returns what stays out of the archive of the cache
// mounted at dir, and whether the cache is kept at all. Kept are caches whose
// tool checks its entries against file contents, and Cargo's, whose sources
// cargoFreshCommand re-dates. Task runners' results (Turborepo, Nx) and the
// data Next.js fetched during a build would outlive what they depend on.
func compilerCacheIgnored(dir string) ([]string, bool) {
	switch {
	case dir == goBuildCache, dir == cargoTargetCache:
		return nil, true
	case strings.HasSuffix(dir, "/.next/cache"):
		return []string{"fetch-cache", "images"}, true
	case strings.HasSuffix(dir, "/node_modules/.cache"):
		return []string{"nx", "turbo"}, true
	}
	return nil, false
}

// compilerCacheMountName is a cache name that is safe in a Dockerfile and a
// shell command; Railpack derives some names from workspace paths.
var compilerCacheMountName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// compilerImageRef is an image reference without anything a Dockerfile gives
// a meaning.
var compilerImageRef = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._:/@-]{0,255}$`)

// cargoFreshCommand makes Cargo compile the app's own crates again. Cargo
// tells an edited source by its date, and the archives the CLI uploads give
// every file the same old one, so Cargo would take an edited file for the one
// it compiled last time. Output that is not older than now, after a clock
// change, is dropped.
const cargoFreshCommand = `sh -c 'touch /tmp/.gregale-now; if [ -n "$(find target -maxdepth 3 -newer /tmp/.gregale-now -print -quit)" ]; then find target -mindepth 1 -delete; fi; rm -f /tmp/.gregale-now; find . -path ./target -prune -o -type f -exec touch {} +'`

// compilerCachePlan is a Railpack plan whose compiler caches can be reached
// from a Dockerfile, and how to do that.
type compilerCachePlan struct {
	plan          []byte
	save, restore string // Dockerfiles
	archive       string
}

var errNoCompilerCache = errors.New("the plan has no compiler cache to keep")

// planCompilerCache rewrites a plan. The Dockerfile frontend puts a slash
// before the name of each cache mount and Railpack does not, so the plan's
// names get one. The archive's name covers the whole plan: another image, tool
// version or system package starts from nothing, because compilers do not
// notice a changed system library.
func planCompilerCache(identity string, raw []byte, limit int64) (compilerCachePlan, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var plan map[string]any
	if err := dec.Decode(&plan); err != nil {
		return compilerCachePlan{}, fmt.Errorf("read Railpack plan: %w", err)
	}
	caches, _ := plan["caches"].(map[string]any)
	steps, _ := plan["steps"].([]any)
	image := planBuilderImage(steps)
	if !compilerImageRef.MatchString(image) {
		return compilerCachePlan{}, errNoCompilerCache
	}
	var kept, ignored []string
	for name, value := range caches {
		cache, _ := value.(map[string]any)
		dir, _ := cache["directory"].(string)
		ignore, keep := compilerCacheIgnored(dir)
		if !keep || !compilerCacheMountName.MatchString(name) {
			continue
		}
		kept = append(kept, name)
		for _, sub := range ignore {
			ignored = append(ignored, "--exclude=./"+name+"/"+sub)
		}
	}
	if len(kept) == 0 {
		return compilerCachePlan{}, errNoCompilerCache
	}
	slices.Sort(kept)
	slices.Sort(ignored)
	for _, value := range steps {
		if step, ok := value.(map[string]any); ok {
			useCompilerCaches(step, caches, kept)
		}
	}
	for _, name := range kept {
		caches["/"+name] = caches[name]
		delete(caches, name)
	}
	out, err := json.Marshal(plan)
	if err != nil {
		return compilerCachePlan{}, fmt.Errorf("write Railpack plan: %w", err)
	}
	sum := sha256.Sum256(append([]byte(identity+"\n"), raw...))
	archive := api.BuildCompilerCachePrefix + hex.EncodeToString(sum[:8]) + ".tar.gz"
	return compilerCachePlan{plan: out, archive: archive,
		save: compilerCacheDockerfile(image, "", kept,
			fmt.Sprintf(`mkdir /out; tar -C /cache %s -cf - . | gzip -1 > /out/a && [ "$(stat -c %%s /out/a)" -le %d ] || : > /out/a; mv /out/a /out/%s`, strings.Join(ignored, " "), limit, archive)) +
			"FROM scratch\nCOPY --from=pack /out/ /\n",
		restore: compilerCacheDockerfile(image, "--mount=type=bind,source="+archive+",target=/kept ", kept,
			`tar -C /cache -xzf /kept || { find /cache -mindepth 2 -delete; exit 1; }`)}, nil
}

// planBuilderImage returns the image the plan's first step starts from.
func planBuilderImage(steps []any) string {
	for _, value := range steps {
		step, _ := value.(map[string]any)
		inputs, _ := step["inputs"].([]any)
		for _, value := range inputs {
			input, _ := value.(map[string]any)
			if image, _ := input["image"].(string); image != "" {
				return image
			}
		}
	}
	return ""
}

// useCompilerCaches renames the kept caches in one step and re-dates the
// sources of a step that compiles with Cargo.
func useCompilerCaches(step, caches map[string]any, kept []string) {
	names, _ := step["caches"].([]any)
	for i, value := range names {
		name, _ := value.(string)
		if !slices.Contains(kept, name) {
			continue
		}
		names[i] = "/" + name
		if cache, _ := caches[name].(map[string]any); cache["directory"] == cargoTargetCache {
			commands, _ := step["commands"].([]any)
			fresh := map[string]any{"cmd": cargoFreshCommand, "customName": "mark sources as changed"}
			step["commands"] = append([]any{fresh}, commands...)
		}
	}
}

// compilerCacheDockerfile runs one shell command with each cache mounted at
// /cache/<name>.
func compilerCacheDockerfile(image, mounts string, caches []string, command string) string {
	for _, name := range caches {
		mounts += "--mount=type=cache,id=" + name + ",target=/cache/" + name + " "
	}
	run, _ := json.Marshal([]string{"/bin/bash", "-o", "pipefail", "-c", command}) // strings always marshal
	return "FROM " + image + " AS pack\nRUN " + mounts + string(run) + "\n"
}

// runCompilerCache is the helper the build shell runs right after `railpack
// prepare`: it rewrites the plan at args[0] and restores the archive in
// args[1], if there is one for this plan. It never fails the build.
func runCompilerCache(args []string) int {
	if len(args) != 2 {
		return 0
	}
	if err := prepareCompilerCache(args[0], args[1]); err != nil && !errors.Is(err, errNoCompilerCache) {
		fmt.Fprintf(os.Stderr, "Compiler output of the last build not used: %v\n", err)
	}
	return 0
}

func prepareCompilerCache(planPath, importedDir string) error {
	dir := filepath.Join(filepath.Dir(planPath), compilerCacheDir)
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("clear compiler cache recipe: %w", err)
	}
	raw, err := readSmallRegularFile(planPath, api.PublicBuildPlanMaxBytes)
	if err != nil {
		return fmt.Errorf("read Railpack plan: %w", err)
	}
	p, err := planCompilerCache(railpackFrontendRef, raw, api.BuildCompilerCacheMaxBytes)
	if err != nil {
		return err
	}
	for name, content := range map[string]string{"save/Dockerfile": p.save, "restore/Dockerfile": p.restore, compilerCacheName: p.archive} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("write compiler cache recipe: %w", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return fmt.Errorf("write compiler cache recipe: %w", err)
		}
	}
	if err := replacePlan(planPath, p.plan); err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(importedDir, p.archive))
	if err != nil || info.Size() == 0 {
		return nil //nolint:nilerr // nothing kept yet, or nothing worth keeping
	}
	started := time.Now()
	if out, err := exec.Command(buildctlPath, compilerCacheSolve(filepath.Join(dir, "restore"), importedDir)...).CombinedOutput(); err != nil {
		return fmt.Errorf("restore: %w (%s)", err, tailOf(out, 1024))
	}
	fmt.Fprintf(os.Stderr, "Restored compiler output of the last build: %d MB in %.1f s\n", info.Size()>>20, time.Since(started).Seconds())
	return nil
}

func compilerCacheSolve(recipe, context string, more ...string) []string {
	return append([]string{"--addr", "unix://" + buildkitSocketPath, "build", "--frontend", "dockerfile.v0", "--progress", "plain",
		"--local", "context=" + context, "--local", "dockerfile=" + recipe}, more...)
}

// compilerCacheMissing reports whether the build whose plan is at planPath
// keeps compiler output that importedDir does not hold, so that the
// dependency cache must be exported even if its layers did not change.
func compilerCacheMissing(planPath, importedDir string) bool {
	name, err := os.ReadFile(filepath.Join(filepath.Dir(planPath), compilerCacheDir, compilerCacheName))
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(importedDir, string(name)))
	return err != nil
}

// saveCompilerCache adds the compiler output to the dependency cache a build
// just exported. If that fails, or the result is too large, it leaves an empty
// archive, so that later builds do not export their cache again only to retry.
func saveCompilerCache(m api.BuildManifest, run func(args []string) ([]byte, error)) {
	recipe := filepath.Join(filepath.Dir(m.OutDir), compilerCacheDir)
	cache := filepath.Join(m.OutDir, "cache")
	name, err := os.ReadFile(filepath.Join(recipe, compilerCacheName))
	if err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(cache, "index.json")); err != nil {
		return // the imported cache was kept, and the output in it with it
	}
	archive := filepath.Join(cache, string(name))
	out, err := run(compilerCacheSolve(filepath.Join(recipe, "save"), filepath.Join(recipe, "save"), "--output", "type=local,dest="+cache))
	if err == nil {
		err = compilerCacheFits(cache, api.MaxExportedLayerBytes)
	} else {
		err = fmt.Errorf("%w (%s)", err, tailOf(out, 1024))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "guest-init: compiler output not kept: %v\n", err)
		_ = os.Remove(archive)
		_ = os.WriteFile(archive, nil, 0o600)
	}
}

// compilerCacheFits reports an error if the cache is over the size past which
// the whole dependency cache is discarded.
func compilerCacheFits(cache string, limit int64) error {
	var total int64
	if err := filepath.WalkDir(cache, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			total += info.Size()
		}
		return err
	}); err != nil {
		return err
	}
	if total > limit {
		return fmt.Errorf("the dependency cache would be %d bytes, over %d", total, limit)
	}
	return nil
}
