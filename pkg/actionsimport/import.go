// Package actionsimport turns one job of a GitHub Actions workflow into a
// sandbox job definition and its trigger. What it cannot convert becomes a
// note: it never drops anything in silence.
package actionsimport

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// defaultBranch stands for the default branch, which the workflow file does
// not name.
const defaultBranch = "main"

// Result is a converted job. Notes lists, in the workflow's order, what the
// job no longer does or needs a person to check.
type Result struct {
	Job     string                      `json:"job"`
	Spec    api.CreateSandboxJobRequest `json:"definition"`
	Trigger *api.SandboxJobTrigger      `json:"trigger,omitempty"`
	// NeedsTrigger says that steps use matrix variables, which only a trigger
	// sets.
	NeedsTrigger bool     `json:"needs_trigger,omitempty"`
	Notes        []string `json:"notes"`
}

func (r *Result) note(format string, args ...any) {
	r.Notes = append(r.Notes, fmt.Sprintf(format, args...))
}

type workflow struct {
	On          yaml.Node         `yaml:"on"`
	Env         map[string]scalar `yaml:"env"`
	Defaults    defaults          `yaml:"defaults"`
	Concurrency yaml.Node         `yaml:"concurrency"`
	Jobs        yaml.Node         `yaml:"jobs"`
}

type defaults struct {
	Run struct {
		Shell            string `yaml:"shell"`
		WorkingDirectory string `yaml:"working-directory"`
	} `yaml:"run"`
}

type job struct {
	Uses            string            `yaml:"uses"`
	If              scalar            `yaml:"if"`
	Needs           stringList        `yaml:"needs"`
	RunsOn          yaml.Node         `yaml:"runs-on"`
	Env             map[string]scalar `yaml:"env"`
	Defaults        defaults          `yaml:"defaults"`
	TimeoutMinutes  scalar            `yaml:"timeout-minutes"`
	ContinueOnError scalar            `yaml:"continue-on-error"`
	Concurrency     yaml.Node         `yaml:"concurrency"`
	Strategy        struct {
		Matrix yaml.Node `yaml:"matrix"`
	} `yaml:"strategy"`
	Environment yaml.Node `yaml:"environment"`
	Services    yaml.Node `yaml:"services"`
	Container   yaml.Node `yaml:"container"`
	Steps       []step    `yaml:"steps"`
}

type step struct {
	ID               string            `yaml:"id"`
	Name             string            `yaml:"name"`
	If               scalar            `yaml:"if"`
	Uses             string            `yaml:"uses"`
	Run              string            `yaml:"run"`
	With             map[string]scalar `yaml:"with"`
	Env              map[string]scalar `yaml:"env"`
	Shell            string            `yaml:"shell"`
	WorkingDirectory string            `yaml:"working-directory"`
	ContinueOnError  scalar            `yaml:"continue-on-error"`
	TimeoutMinutes   scalar            `yaml:"timeout-minutes"`
}

// scalar keeps a value as the file spells it: 3.10 must not become 3.1.
type scalar string

func (s *scalar) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: want a single value", node.Line)
	}
	if node.Tag != "!!null" {
		*s = scalar(node.Value)
	}
	return nil
}

// stringList reads one value or a list of them.
type stringList []string

func (l *stringList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		if node.Tag != "!!null" {
			*l = stringList{node.Value}
		}
		return nil
	}
	return node.Decode((*[]string)(l))
}

// Convert reads the workflow in raw and converts the named job, or its only
// job when name is empty. Steps that use a secret are left out, unless secrets
// says as PROJECT/ENVIRONMENT where the job finds them.
func Convert(raw []byte, name, secrets string) (Result, error) {
	var w workflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		return Result{}, fmt.Errorf("read the workflow: %w", err)
	}
	name, node, err := pickJob(w.Jobs, name)
	if err != nil {
		return Result{}, err
	}
	c, matrix, err := convertJob(raw, &w, name, node, secrets, nil)
	if err != nil {
		return Result{}, err
	}
	c.convertTrigger(&w.On, matrix)
	return c.Result, nil
}

