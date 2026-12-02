package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// nodeTraceHelperValue re-executes guest-init after `railpack prepare` to
// end a Node app's build with the dependency trace (ADR-20261130205742).
const nodeTraceHelperValue = "node-trace"

// nodeTraceBuild reports whether a build asks for the dependency trace: a
// Railpack Node container build on the shared runner base, not a watch-mode
// developer image.
func nodeTraceBuild(m api.BuildManifest) bool {
	return m.NodeTrace && m.NodeTraceScript != "" && m.SharedRuntime && !m.Function && m.DevWatchCommand == "" &&
		(m.Framework == api.FrameworkRailpackNode || m.Framework == api.FrameworkAuto)
}

// nodeTraceMaxScript bounds the trace script the helper reads; it is about
// 870 KiB.
const nodeTraceMaxScript = 4 << 20

// writeNodeTraceScript writes the manifest's trace script beside the plan
// for the helper, and returns its path.
func writeNodeTraceScript(planPath, script string) (string, error) {
	p := filepath.Join(filepath.Dir(planPath), "gregale-node-trace.cjs")
	if err := os.WriteFile(p, []byte(script), 0o644); err != nil {
		return "", fmt.Errorf("write node trace script: %w", err)
	}
	return p, nil
}

// runNodeTrace stamps the plan at args[0] for the app in args[1] with the
// trace script at args[2]; the app's start command is args[3] ("" for
// Railpack's) and its release command args[4]. It never fails the build: an
// app it does not apply to, or a plan it cannot read, builds as Railpack
// planned it.
func runNodeTrace(args []string) int {
	if len(args) != 5 {
		return 0
	}
	if err := stampNodeTracePlan(args[0], args[1], args[2], args[3], args[4]); err != nil && !errors.Is(err, sharedruntime.ErrNoNodeTrace) {
		fmt.Fprintf(os.Stderr, "Node dependency trace not applied: %v\n", err)
	}
	return 0
}

func stampNodeTracePlan(planPath, workdir, scriptPath, start, release string) error {
	if nodeTraceOptedOut(workdir) {
		fmt.Fprintln(os.Stderr, "Node dependency trace: off (trace_dependencies: false in gregale.yaml); the app ships all of node_modules")
		return sharedruntime.ErrNoNodeTrace
	}
	script, err := readSmallRegularFile(scriptPath, nodeTraceMaxScript)
	if err != nil {
		return fmt.Errorf("read node trace script: %w", err)
	}
	pkg, err := readSmallRegularFile(filepath.Join(workdir, "package.json"), nextStandaloneMaxPackageJSON)
	if err != nil {
		return sharedruntime.ErrNoNodeTrace
	}
	plan, err := readSmallRegularFile(planPath, api.PublicBuildPlanMaxBytes)
	if err != nil {
		return fmt.Errorf("read Railpack plan: %w", err)
	}
	stamped, err := sharedruntime.StampNodeTrace(plan, pkg, string(script), start, release)
	if err != nil {
		return err
	}
	if len(stamped) > api.PublicBuildPlanMaxBytes {
		return fmt.Errorf("stamped plan is %d bytes, over %d: %w", len(stamped), api.PublicBuildPlanMaxBytes, sharedruntime.ErrNoNodeTrace)
	}
	return replacePlan(planPath, stamped)
}

// nodeTraceOptedOut reports whether the source's gregale.yaml sets
// `trace_dependencies: false`. The CLI validated the file strictly; this
// reads only the one key, and a file it cannot read leaves the trace on.
func nodeTraceOptedOut(workdir string) bool {
	data, err := readSmallRegularFile(filepath.Join(workdir, "gregale.yaml"), nextStandaloneMaxPackageJSON)
	if err != nil {
		return false
	}
	var m struct {
		TraceDependencies *bool `yaml:"trace_dependencies"`
	}
	if yaml.Unmarshal(data, &m) != nil || m.TraceDependencies == nil {
		return false
	}
	return !*m.TraceDependencies
}

// replacePlan writes plan over planPath through a temp file renamed into
// place: a failed write (a full disk) leaves Railpack's plan whole.
func replacePlan(planPath string, plan []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(planPath), ".railpack-plan-*.json")
	if err != nil {
		return fmt.Errorf("create stamped plan: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, writeErr := tmp.Write(plan)
	if err := errors.Join(writeErr, tmp.Chmod(0o644), tmp.Close()); err != nil {
		return fmt.Errorf("write stamped plan: %w", err)
	}
	if err := os.Rename(tmp.Name(), planPath); err != nil {
		return fmt.Errorf("replace Railpack plan: %w", err)
	}
	return nil
}
