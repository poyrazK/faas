package actionsimport

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// builtInNodeMajor is the Node.js of the default sandbox image
// (images/agent-base.Dockerfile).
const builtInNodeMajor = "22"

func (c *converter) convertStep(i int, s step) {
	label := stepLabel(i, s)
	if s.Uses != "" {
		c.convertAction(label, s)
		return
	}
	if strings.TrimSpace(s.Run) == "" {
		return
	}
	run, err := c.runStep(s)
	if err != nil {
		c.note("%s is left out: %v", label, err)
		return
	}
	run.Name = c.stepName(i, s)
	if s.TimeoutMinutes != "" {
		if run.TimeoutSeconds = seconds(s.TimeoutMinutes); run.TimeoutSeconds == 0 {
			c.note("%s: timeout-minutes %q is not converted", label, s.TimeoutMinutes)
		}
	}
	if s.ContinueOnError != "" && s.ContinueOnError != "false" {
		c.note("%s: continue-on-error is not converted, so its failure now fails the job", label)
	}
	c.checkScript(label, s.Run)
	c.Spec.Steps = append(c.Spec.Steps, run)
}

func (c *converter) runStep(s step) (api.SandboxJobStep, error) {
	var out api.SandboxJobStep
	condition, err := stepCondition(string(s.If))
	if err != nil {
		return out, err
	}
	out.If = condition
	shell := s.Shell
	if shell == "" {
		shell = c.defaults.Run.Shell
	}
	dir := s.WorkingDirectory
	if dir == "" {
		dir = c.defaults.Run.WorkingDirectory
	}
	python := shell == "python"
	command := []string{"bash", "-e", "-c"}
	switch shell {
	case "":
	case "bash":
		command = []string{"bash", "-eo", "pipefail", "-c"}
	case "sh":
		command = []string{"sh", "-e", "-c"}
	case "python":
	default:
		return out, fmt.Errorf("it uses the shell %q", shell)
	}
	var script strings.Builder
	// GitHub sets CI, and tools such as test runners watch files without it.
	script.WriteString("export CI=true\n")
	env, err := c.stepEnv(s)
	if err != nil {
		return out, err
	}
	for _, v := range env {
		fmt.Fprintf(&script, "export %s=%s\n", v.name, v.value)
	}
	if dir != "" {
		quoted, err := c.quote(dir)
		if err != nil {
			return out, err
		}
		fmt.Fprintf(&script, "cd %s\n", quoted)
	}
	if python {
		if strings.Contains(s.Run, "${{") {
			return out, fmt.Errorf("its Python code uses a GitHub expression")
		}
		fmt.Fprintf(&script, "exec python3 -c %s", singleQuote(s.Run))
	} else {
		body, err := c.script(s.Run)
		if err != nil {
			return out, err
		}
		script.WriteString(body)
	}
	text := strings.TrimRight(script.String(), "\n")
	if len(text) > api.SandboxMCPCommandArgMaxBytes {
		return out, fmt.Errorf("its script has %d bytes, and a step holds %d. Move it to a file in the repository and run that file", len(text), api.SandboxMCPCommandArgMaxBytes)
	}
	out.Command = append(command, text)
	return out, nil
}

// stepEnv returns the variables in scope, the step's own last.
func (c *converter) stepEnv(s step) ([]variable, error) {
	env := slices.DeleteFunc(slices.Clone(c.env), func(v variable) bool {
		_, own := s.Env[v.name]
		return own
	})
	for _, name := range sortedKeys(s.Env) {
		if !validVariable(name) {
			return nil, fmt.Errorf("%q is not a valid variable name", name)
		}
		value, err := c.quote(string(s.Env[name]))
		if err != nil {
			return nil, fmt.Errorf("its variable %s: %w", name, err)
		}
		env = append(env, variable{name, value})
	}
	return env, nil
}

var variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validVariable(name string) bool { return variablePattern.MatchString(name) }

func stepCondition(condition string) (string, error) {
	condition = strings.TrimSpace(condition)
	if inner, ok := strings.CutPrefix(condition, "${{"); ok {
		condition = strings.TrimSpace(strings.TrimSuffix(inner, "}}"))
	}
	switch strings.ReplaceAll(condition, " ", "") {
	case "", "success()", "true":
		return "", nil
	case "always()", "!cancelled()":
		return api.SandboxJobIfAlways, nil
	case "failure()":
		return api.SandboxJobIfFailure, nil
	}
	return "", fmt.Errorf("its condition %q is not supported", condition)
}

var githubFiles = regexp.MustCompile(`GITHUB_[A-Z_]+|RUNNER_[A-Z_]+`)

// checkScript names what a script expects of a GitHub runner.
func (c *converter) checkScript(label, script string) {
	var seen []string
	for _, name := range githubFiles.FindAllString(script, -1) {
		if !slices.Contains(seen, name) {
			seen = append(seen, name)
		}
	}
	if len(seen) > 0 {
		c.note("%s uses %s, which a sandbox does not set", label, strings.Join(seen, ", "))
	}
	if regexp.MustCompile(`\bapt(-get)?\b`).MatchString(script) {
		c.note("%s uses apt. The default sandbox is Alpine Linux: use \"sudo apk add\", or a template built from Ubuntu", label)
	}
}