// convertJob converts all of a job except what starts it, and returns its
// matrix. A stage is the job's place in a pipeline, or nil.
func convertJob(raw []byte, w *workflow, name string, node *yaml.Node, secrets string, in *stage) (*converter, api.SandboxJobMatrix, error) {
	var j job
	if err := node.Decode(&j); err != nil {
		return nil, nil, fmt.Errorf("read job %s: %w", name, err)
	}
	if j.Uses != "" {
		return nil, nil, fmt.Errorf("job %s calls the workflow %s: import that file instead", name, j.Uses)
	}
	c := &converter{Result: Result{Job: name, Notes: []string{}}, defaults: j.Defaults, jobCondition: fixed(true), stage: in}
	if c.defaults.Run.Shell == "" {
		c.defaults.Run.Shell = w.Defaults.Run.Shell
	}
	if c.defaults.Run.WorkingDirectory == "" {
		c.defaults.Run.WorkingDirectory = w.Defaults.Run.WorkingDirectory
	}
	if err := c.readSecrets(raw, secrets); err != nil {
		return nil, nil, err
	}
	matrix := c.convertMatrix(&j.Strategy.Matrix)
	if err := c.convertRunner(&j); err != nil {
		return nil, nil, err
	}
	if !w.Concurrency.IsZero() || !j.Concurrency.IsZero() {
		c.note("concurrency is not converted. To run one job at a time, set \"concurrency\" in the file")
	}
	c.addEnv("the workflow's env", w.Env)
	c.addEnv("the job's env", j.Env)
	if err := c.convertJobCondition(string(j.If)); err != nil {
		return nil, nil, err
	}
	c.readSteps(j.Steps)
	for i, s := range j.Steps {
		c.convertStep(i, s)
	}
	running := 0 // Steps that do something without a failure before them.
	for _, s := range c.Spec.Steps {
		if s.If != api.SandboxJobIfFailure {
			running++
		}
	}
	if running == c.standIns {
		return nil, nil, fmt.Errorf("job %s has no step that a sandbox can run:\n- %s", name, strings.Join(c.Notes, "\n- "))
	}
	if n := len(c.Spec.Steps); n > api.SandboxJobStepsMax {
		return nil, nil, fmt.Errorf("job %s has %d steps, and a sandbox job holds %d. Join some steps, or split the job, and import it again", name, n, api.SandboxJobStepsMax)
	}
	if len(j.Needs) > 0 && slices.ContainsFunc(c.Spec.Steps, func(s api.SandboxJobStep) bool { return namesEvent(s.Command[len(s.Command)-1]) }) {
		c.note("Steps use the event or the branch. As a stage of a pipeline they have these only when GitHub or a schedule starts it, and not with reuse")
	}
	if err := c.addSecrets(); err != nil {
		return nil, nil, err
	}
	return c, matrix, nil
}

func pickJob(jobs yaml.Node, name string) (string, *yaml.Node, error) {
	if jobs.Kind != yaml.MappingNode || len(jobs.Content) == 0 {
		return "", nil, fmt.Errorf("the file has no jobs: give a GitHub Actions workflow")
	}
	var names []string
	for i := 0; i < len(jobs.Content); i += 2 {
		id := jobs.Content[i].Value
		if id == name || name == "" && len(jobs.Content) == 2 {
			return id, jobs.Content[i+1], nil
		}
		names = append(names, id)
	}
	if name == "" {
		return "", nil, fmt.Errorf("the workflow has %d jobs, and each becomes its own saved job. Choose one with --job, or import all with --all: %s", len(names), strings.Join(names, ", "))
	}
	return "", nil, fmt.Errorf("the workflow has no job %q. Its jobs: %s", name, strings.Join(names, ", "))
}

