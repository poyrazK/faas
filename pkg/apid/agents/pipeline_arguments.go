package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/runpipeline"
)

func pipelineArguments(raw json.RawMessage) (api.CreateManagedExecutionWorkflowRequest, map[string][]string, error) {
	var args struct {
		api.CreateManagedExecutionWorkflowRequest
		Steps []struct {
			api.CreateManagedExecutionWorkflowStep
			FileGrants []string `json:"file_grants"`
		} `json:"steps"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err := dec.Decode(&args)
	r := args.CreateManagedExecutionWorkflowRequest
	if err != nil {
		return r, nil, err
	}
	if r.WorkflowID != "" || r.Version != "" {
		return r, nil, fmt.Errorf("pipeline identities are server-owned")
	}
	var grants map[string][]string
	count := 0
	for _, step := range args.Steps {
		r.Steps = append(r.Steps, step.CreateManagedExecutionWorkflowStep)
		if len(step.FileGrants) == 0 {
			continue
		}
		count += len(step.FileGrants)
		if count > api.AgentExecutionFileGrantMaxCount {
			return r, nil, fmt.Errorf("too many pipeline file grants")
		}
		for _, token := range step.FileGrants {
			if token == "" || len(token) > api.AgentExecutionFileGrantMaxBytes {
				return r, nil, fmt.Errorf("invalid pipeline file grant")
			}
		}
		if grants == nil {
			grants = make(map[string][]string)
		}
		grants[step.Label] = step.FileGrants
	}
	normalized, err := runpipeline.Normalize(r)
	if err != nil {
		return r, nil, err
	}
	for _, step := range normalized.Steps {
		if step.Task == nil || len(step.Task.InputFiles) > 0 || len(step.Task.ArtifactInputs) > 0 || step.Task.CustomerRef != "" {
			return r, nil, fmt.Errorf("only named task inputs and pipeline artifact handoffs are allowed")
		}
	}
	return r, grants, nil
}
