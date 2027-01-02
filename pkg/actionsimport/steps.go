package actionsimport

import (
	"errors"
	"fmt"
	"maps"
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
		c.convertAction(i, label, s)
		return
	}
	if strings.TrimSpace(s.Run) != "" {
		c.convertRun(i, label, s)
	}
}

func (c *converter) convertRun(i int, label string, s step) {
	run, err := c.runStep(i, s)
	if err != nil && s.Uses == "" && c.stage != nil && c.stage.piped && !errors.Is(err, errNeverRuns) {
		c.standIn(i, label, s, err)
		return
	}
	if err != nil {
		c.note("%s is left out: %v", label, err)
		c.unpublished(label, s)
		return
	}
	run.Name = c.stepName(i, s)
	run.TimeoutSeconds = c.timeout(label, s.TimeoutMinutes)
	if job := c.Spec.TimeoutSeconds; job > 0 && run.TimeoutSeconds >= job {
		run.TimeoutSeconds = 0 // The job ends first.
	}
	if s.ContinueOnError != "" && s.ContinueOnError != "false" {
		c.note("%s: continue-on-error is not converted, so its failure now fails the job", label)
	}
	c.checkScript(label, s.Run)
	c.Spec.Steps = append(c.Spec.Steps, run)
	if pullRequestCondition.MatchString(string(s.If)) {
		c.pullRequests = append(c.pullRequests, label)
	}
	c.published(s)
}

var errNeverRuns = errors.New("its condition is never true in a sandbox")

// standIn puts a step that fails in the place of one that is not converted.
// A deploy must not follow half of a test, in the same job or in a later one.
func (c *converter) standIn(i int, label string, s step, err error) {
	c.note("%s is not converted: %v. A step that fails stands in its place, so that the pipeline does not go on without it. Replace it or remove it", label, err)
	c.unpublished(label, s)
	message := fmt.Sprintf("%s was not converted: %v. Replace this step or remove it", label, err)
	c.Spec.Steps = append(c.Spec.Steps, api.SandboxJobStep{Name: c.stepName(i, s),
		Command: []string{"sh", "-c", "echo " + singleQuote(message) + " >&2; exit 1"}})
	c.standIns++
}

func (c *converter) runStep(i int, s step) (api.SandboxJobStep, error) {
	var out api.SandboxJobStep
	own, err := c.stepEnv(s)
	if err != nil {
		return out, err
	}
	c.stepOwn = own
	status, condition, err := c.condition(string(s.If))
	c.stepOwn = nil
	if err != nil {
		return out, err
	}
	if condition = and(c.jobCondition, condition); condition.known && !condition.value {
		return out, errNeverRuns
	}
	out.If = status
	shell := s.Shell
	if shell == "" {
		shell = c.defaults.Run.Shell
	}
	if err := c.lostIn(s); err != nil {
		return out, err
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
	body, err := c.body(s, python)
	if err != nil {
		return out, err
	}
	env := c.env
	if !c.envFile { // A loaded file may use the values that the step replaces.
		env = slices.DeleteFunc(slices.Clone(env), func(v variable) bool {
			_, replaced := s.Env[v.name]
			return replaced
		})
	}
	text := c.assemble(scriptParts{step: s, index: i, env: env, own: own, condition: condition, body: body})
	if len(text) > api.SandboxMCPCommandArgMaxBytes {
		return out, fmt.Errorf("its script has %d bytes, and a step holds %d. Move it to a file in the repository and run that file", len(text), api.SandboxMCPCommandArgMaxBytes)
	}
	out.Command = append(command, text)
	return out, nil
}

// body converts a step's own script, and the change to its directory.
func (c *converter) body(s step, python bool) (string, error) {
	c.own = s.Env
	defer func() { c.own = nil }()
	dir := s.WorkingDirectory
	if dir == "" {
		dir = c.defaults.Run.WorkingDirectory
	}
	var out strings.Builder
	if dir != "" {
		quoted, err := c.quote(inRepository(dir))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "cd %s\n", quoted)
	}
	if python {
		if strings.Contains(s.Run, "${{") {
			return "", fmt.Errorf("its Python code uses a GitHub expression")
		}
		fmt.Fprintf(&out, "exec python3 -c %s", singleQuote(s.Run))
		return out.String(), nil
	}
	script, err := c.script(s.Run)
	out.WriteString(script)
	return out.String(), err
}