type converter struct {
	Result
	defaults defaults
	// env holds the workflow's and the job's variables. A name is there once.
	env []variable
	// lost says why a variable of the workflow or the job has no value.
	lost map[string]error
	// matrix maps a GitHub matrix key to the job's environment variable.
	matrix map[string]string
	names  map[string]bool
	// secrets has the names of the workflow's secrets, and secretsFrom the
	// project and environment that hold them.
	secrets     map[string]bool
	secretsFrom string
	// pullRequests names what has a condition on that event.
	pullRequests []string

	// jobCondition joins ownCondition, the job's, with those of the jobs before.
	jobCondition, ownCondition test
	// matrixTypes has the YAML types of each matrix key's values.
	matrixTypes map[string]map[string]bool
	// matrixValues has the values themselves.
	matrixValues map[string][]string
	// own holds the variables of the step whose script is being converted, and
	// stepOwn their values while its condition is.
	own     map[string]scalar
	stepOwn []variable
	// wanted has the steps whose outputs others read, and outputs those that
	// are converted. refused says why an upload-artifact step is not.
	wanted, outputs map[string]bool
	refused         map[int]error
	// envFile and pathFile say that an earlier step writes GITHUB_ENV or
	// GITHUB_PATH.
	envFile, pathFile bool
	// stage is set for a job of a workflow that is converted as a whole.
	stage *stage
	// standIns counts the steps that only say what was not converted.
	standIns int
	// loose has the variables that only such a file can set.
	loose map[string]bool
}

type variable struct{ name, value string }

func (c *converter) convertRunner(j *job) error {
	runner := j.RunsOn.Value
	if j.RunsOn.Kind == yaml.SequenceNode || j.RunsOn.Kind == yaml.MappingNode {
		c.note("runs-on asks for a runner with labels. A sandbox is a plain Linux machine")
	}
	lower := strings.ToLower(runner)
	if strings.HasPrefix(lower, "windows") || strings.HasPrefix(lower, "macos") {
		return fmt.Errorf("job %s runs on %s, and sandboxes run only Linux", c.Job, runner)
	}
	if len(j.Needs) > 0 && c.stage == nil {
		c.note("The job needs %s first. A saved job runs on its own. To keep the order, import the whole workflow with --all", strings.Join(j.Needs, ", "))
	}
	if !j.Environment.IsZero() {
		c.note("The job's GitHub environment is not converted. Its approvals, wait time and branch rules do not apply to the saved job, which starts without them")
	}
	if !j.Services.IsZero() {
		c.note("Service containers are not converted. Set \"docker\": true in the file and start them in a step")
	}
	if !j.Container.IsZero() {
		c.note("The job's container is not converted. Build a sandbox template from the image and set \"template\" in the file")
	}
	c.Spec.TimeoutSeconds = c.timeout("The job", j.TimeoutMinutes)
	if j.ContinueOnError != "" && j.ContinueOnError != "false" {
		c.note("The job's continue-on-error is not converted, so its failure fails the Check")
	}
	return nil
}

// convertJobCondition makes the job's condition a part of each step's.
func (c *converter) convertJobCondition(text string) error {
	status, condition, err := c.condition(text)
	if c.stage != nil && (err != nil || status == api.SandboxJobIfFailure) {
		if err == nil {
			err = fmt.Errorf("it runs only after a failure, and a pipeline ends there")
		}
		return err // A deploy must not start because its condition is lost.
	}
	if c.stage != nil && status == api.SandboxJobIfAlways {
		c.note("The job runs also after a failure in GitHub Actions. A pipeline ends at the first failure, and this stage then does not run")
	}
	if err != nil {
		c.note("The job's condition is not converted, so the job always runs: %v", err)
		condition = fixed(true)
	}
	if status == api.SandboxJobIfFailure {
		c.note("The job runs only after a failure in GitHub Actions. The saved job always runs")
	}
	c.ownCondition = condition
	if c.stage != nil && status != api.SandboxJobIfAlways {
		// GitHub skips a job when it skipped one that the job needs.
		condition = and(c.stage.needs, condition)
	}
	if condition.known && !condition.value {
		return fmt.Errorf("job %s never runs in a sandbox: its condition is false there", c.Job)
	}
	c.jobCondition = condition
	if pullRequestCondition.MatchString(text) {
		c.pullRequests = append(c.pullRequests, "the job")
	}
	return nil
}

