package builderd

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/imaged"
	"github.com/onebox-faas/faas/pkg/markers"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
	"github.com/onebox-faas/faas/pkg/state"
)

// dockerfileRunnerBase is the Gregale runner base a Dockerfile build asked
// for by declaring ARG GREGALE_RUNNER_<RUNTIME> (ADR-20261206194000 §2).
type dockerfileRunnerBase struct {
	Arg     string // e.g. GREGALE_RUNNER_NODE22
	Runtime string // e.g. node22
	Ref     string // the digest-pinned base imaged resolves for Runtime
	// Claimed reports that the build records Runtime as its shared runtime,
	// so imaged builds the layer above the base and schedd boots the base as
	// drive0. Otherwise the argument is still filled and imaged treats the
	// image as it did before.
	Claimed bool
}

// errDockerfileRunnerBase is a customer error in the runner-base ARG.
var errDockerfileRunnerBase = errors.New("dockerfile runner base")

// runnerBaseRuntimes lists the runner bases a Dockerfile can name, sorted.
func runnerBaseRuntimes() []string {
	var out []string
	for _, rt := range []string{sharedruntime.RuntimeNode22, sharedruntime.RuntimeNode24, sharedruntime.RuntimePython312, sharedruntime.RuntimePython313} {
		if state.SharedSourceAppRuntime(rt) {
			out = append(out, rt)
		}
	}
	return out
}

// selectDockerfileRunnerBase reads the build's Dockerfile and returns the
// runner base its global ARGs ask for, or the zero value when it asks for
// none. dockerfile is the Dockerfile's text ("" when unreadable).
func selectDockerfileRunnerBase(app state.App, fw Framework, dockerfile string, env func(string) string) (dockerfileRunnerBase, error) {
	if fw != FrameworkDocker || dockerfile == "" {
		return dockerfileRunnerBase{}, nil
	}
	var runtimes []string
	for _, name := range dockerfileGlobalArgs(dockerfile) {
		if !api.IsDockerfileRunnerBaseArg(name) {
			continue
		}
		rt := strings.ToLower(name[len(api.DockerfileRunnerBaseArgPrefix):])
		if name != api.DockerfileRunnerBaseArg(rt) || !slices.Contains(runnerBaseRuntimes(), rt) {
			var names []string
			for _, known := range runnerBaseRuntimes() {
				names = append(names, api.DockerfileRunnerBaseArg(known))
			}
			return dockerfileRunnerBase{}, fmt.Errorf("%w: ARG %s names no Gregale runner base; declare one of %s", errDockerfileRunnerBase, name, strings.Join(names, ", "))
		}
		if !slices.Contains(runtimes, rt) {
			runtimes = append(runtimes, rt)
		}
	}
	switch len(runtimes) {
	case 0:
		return dockerfileRunnerBase{}, nil
	case 1:
	default:
		return dockerfileRunnerBase{}, fmt.Errorf("%w: the Dockerfile declares %d Gregale runner bases; an app boots on one, so declare only one", errDockerfileRunnerBase, len(runtimes))
	}
	rt := runtimes[0]
	ref, err := imaged.ResolveDeployBaseRef(rt, env)
	if err != nil {
		return dockerfileRunnerBase{}, fmt.Errorf("resolve %s runner base: %w", rt, err)
	}
	claimed := sharedruntime.Enabled(env(SharedRuntimeEnv)) && app.Type != state.AppTypeFunction &&
		app.Manifest.ExecutionMode != api.ExecutionModeJob && state.SourceRuntimeClaimAllowed(app, rt)
	return dockerfileRunnerBase{Arg: api.DockerfileRunnerBaseArg(rt), Runtime: rt, Ref: ref, Claimed: claimed}, nil
}

// dockerfileRunnerBaseFor reads the build's Dockerfile, inline or from the
// source archive, and selects the runner base it declares.
func dockerfileRunnerBaseFor(app state.App, dep state.Deployment, fw Framework, dockerfilePath string, options *api.DockerfileBuildOptions) (dockerfileRunnerBase, error) {
	if fw != FrameworkDocker {
		return dockerfileRunnerBase{}, nil
	}
	dockerfile := options.InlineDockerfile()
	if dockerfile == "" {
		dockerfile = markers.DockerfileAtRoot(dep.SourcePath, dep.SourceRoot, dockerfilePath)
	}
	return selectDockerfileRunnerBase(app, fw, dockerfile, os.Getenv)
}

// withRunnerBaseArg returns options with the runner base argument added. The
// customer cannot set it (api.DockerfileBuildOptions.Validate refuses the
// name), so nothing is overwritten.
func withRunnerBaseArg(options *api.DockerfileBuildOptions, base dockerfileRunnerBase) *api.DockerfileBuildOptions {
	if base.Arg == "" {
		return options
	}
	out := options.Clone()
	if out == nil {
		out = &api.DockerfileBuildOptions{}
	}
	if out.Args == nil {
		out.Args = map[string]string{}
	}
	out.Args[base.Arg] = base.Ref
	return out
}

// dockerfileGlobalArgs returns the names the Dockerfile's ARG instructions
// declare before its first FROM, the only ARGs a FROM line can use. It
// follows BuildKit's line rules closely enough for that: parser directives,
// comments, line continuations (the escape directive's character, default
// backslash), case-insensitive instructions and several names on one ARG.
func dockerfileGlobalArgs(dockerfile string) []string {
	escape := byte('\\')
	lines := strings.Split(strings.ReplaceAll(dockerfile, "\r\n", "\n"), "\n")
	directives := true
	var names []string
	var logical strings.Builder
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if directives {
			if key, value, ok := parserDirective(trimmed); ok {
				if key == "escape" && (value == "`" || value == "\\") {
					escape = value[0]
				}
				continue
			}
			directives = false
		}
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if logical.Len() == 0 && trimmed == "" {
			continue
		}
		if strings.HasSuffix(trimmed, string(escape)) {
			logical.WriteString(strings.TrimSuffix(trimmed, string(escape)))
			logical.WriteByte(' ')
			continue
		}
		logical.WriteString(trimmed)
		instruction := logical.String()
		logical.Reset()
		fields := strings.Fields(instruction)
		if len(fields) == 0 {
			continue
		}
		switch strings.ToUpper(fields[0]) {
		case "FROM":
			return names
		case "ARG":
			for _, field := range fields[1:] {
				name, _, _ := strings.Cut(field, "=")
				if name != "" {
					names = append(names, name)
				}
			}
		}
	}
	return names
}

// parserDirective parses a "# key=value" line at the top of a Dockerfile.
func parserDirective(line string) (string, string, bool) {
	rest, ok := strings.CutPrefix(line, "#")
	if !ok {
		return "", "", false
	}
	key, value, ok := strings.Cut(rest, "=")
	key = strings.ToLower(strings.TrimSpace(key))
	if !ok || key == "" || strings.ContainsAny(key, " \t") {
		return "", "", false
	}
	return key, strings.TrimSpace(value), true
}
