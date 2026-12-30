package actionsimport

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// githubVariables maps the expressions whose value a job has in a variable. The
// platform sets GITHUB_*, and the script itself sets RUNNER_TEMP.
var githubVariables = map[string]string{
	"github.sha":              "GITHUB_SHA",
	"github.ref":              "GITHUB_REF",
	"github.ref_name":         "GITHUB_REF_NAME",
	"github.base_ref":         "GITHUB_BASE_REF",
	"github.event_name":       "GITHUB_EVENT_NAME",
	"github.repository":       "GITHUB_REPOSITORY",
	"github.repository_owner": "GITHUB_REPOSITORY_OWNER",
	"github.server_url":       "GITHUB_SERVER_URL",
	"github.workspace":        "GITHUB_WORKSPACE",
	"runner.temp":             "RUNNER_TEMP",
}

// runnerVariables are those the script sets when a step names them.
var runnerVariables = []string{"RUNNER_TEMP", "RUNNER_OS", "RUNNER_ARCH", "GITHUB_ENV", "GITHUB_PATH", "GITHUB_OUTPUT", "GITHUB_STEP_SUMMARY"}

func isSet(name string) bool {
	return slices.Contains(runnerVariables, name) || slices.Contains(slices.Collect(maps.Values(githubVariables)), name)
}

// namesEvent says whether a script needs the event or the branch.
func namesEvent(script string) bool {
	return regexp.MustCompile(`GITHUB_(EVENT_NAME|REF|REF_NAME):\?`).MatchString(script)
}

func names(script, name string) bool {
	return regexp.MustCompile(`\b` + name + `\b`).MatchString(script)
}

// loadFunction reads a file of NAME=value and NAME<<END entries, as GitHub's
// runner does, into variables that start with $2.
const loadFunction = `load() {
  [ -f "$1" ] || return 0
  while IFS= read -r _l || [ -n "$_l" ]; do
    _n=${_l%%[=<]*}
    case $_l in
    "$_n<<"*)
      _e=${_l#*<<} _v= _s=
      while IFS= read -r _l && [ "$_l" != "$_e" ]; do _v=$_v$_s$_l _s='
'; done ;;
    "$_n="*) _v=${_l#*=} ;;
    *) continue ;;
    esac
    [ -z "$2" ] || _n=$2$(printf %s "$_n" | tr - _)
    case $_n in
    '' | [0-9]* | *[!A-Za-z0-9_]* | UID | EUID | PPID | SHELLOPTS | BASHOPTS) continue ;;
    esac
    export "$_n=$_v"
  done <"$1"
}
`

const pathLoader = `if [ -f "$RUNNER_TEMP/path" ]; then
  while IFS= read -r _l || [ -n "$_l" ]; do PATH=$_l:$PATH; done <"$RUNNER_TEMP/path"
fi
`

const lowerFunction = `lower() { printf %s "$1" | tr A-Z a-z; }` + "\n"

var outputReference = regexp.MustCompile(`steps\.([A-Za-z_][A-Za-z0-9_-]*)\.outputs\.([A-Za-z_][A-Za-z0-9_-]*)`)

// outputVariable is the variable that holds another step's output.
func outputVariable(id, name string) string {
	return "STEP_" + strings.ReplaceAll(id+"_"+name, "-", "_")
}

func (s step) text() string {
	parts := []string{string(s.If), s.Run, s.WorkingDirectory}
	for _, name := range sortedKeys(s.Env) {
		parts = append(parts, string(s.Env[name]))
	}
	for _, name := range sortedKeys(s.With) {
		parts = append(parts, string(s.With[name]))
	}
	return strings.Join(parts, "\n")
}

// readSteps notes what a step must know about the steps after it: whose
// outputs they read, and which directories the job saves.
func (c *converter) readSteps(steps []step) {
	c.wanted, c.refused = map[string]bool{}, map[int]error{}
	for i, s := range steps {
		for _, m := range outputReference.FindAllStringSubmatch(s.text(), -1) {
			c.wanted[m[1]] = true
		}
		if action, _, _ := strings.Cut(s.Uses, "@"); action == "actions/upload-artifact" {
			// Before the scripts, which make these directories when they skip.
			c.refused[i] = c.convertArtifact(s)
		}
	}
}