// convertMatrix records the variables that the steps may use.
func (c *converter) convertMatrix(node *yaml.Node) api.SandboxJobMatrix {
	c.matrix, c.matrixTypes, c.matrixValues = map[string]string{}, map[string]map[string]bool{}, map[string][]string{}
	if node.IsZero() {
		return nil
	}
	if node.Kind != yaml.MappingNode {
		c.note("The matrix is computed when the workflow runs, so it is not converted. Set the values with --matrix")
		return nil
	}
	out, keys := api.SandboxJobMatrix{}, map[string]string{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if key == "include" || key == "exclude" {
			c.note("matrix.%s is not converted: every combination of the other values runs", key)
			continue
		}
		var values []scalar
		if node.Content[i+1].Decode(&values) != nil {
			c.note("matrix.%s is not a list of plain values, so it is not converted", key)
			continue
		}
		if key == "os" || key == "runner" || key == "platform" {
			c.note("matrix.%s is not converted: every job runs on the same Linux sandbox", key)
			continue
		}
		// A bare PATH or HOME would break the shell, and env may have the key's name.
		name := "MATRIX_" + variableName(key)
		if _, taken := out[name]; taken {
			c.note("matrix.%s is not converted: another key has the same variable name %s", key, name)
			continue
		}
		for _, value := range values {
			out[name] = append(out[name], string(value))
		}
		c.matrixTypes[key] = valueTypes(node.Content[i+1])
		c.matrixValues[key] = out[name]
		keys[key] = name
	}
	if len(out) == 0 {
		return nil
	}
	if prob := out.Validate(); prob != nil {
		c.note("The matrix is not converted: %s", prob.Detail)
		return nil
	}
	c.matrix = keys
	return out
}

func valueTypes(list *yaml.Node) map[string]bool {
	if list.Kind == yaml.AliasNode {
		list = list.Alias
	}
	types := map[string]bool{}
	for _, value := range list.Content {
		if value.Kind == yaml.AliasNode {
			value = value.Alias
		}
		types[value.Tag] = true
	}
	return types
}

func variableName(key string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			return r
		}
		return '_'
	}, key)
}

func (c *converter) addEnv(where string, env map[string]scalar) {
	for _, name := range sortedKeys(env) {
		value, err := c.quote(string(env[name]))
		if err == nil && !validVariable(name) {
			err = fmt.Errorf("it is not a valid variable name")
		}
		if err == nil {
			err = c.clash(name, value)
		}
		// The job's variable replaces the workflow's, also when it has no value.
		c.env = slices.DeleteFunc(c.env, func(v variable) bool { return v.name == name })
		delete(c.lost, name)
		if err != nil {
			c.note("%s in %s is left out, and so are the steps that name it: %v", name, where, err)
			c.lose(name, err)
			continue
		}
		c.env = append(c.env, variable{name, value})
	}
}

// clash refuses a variable that would replace a matrix value or a secret.
func (c *converter) clash(name, value string) error {
	for _, taken := range c.matrix {
		if name == taken && value != `"${`+name+`}"` {
			return fmt.Errorf("the matrix uses the name %s", name)
		}
	}
	if secret, ok := strings.CutPrefix(name, secretPrefix); ok && c.secrets[secret] && value != `"${`+name+`}"` {
		return fmt.Errorf("the secret %s uses the name %s", secret, name)
	}
	return nil
}

func sortedKeys(env map[string]scalar) []string {
	keys := make([]string, 0, len(env))
	for name := range env {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	return keys
}
