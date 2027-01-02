package actionsimport

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// Target says where the jobs of a whole workflow go.
type Target struct {
	// Name starts the names of the definitions and the pipelines.
	Name string
	// Secrets is as for Convert.
	Secrets string
	// Repository and AppID bind the stages of a pipeline. Only a workflow
	// whose jobs need each other uses them.
	Repository, AppID string
}

// ErrNeedsApp says that a workflow becomes a pipeline, so Target must have a
// repository and an app.
var ErrNeedsApp = fmt.Errorf("its jobs need each other, so they become a pipeline, which belongs to an app and a repository")

// Workflow is a converted workflow. Notes are about all of it.
type Workflow struct {
	Jobs      []SavedJob `json:"jobs"`
	Pipelines []Pipeline `json:"pipelines"`
	Notes     []string   `json:"notes"`
}

// SavedJob is a converted job with the name of its definition.
type SavedJob struct {
	Name string `json:"name"`
	Result
}

// Pipeline runs definitions in order. Its trigger belongs to the first one.
type Pipeline struct {
	Name    string                 `json:"name"`
	Stages  []string               `json:"stages"`
	Trigger *api.SandboxJobTrigger `json:"trigger,omitempty"`
	Notes   []string               `json:"notes"`
}

// stage is what a job of a whole workflow depends on.
type stage struct {
	// needs joins the conditions of all jobs before this one in the chain, and
	// piped says that the job is a stage of a pipeline.
	needs test
	piped bool
	// matrix fixes the values of one combination. A pipeline has no matrix, so
	// each combination is a stage of its own.
	matrix map[string]string
}

func (s *stage) value(name string) (string, bool) {
	if s == nil {
		return "", false
	}
	value, ok := s.matrix[name]
	return value, ok
}

// member is a job of the workflow while it is being converted.
type member struct {
	id    string
	node  *yaml.Node
	needs []string
	stage stage
}

// ConvertAll converts every job of a workflow. Jobs that need each other
// become a pipeline, and each of the others keeps a trigger of its own.
func ConvertAll(raw []byte, to Target) (Workflow, error) {
	var w workflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		return Workflow{}, fmt.Errorf("read the workflow: %w", err)
	}
	members, err := sortedJobs(w.Jobs)
	if err != nil {
		return Workflow{}, err
	}
	a := assembler{raw: raw, w: &w, to: to, names: map[string]bool{},
		out: Workflow{Jobs: []SavedJob{}, Pipelines: []Pipeline{}, Notes: []string{}}}
	members = a.keep(members)
	if len(members) == 0 {
		return Workflow{}, fmt.Errorf("the workflow has no job that a sandbox can run:\n- %s", strings.Join(a.out.Notes, "\n- "))
	}
	// Only now: jobs that only a job which is left out connected stand alone.
	for _, group := range groups(members) {
		add := a.addPipeline
		if len(group) == 1 {
			add = a.addJob
		} else if to.AppID == "" || to.Repository == "" {
			return Workflow{}, ErrNeedsApp
		}
		if err := add(group); err != nil {
			return Workflow{}, err
		}
	}
	a.shareNotes()
	return a.out, nil
}

// sortedJobs reads the jobs in an order in which each follows what it needs.
// They otherwise keep the order of the file.
func sortedJobs(jobs yaml.Node) ([]member, error) {
	if jobs.Kind != yaml.MappingNode || len(jobs.Content) == 0 {
		return nil, fmt.Errorf("the file has no jobs: give a GitHub Actions workflow")
	}
	var members []member
	for i := 0; i < len(jobs.Content); i += 2 {
		var j struct {
			Needs stringList `yaml:"needs"`
		}
		id := jobs.Content[i].Value
		if err := jobs.Content[i+1].Decode(&j); err != nil {
			return nil, fmt.Errorf("read job %s: %w", id, err)
		}
		members = append(members, member{id: id, node: jobs.Content[i+1], needs: j.Needs})
	}
	for _, m := range members {
		for _, need := range m.needs {
			if !slices.ContainsFunc(members, func(m member) bool { return m.id == need }) {
				return nil, fmt.Errorf("job %s needs %s, which the workflow does not have", m.id, need)
			}
		}
	}
	var out []member
	done := map[string]bool{}
	for len(out) < len(members) {
		next := slices.IndexFunc(members, func(m member) bool {
			return !done[m.id] && !slices.ContainsFunc(m.needs, func(need string) bool { return !done[need] })
		})
		if next < 0 {
			return nil, fmt.Errorf("the workflow's jobs need each other in a circle")
		}
		done[members[next].id] = true
		out = append(out, members[next])
	}
	return out, nil
}

