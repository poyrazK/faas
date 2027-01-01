// adr: 20270102110000 — which compiler output is kept, and how.
package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"os/exec"

	"github.com/onebox-faas/faas/pkg/api"
)

const compilerTestPlan = `{"caches":{
"go-build":{"directory":"/root/.cache/go-build","type":"shared"},
"cargo_target":{"directory":"target","type":"shared"},
"next-apps-web":{"directory":"/app/apps/web/.next/cache","type":"shared"},
"node-modules":{"directory":"/app/node_modules/.cache","type":"shared"},
"turbo":{"directory":"/app/.turbo/cache","type":"shared"},
"npm-install":{"directory":"/root/.npm","type":"shared"},
"x y":{"directory":"/app/x y/.next/cache","type":"shared"}},
"steps":[{"name":"packages:mise","inputs":[{"image":"ghcr.io/railwayapp/railpack-builder:mise-1"}]},
{"name":"install","caches":["npm-install","go-build"]},
{"name":"build","caches":["cargo_target","next-apps-web","turbo"],"commands":[{"cmd":"cargo build --release"}]}],"deploy":{"n":12345678901234567}}`

func TestPlanCompilerCache(t *testing.T) {
	p, err := planCompilerCache("frontend", []byte(compilerTestPlan), 100)
	if err != nil {
		t.Fatal(err)
	}
	var plan struct {
		Caches map[string]any
		Steps  []struct {
			Caches   []string
			Commands []struct{ Cmd string }
		}
		Deploy struct{ N json.Number }
	}
	if err := json.Unmarshal(p.plan, &plan); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/go-build", "/cargo_target", "/next-apps-web", "/node-modules", "turbo", "npm-install", "x y"} {
		if plan.Caches[name] == nil {
			t.Errorf("plan lacks the cache %q", name)
		}
	}
	if len(plan.Caches) != 7 || plan.Deploy.N != "12345678901234567" {
		t.Errorf("plan changed beyond its cache names: %s", p.plan)
	}
	if got := plan.Steps[1].Caches; !slices.Equal(got, []string{"npm-install", "/go-build"}) || len(plan.Steps[1].Commands) != 0 {
		t.Errorf("install step = %+v", plan.Steps[1])
	}
	build := plan.Steps[2]
	if !slices.Equal(build.Caches, []string{"/cargo_target", "/next-apps-web", "turbo"}) || len(build.Commands) != 2 || build.Commands[0].Cmd != cargoFreshCommand {
		t.Errorf("build step = %+v", build)
	}
	for _, file := range []string{p.save, p.restore} {
		for _, want := range []string{"FROM ghcr.io/railwayapp/railpack-builder:mise-1 AS pack\n", "--mount=type=cache,id=go-build,target=/cache/go-build "} {
			if !strings.Contains(file, want) {
				t.Errorf("recipe lacks %q:\n%s", want, file)
			}
		}
		for _, not := range []string{"id=turbo", "npm-install", "x y"} {
			if strings.Contains(file, not) {
				t.Errorf("recipe keeps %q:\n%s", not, file)
			}
		}
	}
	for _, want := range []string{"./next-apps-web/fetch-cache", "./node-modules/nx", "./node-modules/turbo"} {
		if !strings.Contains(p.save, "--exclude="+want) {
			t.Errorf("save recipe does not leave out %s", want)
		}
	}
	// Another image, tool version or system package starts from nothing.
	other, err := planCompilerCache("frontend", []byte(strings.Replace(compilerTestPlan, "mise-1", "mise-2", 1)), 100)
	if err != nil || other.archive == p.archive || !strings.HasPrefix(p.archive, api.BuildCompilerCachePrefix) {
		t.Errorf("archives %q and %q, %v", p.archive, other.archive, err)
	}
}

