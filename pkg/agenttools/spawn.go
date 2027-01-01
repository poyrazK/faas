package agenttools

import "github.com/onebox-faas/faas/pkg/api"

// Run is gregale_run: an agent run in its own microVM, whose end wakes the
// thread.
func Run() Tool {
	return Tool{
		Name: NameRun,
		Description: "Start an agent run, a harness in its own microVM, and wake this thread when it ends. " +
			"The result arrives as this tool's result: the run's state, outcome and, if it succeeded, its result. " +
			"The invocation needs the app's credential.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent":   map[string]any{"type": "string", "description": "The agent to run, by name"},
				"version": map[string]any{"type": "integer", "minimum": 1, "description": "The agent version; the latest when omitted"},
				"prompt":  map[string]any{"type": "string", "description": "The run's prompt"},
				"inputs":  map[string]any{"type": "object", "description": "The run's inputs"},
				"tenant":  map[string]any{"type": "string", "description": "A platform tenant ID, for a run on a tenant's behalf"},
			},
			"required":             []string{"agent"},
			"additionalProperties": false,
		},
		DisplayScript: `"Running agent " + args.agent`,
		Class:         ClassSpawn,
		Limits:        []string{"AgentRunConcurrentPerAccount", "AgentRunMemoryMBPerAccount", "AgentRunQueuedPerAccount", "AgentRunsPerDay", "AgentRunTimeoutMaxSec"},
	}
}

// Task is gregale_task: one versioned Run task, whose receipt wakes the
// thread.
func Task() Tool {
	return Tool{Name: NameTask, Description: "Invoke an explicitly versioned Run task. Its terminal receipt arrives as this call's result and wakes the thread. Requires the app credential and a task published for this endpoint.",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"name": map[string]any{"type": "string"}, "version": map[string]any{"type": "integer", "minimum": 1}, "input": map[string]any{},
			"file_grants": map[string]any{"type": "array", "maxItems": api.AgentExecutionFileGrantMaxCount,
				"items": map[string]any{"type": "string", "maxLength": api.AgentExecutionFileGrantMaxBytes}},
		}, "required": []string{"name", "version"}, "additionalProperties": false},
		Class: ClassSpawn, Limits: []string{"AgentExecutionFileGrantMaxCount", "AgentExecutionFileGrantMaxBytes"}}
}

// Pipeline is gregale_pipeline: a bounded graph or batch of versioned Run
// tasks, whose one receipt wakes the thread.
func Pipeline() Tool {
	task := map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "version": map[string]any{"type": "integer", "minimum": 1}, "input": map[string]any{}}, "required": []string{"name", "version"}, "additionalProperties": false}
	retry := map[string]any{"type": "object", "properties": map[string]any{"max_attempts": map[string]any{"type": "integer", "minimum": 1, "maximum": api.ExecutionPipelineMaxAttempts}, "backoff_ms": map[string]any{"type": "integer", "minimum": api.ExecutionPipelineMinBackoffMS, "maximum": api.ExecutionPipelineMaxBackoffMS}, "safe_to_repeat": map[string]any{"type": "boolean"}}, "required": []string{"max_attempts"}, "additionalProperties": false}
	handoff := map[string]any{"type": "object", "properties": map[string]any{"from_step": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}}, "required": []string{"from_step", "name", "path"}, "additionalProperties": false}
	fileGrants := map[string]any{"type": "array", "maxItems": api.AgentExecutionFileGrantMaxCount,
		"items": map[string]any{"type": "string", "maxLength": api.AgentExecutionFileGrantMaxBytes}}
	step := map[string]any{"type": "object", "properties": map[string]any{"file_grants": fileGrants, "label": map[string]any{"type": "string"}, "task": task, "retry": retry, "depends_on": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "input_from_previous_result": map[string]any{"type": "boolean"}, "include_dependency_results": map[string]any{"type": "boolean"}, "result_schema": map[string]any{}, "artifact_inputs": map[string]any{"type": "array", "items": handoff}}, "required": []string{"label", "task"}, "additionalProperties": false}
	item := map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string"}, "input": map[string]any{}}, "required": []string{"label"}, "additionalProperties": false}
	batch := map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}, "version": map[string]any{"type": "integer", "minimum": 1}, "retry": retry, "items": map[string]any{"type": "array", "minItems": 1, "maxItems": api.ExecutionWorkflowManagedMaxSteps, "items": item}}, "required": []string{"name", "version", "items"}, "additionalProperties": false}
	options := map[string]any{"type": "object", "properties": map[string]any{"total_timeout_ms": map[string]any{"type": "integer", "minimum": 1, "maximum": api.ExecutionPipelineMaxTimeoutMS}}, "additionalProperties": false}
	schema := map[string]any{"type": "object", "properties": map[string]any{"steps": map[string]any{"type": "array", "minItems": 1, "maxItems": api.ExecutionWorkflowManagedMaxSteps, "items": step}, "batch": batch, "pipeline": options, "max_parallel_steps": map[string]any{"type": "integer", "minimum": 1, "maximum": api.ExecutionWorkflowManagedMaxParallel}, "failure_policy": map[string]any{"type": "string", "enum": []string{api.ExecutionWorkflowManagedFailureContinueIndependent, api.ExecutionWorkflowManagedFailureFailFast}}}, "oneOf": []any{map[string]any{"required": []string{"steps"}}, map[string]any{"required": []string{"batch"}}}, "additionalProperties": false}
	return Tool{Name: NamePipeline, Description: "Execute a bounded graph or batch of explicitly versioned Run tasks. One terminal pipeline receipt arrives as this call's result and wakes the thread. Every task must be delegated to this endpoint.", InputSchema: schema,
		Class: ClassSpawn, Limits: []string{"ExecutionWorkflowManagedMaxSteps", "ExecutionWorkflowManagedMaxParallel", "ExecutionPipelineMaxAttempts",
			"ExecutionPipelineMaxTimeoutMS", "AgentExecutionFileGrantMaxCount", "AgentExecutionFileGrantMaxBytes"}}
}
