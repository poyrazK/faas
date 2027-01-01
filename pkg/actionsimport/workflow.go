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

// stage is a job's place in a pipeline. A pipeline has no matrix, so each
// combination of values is a stage of its own.
type stage struct {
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
}

// ConvertAll converts every job of a workflow. Jobs that need each other
// become a pipeline, and each of the others keeps a trigger of its own.
func ConvertAll(raw []byte, to Target) (Workflow, error) {
	var w workflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		return Workflow{}, fmt.Errorf("read the workflow: %w", err)
	}
	groups, err := groupJobs(w.Jobs)
	if err != nil {
		return Workflow{}, err
	}
	a := assembler{raw: raw, w: &w, to: to, names: map[string]bool{}, left: map[string]bool{},
		out: Workflow{Jobs: []SavedJob{}, Pipelines: []Pipeline{}, Notes: []string{}}}
	for _, group := range groups {
		if len(group) == 1 {
			a.addJob(group[0])
			continue
		}
		if to.AppID == "" || to.Repository == "" {
			return Workflow{}, ErrNeedsApp
		}
		if err := a.addPipeline(group); err != nil {
			return Workflow{}, err
		}
	}
	if len(a.out.Jobs) == 0 {
		return Workflow{}, fmt.Errorf("the workflow has no job that a sandbox can run:\n- %s", strings.Join(a.out.Notes, "\n- "))
	}
	a.shareNotes()
	return a.out, nil
}

// groupJobs returns the jobs that need each other, directly or not, in an
// order in which each follows what it needs. Groups and jobs otherwise keep the
// order of the file.
func groupJobs(jobs yaml.Node) ([][]member, error) {
	if jobs.Kind != yaml.MappingNode || len(jobs.Content) == 0 {
		return nil, fmt.Errorf("the file has no jobs: give a GitHub Actions workflow")
	}
	var members []member
	group := map[string]string{} // A job's group is named after one of its jobs.
	for i := 0; i < len(jobs.Content); i += 2 {
		var j struct {
			Needs stringList `yaml:"needs"`
		}
		id := jobs.Content[i].Value
		if err := jobs.Content[i+1].Decode(&j); err != nil {
			return nil, fmt.Errorf("read job %s: %w", id, err)
		}
		members = append(members, member{id, jobs.Content[i+1], j.Needs})
		group[id] = id
	}
	for _, m := range members {
		for _, need := range m.needs {
			if group[need] == "" {
				return nil, fmt.Errorf("job %s needs %s, which the workflow does not have", m.id, need)
			}
			from, to := group[m.id], group[need]
			for id, g := range group {
				if g == from {
					group[id] = to
				}
			}
		}
	}
	var order []string
	sorted := map[string][]member{}
	done := map[string]bool{}
	for len(done) < len(members) {
		next := slices.IndexFunc(members, func(m member) bool {
			return !done[m.id] && !slices.ContainsFunc(m.needs, func(need string) bool { return !done[need] })
		})
		if next < 0 {
			return nil, fmt.Errorf("the workflow's jobs need each other in a circle")
		}
		m := members[next]
		done[m.id] = true
		if g := group[m.id]; !slices.Contains(order, g) {
			order = append(order, g)
		}
		sorted[group[m.id]] = append(sorted[group[m.id]], m)
	}
	out := make([][]member, 0, len(order))
	for _, g := range order {
		out = append(out, sorted[g])
	}
	return out, nil
}

type assembler struct {
	raw   []byte
	w     *workflow
	to    Target
	out   Workflow
	names map[string]bool
	// left has the jobs that are left out.
	left map[string]bool
}

func (a *assembler) note(format string, args ...any) {
	a.out.Notes = append(a.out.Notes, fmt.Sprintf(format, args...))
}

func (a *assembler) leaveOut(id string, err error) {
	a.left[id] = true
	a.note("Job %s is left out: %s", id, strings.ReplaceAll(err.Error(), "\n- ", "; "))
}

func (a *assembler) addJob(m member) {
	c, matrix, err := convertJob(a.raw, a.w, m.id, m.node, a.to.Secrets, &stage{})
	if err != nil {
		a.leaveOut(m.id, err)
		return
	}
	c.convertTrigger(&a.w.On, matrix)
	a.out.Jobs = append(a.out.Jobs, SavedJob{a.name(m.id), c.Result})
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
		if i := slices.IndexFunc(m.needs, func(need string) bool { return a.left[need] }); i >= 0 {
			a.leaveOut(m.id, fmt.Errorf("it needs the job %s, which is left out too", m.needs[i]))
			continue
		}
		side = side || i > 0 && !slices.Contains(m.needs, group[i-1].id)
		converted, err := a.stages(m, whole)
		if err != nil {
			a.leaveOut(m.id, err)
			continue
		}
		side = side || len(converted) > 1
		stages = append(stages, converted...)
	}
	if len(stages) == 0 {
		return nil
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
	}
	p.Notes = whole.Notes
	a.out.Pipelines = append(a.out.Pipelines, p)
	return nil
}

// stages converts one job of a pipeline, once per combination of its matrix.
// whole collects what the pipeline's trigger depends on.
func (a *assembler) stages(m member, whole *converter) ([]SavedJob, error) {
	c, matrix, err := convertJob(a.raw, a.w, m.id, m.node, a.to.Secrets, &stage{})
	if err != nil {
		return nil, err
	}
	combinations := matrix.Combinations()
	if len(combinations) > api.SandboxJobPipelineStagesMax {
		return nil, fmt.Errorf("its matrix has %d combinations, and a pipeline holds %d stages", len(combinations), api.SandboxJobPipelineStagesMax)
	}
	var out []SavedJob
	for _, combination := range combinations {
		name := []string{m.id}
		if combination != "" {
			values := api.SandboxJobMatrixValues(combination)
			if c, _, err = convertJob(a.raw, a.w, m.id, m.node, a.to.Secrets, &stage{values}); err != nil {
				return nil, err
			}
			for _, key := range slices.Sorted(maps.Keys(values)) {
				name = append(name, values[key])
			}
		}
		c.Spec.Workflow = &api.SandboxJobWorkflowBinding{AppID: a.to.AppID, Repository: a.to.Repository, Ref: defaultBranch}
		whole.Spec.Secrets = append(whole.Spec.Secrets, c.Spec.Secrets...)
		out = append(out, SavedJob{a.name(name...), c.Result})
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