func (c *converter) convertAction(label string, s step) {
	action, _, _ := strings.Cut(s.Uses, "@")
	switch action {
	case "actions/checkout":
		for _, name := range sortedKeys(s.With) {
			switch name {
			case "fetch-depth", "persist-credentials", "clean", "show-progress":
			default:
				c.note("%s: %s is not converted. The sandbox starts with the tested commit", label, name)
			}
		}
	case "actions/setup-node":
		c.setupNode(label, s)
	case "actions/setup-python":
		c.note("%s is left out. The default sandbox has the Python 3 of Alpine Linux. For another version, use a template", label)
	case "actions/cache":
		if err := c.convertCache(s); err != nil {
			c.note("%s is left out, so the job runs without this cache: %v", label, err)
		}
	case "actions/upload-artifact":
		if err := c.convertArtifact(s); err != nil {
			c.note("%s is left out: %v", label, err)
		}
	default:
		if strings.HasPrefix(path.Base(action), "setup-") {
			c.note("%s is left out. If the default sandbox lacks the tool, install it in a step or use a template", label)
			return
		}
		c.note("%s is left out: a sandbox does not run GitHub actions. Replace it with a command", label)
	}
}

func (c *converter) setupNode(label string, s step) {
	version := strings.TrimPrefix(string(s.With["node-version"]), "v")
	major, _, _ := strings.Cut(version, ".")
	if major != builtInNodeMajor {
		c.note("%s is left out. The default sandbox has Node.js %s. For another version, use a template", label, builtInNodeMajor)
	}
	if s.With["cache"] != "" {
		c.note("%s: its %s cache is not converted. To cache dependencies, add \"cache\" with directories inside the repository", label, s.With["cache"])
	}
}

func (c *converter) convertCache(s step) error {
	key, err := c.cacheKey(string(s.With["key"]))
	if err != nil {
		return err
	}
	cache := api.SandboxJobCache{Key: key}
	for _, dir := range lines(string(s.With["path"])) {
		cache.Paths = append(cache.Paths, path.Clean(dir))
	}
	return c.accept(func(spec *api.CreateSandboxJobRequest) { spec.Cache = append(spec.Cache, cache) })
}

func (c *converter) convertArtifact(s step) error {
	dirs := lines(string(s.With["path"]))
	for i, dir := range dirs {
		if strings.ContainsAny(dir, "*?[]!") || path.Ext(dir) != "" {
			return fmt.Errorf("a sandbox saves whole directories, not %s", dir)
		}
		dirs[i] = path.Clean(dir)
	}
	return c.accept(func(spec *api.CreateSandboxJobRequest) { spec.Artifacts = append(spec.Artifacts, dirs...) })
}

// accept applies a change only if a definition may have it. Its own command
// stands in for the steps, which may not be there yet.
func (c *converter) accept(change func(*api.CreateSandboxJobRequest)) error {
	probe := api.CreateSandboxJobRequest{Command: []string{"true"}, Cache: slices.Clone(c.Spec.Cache), Artifacts: slices.Clone(c.Spec.Artifacts)}
	change(&probe)
	if prob := probe.ValidateCommand(); prob != nil {
		return fmt.Errorf("%s", prob.Detail)
	}
	c.Spec.Cache, c.Spec.Artifacts = probe.Cache, probe.Artifacts
	return nil
}

func lines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func seconds(minutes scalar) int {
	n, err := strconv.Atoi(string(minutes))
	if err != nil || n < 1 || n > 24*60 {
		return 0
	}
	return n * 60
}

func stepLabel(i int, s step) string {
	switch {
	case s.Name != "":
		return fmt.Sprintf("Step %q", s.Name)
	case s.Uses != "":
		return fmt.Sprintf("Step %d (%s)", i+1, s.Uses)
	}
	return fmt.Sprintf("Step %d", i+1)
}

var notInName = regexp.MustCompile(`[^a-z0-9._]+`)

func (c *converter) stepName(i int, s step) string {
	name := s.Name
	if name == "" {
		name = s.ID
	}
	if name == "" && !strings.Contains(strings.TrimSpace(s.Run), "\n") && !strings.Contains(s.Run, "${{") {
		name = s.Run
	}
	name = notInName.ReplaceAllString(strings.ToLower(name), "-")
	name = strings.Trim(name[:min(len(name), 40)], "-")
	if name == "" {
		name = fmt.Sprintf("step-%d", i+1)
	}
	if c.names == nil {
		c.names = map[string]bool{}
	}
	unique := name
	for n := 2; c.names[unique]; n++ {
		unique = fmt.Sprintf("%s-%d", name, n)
	}
	c.names[unique] = true
	return unique
}