// groups splits sorted jobs into those that need each other, directly or not.
func groups(members []member) [][]member {
	group := map[string]string{} // A job's group is named after one of its jobs.
	for _, m := range members {
		group[m.id] = m.id
		for _, need := range m.needs {
			from, to := group[m.id], group[need]
			for id, g := range group {
				if g == from {
					group[id] = to
				}
			}
		}
	}
	var out [][]member
	index := map[string]int{}
	for _, m := range members {
		i, ok := index[group[m.id]]
		if !ok {
			i = len(out)
			index[group[m.id]] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], m)
	}
	return out
}

type assembler struct {
	raw   []byte
	w     *workflow
	to    Target
	out   Workflow
	names map[string]bool
}

func (a *assembler) note(format string, args ...any) {
	a.out.Notes = append(a.out.Notes, fmt.Sprintf(format, args...))
}

func (a *assembler) convert(m member) (*converter, api.SandboxJobMatrix, error) {
	return convertJob(a.raw, a.w, m.id, m.node, a.to.Secrets, &m.stage)
}

// keep returns the jobs that can be converted, with what each depends on. A
// job that needs one which is left out is left out too.
func (a *assembler) keep(members []member) []member {
	var kept []member
	chains := map[string][]test{} // The conditions of a job and of all before it.
	for _, m := range members {
		m.stage.piped = connected(m, members)
		missing := slices.IndexFunc(m.needs, func(need string) bool { _, ok := chains[need]; return !ok })
		if missing >= 0 {
			a.note("Job %s is left out: it needs the job %s, which is left out too", m.id, m.needs[missing])
			continue
		}
		// GitHub skips everything after a skipped job, also behind a job with
		// always() that ran.
		var chain []test
		for _, need := range m.needs {
			for _, t := range chains[need] {
				if !slices.Contains(chain, t) {
					chain = append(chain, t)
				}
			}
		}
		m.stage.needs = and(chain...)
		c, _, err := a.convert(m)
		if err != nil {
			a.note("Job %s is left out: %s", m.id, strings.ReplaceAll(err.Error(), "\n- ", "; "))
			continue
		}
		if chain = slices.Clip(chain); !slices.Contains(chain, c.ownCondition) {
			chain = append(chain, c.ownCondition)
		}
		chains[m.id] = chain
		kept = append(kept, m)
	}
	for i, m := range kept {
		kept[i].stage.piped = connected(m, kept)
	}
	return kept
}

// connected says whether the job needs another, or another needs it.
func connected(m member, members []member) bool {
	return len(m.needs) > 0 || slices.ContainsFunc(members, func(other member) bool { return slices.Contains(other.needs, m.id) })
}

func (a *assembler) addJob(group []member) error {
	c, matrix, err := a.convert(group[0])
	if err != nil {
		return err
	}
	c.convertTrigger(&a.w.On, matrix)
	a.out.Jobs = append(a.out.Jobs, SavedJob{a.name(group[0].id), c.Result})
	return nil
}

var notInDefinition = regexp.MustCompile(`[^a-z0-9]+`)

// name returns a new definition name that says which job it holds.
func (a *assembler) name(parts ...string) string {
	name := notInDefinition.ReplaceAllString(strings.ToLower(strings.Join(append([]string{a.to.Name}, parts...), "-")), "-")
	name = strings.Trim(name[:min(len(name), 60)], "-")
	unique := name
	for n := 2; a.names[unique]; n++ {
		unique = fmt.Sprintf("%s-%d", name, n)
	}
	a.names[unique] = true
	return unique
}