// scriptParts are the pieces of a step's script, in the order they run.
type scriptParts struct {
	step      step
	index     int
	env       []variable // of the workflow and the job
	own       []variable
	condition test
	body      string // from the change of directory on
}

func exports(env []variable) string {
	var out strings.Builder
	for _, v := range env {
		fmt.Fprintf(&out, "export %s=%s\n", v.name, v.value)
	}
	return out.String()
}

func (c *converter) assemble(p scriptParts) string {
	env, own := exports(p.env), exports(p.own)
	all := env + p.condition.shell + own + "\n" + p.body
	// Reading an output that no step wrote gives an empty text on GitHub.
	outputs, empty := map[string]bool{}, map[string]bool{}
	for id := range c.outputs {
		prefix := outputVariable(id, "")
		for _, m := range regexp.MustCompile(`\$\{(`+prefix+`[A-Za-z0-9_]*)\}`).FindAllStringSubmatch(all, -1) {
			outputs[id], empty[m[1]] = true, true
		}
	}

	// GitHub sets CI, and tools such as test runners watch files without it.
	var out strings.Builder
	out.WriteString("export CI=true\n")
	out.WriteString(c.runnerSetup(p, all, len(outputs) > 0))
	if names(all, "GITHUB_BASE_REF") {
		out.WriteString("export GITHUB_BASE_REF=\"${GITHUB_BASE_REF-}\"\n")
	}
	early := c.guards(p, p.condition.shell)
	out.WriteString(early)
	out.WriteString(env)
	for _, name := range slices.Sorted(maps.Keys(empty)) {
		out.WriteString(name + "=\n")
	}
	out.WriteString(c.loads(outputs))
	if !p.condition.known {
		out.WriteString(c.skip(p.condition))
	}
	// Only now, because a step that is skipped needs none of its values.
	for _, line := range strings.SplitAfter(c.guards(p, c.sources(p, own+p.body)), "\n") {
		if !strings.Contains(early, line) {
			out.WriteString(line)
		}
	}
	out.WriteString(own)
	out.WriteString(p.body)
	return strings.TrimRight(out.String(), "\n")
}

// sources adds to a script the values of the job's variables that it names.
// The matrix values and secrets always count, because a program can read a
// variable that the script does not name.
func (c *converter) sources(p scriptParts, script string) string {
	text := script
	for _, v := range p.env {
		if names(script, v.name) || strings.Contains(v.value, "${MATRIX_") || strings.Contains(v.value, "${"+secretPrefix) {
			text += "\n" + v.value
		}
	}
	return text
}

// loads reads what earlier steps wrote.
func (c *converter) loads(outputs map[string]bool) string {
	var out strings.Builder
	if c.envFile || len(outputs) > 0 {
		out.WriteString(loadFunction)
	}
	if c.envFile {
		out.WriteString("load \"$RUNNER_TEMP/env\" ''\n")
		for _, name := range slices.Sorted(maps.Keys(c.loose)) {
			fmt.Fprintf(&out, ": \"${%s=}\"\n", name)
		}
	}
	c.loose = nil
	for _, id := range slices.Sorted(maps.Keys(outputs)) {
		fmt.Fprintf(&out, "load \"$RUNNER_TEMP/output-%s\" %s\n", id, outputVariable(id, ""))
	}
	if c.pathFile {
		out.WriteString(pathLoader)
	}
	return out.String()
}

// skip ends the step when its condition is false.
func (c *converter) skip(condition test) string {
	var out strings.Builder
	if strings.Contains(condition.shell, "$(lower ") {
		out.WriteString(lowerFunction)
	}
	out.WriteString("if ! { " + condition.shell + "; }; then\n")
	if len(c.Spec.Artifacts) > 0 {
		// The job fails when a directory it saves is not there.
		out.WriteString("  mkdir -p --")
		for _, dir := range c.Spec.Artifacts {
			out.WriteString(" " + singleQuote(dir))
		}
		out.WriteString("\n")
	}
	out.WriteString("  echo 'Skipped: the condition of this step is false.'\n  exit 0\nfi\n")
	return out.String()
}