func TestPlanCompilerCacheLeavesOtherPlansAlone(t *testing.T) {
	for name, plan := range map[string]string{
		"only downloads": `{"caches":{"pip":{"directory":"/opt/pip-cache"}},"steps":[{"inputs":[{"image":"a"}]}]}`,
		"no caches":      `{"steps":[{"inputs":[{"image":"a"}]}]}`,
		"strange image":  strings.Replace(compilerTestPlan, "mise-1", `x\nRUN evil`, 1),
	} {
		if _, err := planCompilerCache("", []byte(plan), 1); !errors.Is(err, errNoCompilerCache) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Cargo compares dates, and uploaded sources all carry the same old one.
func TestCargoFreshCommand(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, at time.Time) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, nil, 0o600), os.Chtimes(path, at, at)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	run := func() {
		t.Helper()
		cmd := exec.Command("sh", "-c", cargoFreshCommand)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	lastBuild := time.Now().Add(-time.Hour)
	source, object := write("src/main.rs", time.Unix(0, 0)), write("target/release/deps/x.rlib", lastBuild)
	run()
	info, err := os.Stat(source)
	kept, keptErr := os.Stat(object)
	if err != nil || keptErr != nil || !info.ModTime().After(lastBuild) || !kept.ModTime().Equal(lastBuild) {
		t.Fatalf("source %v %v, output %v %v", info, err, kept, keptErr)
	}
	write("target/release/deps/y.rlib", time.Now().Add(time.Hour))
	run()
	if _, err := os.Stat(object); !os.IsNotExist(err) {
		t.Error("kept output from the future")
	}
}

func compilerTestBuild(t *testing.T) (m api.BuildManifest, archive string) {
	t.Helper()
	dir := t.TempDir()
	m = api.BuildManifest{OutDir: filepath.Join(dir, "out")}
	archive = filepath.Join(m.OutDir, "cache", "gregale-compiler-1.tar.gz")
	for path, content := range map[string]string{
		filepath.Join(dir, compilerCacheDir, compilerCacheName): "gregale-compiler-1.tar.gz",
		filepath.Join(m.OutDir, "cache", "index.json"):          "{}",
	} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	return m, archive
}

func TestSaveCompilerCache(t *testing.T) {
	m, archive := compilerTestBuild(t)
	saveCompilerCache(m, func(args []string) ([]byte, error) {
		if !slices.Contains(args, "type=local,dest="+filepath.Dir(archive)) {
			t.Errorf("args = %q", args)
		}
		return nil, os.WriteFile(archive, []byte("packed"), 0o600)
	})
	if got, err := os.ReadFile(archive); err != nil || string(got) != "packed" {
		t.Fatalf("archive = %q, %v", got, err)
	}

	// A failure leaves an empty archive, so the next build does not export its
	// dependency cache only to try again.
	m, archive = compilerTestBuild(t)
	saveCompilerCache(m, func([]string) ([]byte, error) { return nil, errors.New("no space") })
	if info, err := os.Stat(archive); err != nil || info.Size() != 0 {
		t.Fatalf("after a failure: %v, %v", info, err)
	}
	plan := filepath.Join(filepath.Dir(m.OutDir), "railpack-plan.json")
	if compilerCacheMissing(plan, filepath.Dir(archive)) || !compilerCacheMissing(plan, t.TempDir()) {
		t.Error("the export check does not follow the archive")
	}

	// A build that kept the imported cache exports nothing to add to.
	m, archive = compilerTestBuild(t)
	_ = os.Remove(filepath.Join(filepath.Dir(archive), "index.json"))
	saveCompilerCache(m, func([]string) ([]byte, error) { t.Error("packed without an export"); return nil, nil })
}

func TestBuildArgvCompilerCache(t *testing.T) {
	m := api.BuildManifest{Framework: api.FrameworkRailpackNode, Workdir: "/build/src", OutDir: "/build/out", DependencyCache: true, CompilerCache: true}
	helper := dependencyInputsHelperEnv + "=" + compilerCacheHelperValue
	script := buildArgv(m)[2]
	if prepare, use, check := strings.Index(script, "railpack prepare"), strings.Index(script, helper), strings.Index(script, dependencyInputsHelperValue); use < prepare || use > check {
		t.Errorf("helper does not run between the plan and the export check: %s", script)
	}
	for name, change := range map[string]func(*api.BuildManifest){
		"switch off":    func(m *api.BuildManifest) { m.CompilerCache = false },
		"no dependency": func(m *api.BuildManifest) { m.DependencyCache = false },
		"warm builder":  func(m *api.BuildManifest) { m.KeepWarm = true },
		"cache export":  func(m *api.BuildManifest) { m.CacheExportOnly = true },
	} {
		other := m
		change(&other)
		if strings.Contains(strings.Join(buildArgv(other), " "), helper) {
			t.Errorf("%s: helper runs", name)
		}
	}
}
