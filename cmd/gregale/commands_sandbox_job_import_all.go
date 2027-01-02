package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/onebox-faas/faas/pkg/actionsimport"
	"github.com/onebox-faas/faas/pkg/api"
)

type sandboxWorkflowImport struct {
	Directory string   `json:"directory"`
	Commands  []string `json:"commands"`
	actionsimport.Workflow
}

// importSandboxWorkflow converts every job of a workflow into a directory of
// job files. Only a pipeline asks the server something: the ID of its app.
func importSandboxWorkflow(raw []byte, to actionsimport.Target, app, dir string) int {
	const failed = "Could not import the workflow"
	if app != "" {
		client, err := authedClient()
		if err != nil {
			return printErr(failed, err)
		}
		found, err := client.GetApp(context.Background(), app)
		if err != nil {
			return printErr("Could not read the app", err)
		}
		to.AppID = found.ID
	}
	workflow, err := actionsimport.ConvertAll(raw, to)
	if errors.Is(err, actionsimport.ErrNeedsApp) {
		err = fmt.Errorf("%w. Give an app that is live with --app and the repository with --repo, or import one job with --job", err)
	}
	if err != nil {
		return printErr(failed, err)
	}
	if dir == "" {
		dir = "sandbox-jobs"
	}
	if err := writeSandboxWorkflow(dir, workflow); err != nil {
		return printErr("Could not write the job files", err)
	}
	imported := sandboxWorkflowImport{Directory: dir, Commands: sandboxWorkflowCommands(to.Repository, app, dir, workflow), Workflow: workflow}
	if jsonOutput {
		return jsonOut(writeJSON(imported))
	}
	printSandboxWorkflow(imported)
	return 0
}

// writeSandboxWorkflow checks every file before it writes the first one.
func writeSandboxWorkflow(dir string, w actionsimport.Workflow) error {
	files := map[string]any{}
	for _, job := range w.Jobs {
		definition := sandboxJobDefinition{Version: 1, CreateSandboxJobRequest: job.Spec}
		if prob := definition.ValidateDefinition(); prob != nil {
			return fmt.Errorf("the converted job %s is not a valid sandbox job: %w", job.Job, prob)
		}
		files[job.Name+".json"] = definition
	}
	for _, p := range w.Pipelines {
		files[pipelineFile(p.Name)] = sandboxPipelineFile(p)
	}
	if err := os.Mkdir(dir, 0o755); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists already: choose another directory with --out", dir)
	} else if err != nil {
		return err
	}
	for name, content := range files {
		if err := writeNewJSONFile(filepath.Join(dir, name), content); err != nil {
			return err
		}
	}
	return nil
}

func pipelineFile(name string) string { return name + ".pipeline.json" }

func sandboxPipelineFile(p actionsimport.Pipeline) any {
	type stage struct {
		Name      string                  `json:"name"`
		DependsOn []string                `json:"depends_on,omitempty"`
		Sandbox   api.WorkflowSandboxStep `json:"sandbox"`
	}
	stages := make([]stage, len(p.Stages))
	for i, name := range p.Stages {
		stages[i] = stage{Name: name, Sandbox: api.WorkflowSandboxStep{Definition: name}}
		if i > 0 {
			stages[i].DependsOn = []string{p.Stages[i-1]}
		}
	}
	return struct {
		Name  string  `json:"name"`
		Steps []stage `json:"steps"`
	}{p.Name, stages}
}

// sandboxWorkflowCommands lists secrets first, then definitions, pipelines and
// what starts them: each needs the ones before.
func sandboxWorkflowCommands(repo, app, dir string, w actionsimport.Workflow) []string {
	if repo == "" {
		repo = "OWNER/REPO"
	}
	job := func(args ...string) string {
		return shellArgs(append([]string{"gregale", "sandbox", "job"}, args...))
	}
	var secrets, definitions, last []string
	for _, j := range w.Jobs {
		for _, secret := range j.Spec.Secrets {
			if command := job("secret", "set", secret.Reference, "--from-stdin"); !slices.Contains(secrets, command) {
				secrets = append(secrets, command)
			}
		}
		definitions = append(definitions, job("definition", "set", j.Name, "--file", filepath.Join(dir, j.Name+".json")))
		if j.Trigger != nil {
			last = append(last, job(append([]string{"trigger", "set", j.Name, "--repo", repo}, sandboxJobTriggerFlags(*j.Trigger)...)...))
		} else if j.Spec.Workflow == nil && !j.NeedsTrigger {
			last = append(last, job("definition", "run", j.Name, "--repo", repo))
		}
	}
	for _, p := range w.Pipelines {
		stored := []string{"gregale", "workflow", "stored"}
		definitions = append(definitions,
			shellArgs(slices.Concat(stored, []string{"apply", "--app", app, "--file", filepath.Join(dir, pipelineFile(p.Name)), "--expected-version", "0"})),
			shellArgs(slices.Concat(stored, []string{"publish", "--app", app, "--name", p.Name, "--expected-version", "VERSION"})))
		if p.Trigger != nil {
			last = append(last, job(append([]string{"trigger", "set", p.Stages[0], "--repo", repo}, sandboxJobTriggerFlags(*p.Trigger)...)...))
		} else if !pipelineHasSecrets(w, p) { // Only a trigger may start one that has.
			last = append(last, shellArgs([]string{"gregale", "workflow", "run", p.Name, "--app", app}))
		}
	}
	return slices.Concat(secrets, definitions, last)
}

func pipelineHasSecrets(w actionsimport.Workflow, p actionsimport.Pipeline) bool {
	return slices.ContainsFunc(w.Jobs, func(j actionsimport.SavedJob) bool {
		return slices.Contains(p.Stages, j.Name) && len(j.Spec.Secrets) > 0
	})
}

func printSandboxWorkflow(w sandboxWorkflowImport) {
	_, _ = fmt.Fprintf(osStdout, "Wrote %d job files to %s\n", len(w.Jobs), w.Directory)
	notes := func(title string, notes []string) {
		if len(notes) == 0 {
			return
		}
		_, _ = fmt.Fprintf(osStdout, "\n%s\n", title)
		for _, note := range notes {
			_, _ = fmt.Fprintf(osStdout, "- %s\n", note)
		}
	}
	for _, p := range w.Pipelines {
		notes("The pipeline "+p.Name+" runs, in this order:", p.Stages)
		notes("About the pipeline:", p.Notes)
	}
	notes("About the whole workflow:", w.Notes)
	for _, job := range w.Jobs {
		notes("Check in "+job.Name+", from the job "+job.Job+":", job.Notes)
	}
	_, _ = fmt.Fprintln(osStdout, "\nThen run these in order. \"secret set\" reads the value from stdin:")
	if len(w.Pipelines) > 0 {
		_, _ = fmt.Fprintln(osStdout, "VERSION is the version that \"apply\" prints.")
	}
	for _, command := range w.Commands {
		_, _ = fmt.Fprintf(osStdout, "  %s\n", command)
	}
}