// runnerSetup sets the variables and files of GitHub's runner that the step or
// a later one needs.
func (c *converter) runnerSetup(p scriptParts, all string, readsOutputs bool) string {
	var out strings.Builder
	for _, v := range [][2]string{{"RUNNER_OS", "Linux"}, {"RUNNER_ARCH", "X64"}} {
		if names(all, v[0]) {
			fmt.Fprintf(&out, "export %s=%s\n", v[0], v[1])
		}
	}
	output := fmt.Sprintf("output-%d", p.index+1)
	if p.step.ID != "" {
		output = "output-" + p.step.ID
	}
	var files strings.Builder
	for _, v := range [][2]string{{"GITHUB_ENV", "env"}, {"GITHUB_PATH", "path"}, {"GITHUB_OUTPUT", output}, {"GITHUB_STEP_SUMMARY", "summary"}} {
		if names(all, v[0]) || v[0] == "GITHUB_OUTPUT" && c.wanted[p.step.ID] {
			// GitHub's own library refuses to write to a file that is not there.
			fmt.Fprintf(&files, "export %s=\"$RUNNER_TEMP/%s\"\n: >>\"$%s\"\n", v[0], v[1], v[0])
		}
	}
	if files.Len() > 0 || readsOutputs || c.envFile || c.pathFile || names(all, "RUNNER_TEMP") {
		out.WriteString("export RUNNER_TEMP=/tmp/runner\nmkdir -p \"$RUNNER_TEMP\"\n")
	}
	return out.String() + files.String()
}

// guards stop a step whose variables have no value: a command must not go on
// with empty ones. Only a trigger sets the matrix, and a run by hand does not
// always know its branch.
func (c *converter) guards(p scriptParts, all string) string {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Values(c.matrix)) {
		if strings.Contains(all, "${"+name+"}") {
			fmt.Fprintf(&out, ": \"${%s:?only a trigger sets the matrix values}\"\n", name)
			c.NeedsTrigger = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.secrets)) {
		if strings.Contains(all, "${"+secretPrefix+name+"}") {
			fmt.Fprintf(&out, ": \"${%s:?the job has no such secret}\"\n", secretPrefix+name)
		}
	}
	for _, name := range slices.Sorted(maps.Values(githubVariables)) {
		// GitHub leaves GITHUB_BASE_REF empty too, except on pull requests.
		// ${NAME:-x} and its like say what to do without a value.
		if name == "GITHUB_BASE_REF" || name == "RUNNER_TEMP" || !regexp.MustCompile(`\$(`+name+`\b|\{#?`+name+`([}#%/^,@]|:[0-9 (]))`).MatchString(all) ||
			slices.ContainsFunc(slices.Concat(p.env, p.own), func(v variable) bool { return v.name == name }) {
			continue
		}
		hint := "a sandbox job from a GitHub commit has it"
		if strings.HasPrefix(name, "GITHUB_REF") {
			hint = "run the job by hand with --ref refs/heads/BRANCH"
		}
		fmt.Fprintf(&out, ": \"${%s:?%s}\"\n", name, hint)
	}
	return out.String()
}

var publishedName = regexp.MustCompile(`(?:echo|printf)\s+(?:-\w+\s+)?["']?([A-Za-z_][A-Za-z0-9_]*)(?:=|<<)`)

// published records what a converted step gives to the later ones.
func (c *converter) published(s step) {
	c.envFile = c.envFile || names(s.Run, "GITHUB_ENV")
	c.pathFile = c.pathFile || names(s.Run, "GITHUB_PATH")
	// The old command only prints to the log, so nobody can read the output.
	if s.ID != "" && !strings.Contains(s.Run, "::set-output") {
		if c.outputs == nil {
			c.outputs = map[string]bool{}
		}
		c.outputs[s.ID] = true
	}
}

// unpublished marks the variables that a step which is left out would have set.
func (c *converter) unpublished(label string, s step) {
	if !names(s.Run, "GITHUB_ENV") {
		return
	}
	for line := range strings.Lines(s.Run) {
		if names(line, "GITHUB_OUTPUT") {
			continue
		}
		for _, m := range publishedName.FindAllStringSubmatch(line, -1) {
			c.lose(m[1], fmt.Errorf("%s sets it and is left out", label))
		}
	}
}

func (c *converter) lose(name string, err error) {
	if c.lost == nil {
		c.lost = map[string]error{}
	}
	c.lost[name] = err
}