func (a *assembler) addPipeline(group []member) error {
	whole := &converter{Result: Result{Notes: []string{}}}
	var stages []SavedJob
	side := false // Whether GitHub runs some of these jobs side by side.
	for i, m := range group {
		side = side || i > 0 && !slices.Contains(m.needs, group[i-1].id)
		converted, err := a.stages(m, whole)
		if err != nil {
			return err
		}
		side = side || len(converted) > 1
		stages = append(stages, converted...)
	}
	if len(stages) > api.SandboxJobPipelineStagesMax {
		return fmt.Errorf("the jobs around %s make %d stages, and a pipeline holds %d. Each combination of a matrix is one. Import jobs one by one with --job", group[0].id, len(stages), api.SandboxJobPipelineStagesMax)
	}
	a.out.Jobs = append(a.out.Jobs, stages...)
	p := Pipeline{Name: a.to.Name}
	if len(a.out.Pipelines) > 0 {
		p.Name = fmt.Sprintf("%s-%d", a.to.Name, len(a.out.Pipelines)+1)
	}
	for _, s := range stages {
		p.Stages = append(p.Stages, s.Name)
	}
	if side {
		whole.note("The stages run one after another, also those that GitHub runs side by side. The first failure ends the pipeline")
	}
	whole.note("When you start the pipeline yourself, it tests the branch %s. If your default branch has another name, change \"ref\" in the files", defaultBranch)
	whole.convertTrigger(&a.w.On, nil)
	if p.Trigger = whole.Trigger; p.Trigger != nil {
		p.Trigger.Workflow = p.Name
		if p.Trigger.MergeResult {
			p.Trigger.MergeResult = false
			whole.note("On a pull request the pipeline tests its newest commit. GitHub Actions tests that commit merged into the base branch")
		}
	}
	p.Notes = whole.Notes
	a.out.Pipelines = append(a.out.Pipelines, p)
	return nil
}

// stages converts one job of a pipeline, once per combination of its matrix.
// whole collects what the pipeline's trigger depends on.
func (a *assembler) stages(m member, whole *converter) ([]SavedJob, error) {
	c, matrix, err := a.convert(m)
	if err != nil {
		return nil, err
	}
	var out []SavedJob
	for _, combination := range matrix.Combinations() {
		name := []string{m.id}
		if combination != "" {
			m.stage.matrix = api.SandboxJobMatrixValues(combination)
			if c, _, err = a.convert(m); err != nil {
				return nil, err
			}
			for _, key := range slices.Sorted(maps.Keys(m.stage.matrix)) {
				name = append(name, m.stage.matrix[key])
			}
		}
		c.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: a.to.AppID, Repository: a.to.Repository, Ref: defaultBranch}
		whole.Spec.Secrets = append(whole.Spec.Secrets, c.Spec.Secrets...)
		out = append(out, SavedJob{a.name(name...), c.Result})
	}
	if len(out) > 1 && len(c.Notes) > 0 { // Say it once.
		var others []string
		for i := range out[1:] {
			others = append(others, out[i+1].Name)
			out[i+1].Notes = []string{}
		}
		out[0].note("The same goes for the other values of the matrix: %s", strings.Join(others, ", "))
	}
	for _, what := range c.pullRequests {
		whole.pullRequests = append(whole.pullRequests, what+" of "+m.id)
	}
	return out, nil
}

// shareNotes moves a note that every job has to the workflow's own, so that a
// person reads it once.
func (a *assembler) shareNotes() {
	if len(a.out.Jobs) < 2 {
		return
	}
	var shared []string
	for _, note := range a.out.Jobs[0].Notes {
		if !slices.ContainsFunc(a.out.Jobs, func(j SavedJob) bool { return !slices.Contains(j.Notes, note) }) {
			shared = append(shared, note)
		}
	}
	for i := range a.out.Jobs {
		a.out.Jobs[i].Notes = slices.DeleteFunc(a.out.Jobs[i].Notes, func(note string) bool { return slices.Contains(shared, note) })
	}
	a.out.Notes = append(a.out.Notes, shared...)
}