// lostIn refuses a step that names a variable without a value: an empty one
// can do harm.
func (c *converter) lostIn(s step) error {
	for _, name := range slices.Sorted(maps.Keys(c.lost)) {
		if _, own := s.Env[name]; !own && regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\b`).MatchString(s.Run) {
			return fmt.Errorf("it uses %s: %w", name, c.lost[name])
		}
	}
	return nil
}

// stepEnv returns the step's own variables.
func (c *converter) stepEnv(s step) ([]variable, error) {
	var env []variable
	for _, name := range sortedKeys(s.Env) {
		if !validVariable(name) {
			return nil, fmt.Errorf("%q is not a valid variable name", name)
		}
		value, err := c.quote(string(s.Env[name]))
		if err != nil {
			return nil, fmt.Errorf("its variable %s: %w", name, err)
		}
		for _, v := range env { // Exported before this one, so its old value is gone.
			if strings.Contains(value, "${"+v.name+"}") {
				return nil, fmt.Errorf("its variables %s and %s use each other", v.name, name)
			}
		}
		if err := c.clash(name, value); err != nil {
			return nil, err
		}
		env = append(env, variable{name, value})
	}
	return env, nil
}

var variablePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validVariable(name string) bool { return variablePattern.MatchString(name) }

var githubFiles = regexp.MustCompile(`GITHUB_[A-Z_]+|RUNNER_[A-Z_]+`)

// checkScript names what a script expects of a GitHub runner.
func (c *converter) checkScript(label, script string) {
	var seen []string
	for _, name := range githubFiles.FindAllString(script, -1) {
		if !isSet(name) && !slices.Contains(seen, name) {
			seen = append(seen, name)
		}
	}
	if len(seen) > 0 {
		c.note("%s uses %s, which a sandbox does not set", label, strings.Join(seen, ", "))
	}
	if strings.Contains(script, "::set-output") {
		c.note("%s uses ::set-output, which is not supported. Write to the file $GITHUB_OUTPUT", label)
	}
	if names(script, "GITHUB_STEP_SUMMARY") {
		c.note("%s writes a summary, which is not shown anywhere", label)
	}
	if regexp.MustCompile(`(?m)(^|[;&|(]\s*|\s)git\s+(log|diff|describe|rev-parse|rev-list|show|fetch|merge-base|tag|status|ls-files)\b`).MatchString(script) {
		c.note("%s uses git. The sandbox has the repository's files without its Git history", label)
	}
	if regexp.MustCompile(`\bapt(-get)?\b`).MatchString(script) {
		c.note("%s uses apt. The default sandbox is Alpine Linux: use \"sudo apk add\", or a template built from Ubuntu", label)
	}
}

func (c *converter) convertAction(i int, label string, s step) {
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
		c.setupNode(i, label, s)
	case "actions/setup-python":
		c.setupPython(i, label, s)
	case "actions/cache":
		if err := c.convertCache(s); err != nil {
			c.note("%s is left out, so the job runs without this cache: %v", label, err)
			return
		}
		if s.If != "" {
			c.note("%s: its condition %q is not converted, so every run uses the cache", label, s.If)
		}
		if s.With["restore-keys"] != "" {
			c.note("%s: restore-keys is not converted. Only an exact key restores the cache", label)
		}
	case "actions/download-artifact":
		c.note("%s is left out. A saved job starts with the files of the commit, and not with those of another job. Make them again in a step, or start the stage with \"artifact\" instead of the repository", label)
	case "actions/upload-artifact":
		if err := c.refused[i]; err != nil { // readSteps converted it.
			c.note("%s is left out: %v", label, err)
			return
		}
		if status, rest, err := c.condition(string(s.If)); s.If != "" && (err != nil || status != api.SandboxJobIfAlways || !rest.known) {
			c.note("%s: its condition %q is not converted. Every job whose steps ran saves the directory", label, s.If)
		}
	default:
		if strings.HasPrefix(path.Base(action), "setup-") {
			c.note("%s is left out. If the default sandbox lacks the tool, install it in a step or use a template", label)
			return
		}
		c.note("%s is left out: a sandbox does not run GitHub actions. Replace it with a command", label)
	}
}

func (c *converter) convertCache(s step) error {
	key, err := c.cacheKey(string(s.With["key"]))
	if err != nil {
		return err
	}
	cache := api.SandboxJobCache{Key: key}
	for _, dir := range lines(string(s.With["path"])) {
		dir, err := repositoryPath(dir)
		if err != nil {
			return err
		}
		cache.Paths = append(cache.Paths, dir)
	}
	return c.accept(func(spec *api.CreateSandboxJobRequest) { spec.Cache = append(spec.Cache, cache) })
}

func (c *converter) convertArtifact(s step) error {
	dirs, err := artifactDirs(s)
	if err != nil {
		return err
	}
	return c.accept(func(spec *api.CreateSandboxJobRequest) { spec.Artifacts = append(spec.Artifacts, dirs...) })
}

func artifactDirs(s step) ([]string, error) {
	dirs := lines(string(s.With["path"]))
	for i, dir := range dirs {
		dir, err := repositoryPath(dir)
		if err != nil {
			return nil, err
		}
		// A name such as .next is a directory, and out.txt is not.
		if strings.ContainsAny(dir, "*?[]!") || path.Ext(strings.TrimPrefix(path.Base(dir), ".")) != "" {
			return nil, fmt.Errorf("a sandbox saves whole directories, not %s", dir)
		}
		dirs[i] = dir
	}
	return dirs, nil
}

var workspacePrefix = regexp.MustCompile(`^\$\{\{\s*github\.workspace\s*\}\}(/|$)`)

// inRepository makes a path under GitHub's workspace relative: a job starts in
// the repository's directory.
func inRepository(dir string) string {
	if rest := workspacePrefix.ReplaceAllString(dir, ""); rest != "" {
		return rest
	}
	return "."
}

func repositoryPath(dir string) (string, error) {
	dir = inRepository(dir)
	if strings.Contains(dir, "${{") {
		return "", fmt.Errorf("its path %s uses an expression", dir)
	}
	return path.Clean(dir), nil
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

// timeout converts timeout-minutes to seconds, or to 0 for the plan's limit.
func (c *converter) timeout(label string, minutes scalar) int {
	if minutes == "" {
		return 0
	}
	n, err := strconv.Atoi(string(minutes))
	if err != nil || n < 1 {
		c.note("%s: timeout-minutes %q is not converted", label, minutes)
		return 0
	}
	limits := api.SandboxExecTimeoutMaxSec
	switch {
	case n > slices.Max(limits[:])/60:
		c.note("%s: timeout-minutes %d is more than any plan allows, so your plan's limit applies: %s", label, n, planTimeouts())
		return 0
	case n > slices.Min(limits[:])/60:
		c.note("%s: timeout-minutes is %d. The job does not start if your plan allows less: %s", label, n, planTimeouts())
	}
	return n * 60
}

func planTimeouts() string {
	l := api.SandboxExecTimeoutMaxSec
	return fmt.Sprintf("Free %d, Hobby %d, Pro %d, Scale %d minutes", l[0]/60, l[1]/60, l[2]/60, l[3]/60)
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
