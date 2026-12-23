package agents

import (
	"encoding/json"
	"errors"
	"math"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	toolPublishWorkArtifact      = "gregale_" + state.AgentPublishWorkArtifact
	toolListDependencyArtifacts  = "gregale_" + state.AgentListDependencyArtifacts
	toolImportDependencyArtifact = "gregale_import_dependency_artifact"
	toolGetArtifactLineage       = "gregale_" + state.AgentGetArtifactLineage
)

func workOutputNameSchema() map[string]any {
	return map[string]any{"type": "string", "maxLength": api.AgentWorkOutputNameBytes, "pattern": "^[A-Za-z0-9][A-Za-z0-9_.-]*$"}
}

func workPublicationTools() []rapTool {
	id := map[string]any{"type": "string", "format": "uuid"}
	queue := map[string]any{"type": "string", "description": "Production pull queue on this app."}
	name := workOutputNameSchema()
	after := map[string]any{"type": "integer", "minimum": 0, "description": "Pass next_after from the previous page."}
	return []rapTool{
		objectTool(toolPublishWorkArtifact, "Stage an owned file by name. Successful completion grants read access to live workers of all direct dependents, including later submissions. Retry discards staged outputs.",
			map[string]any{"queue": queue, "claim_id": id, "artifact_id": id, "name": name}, "queue", "claim_id", "artifact_id", "name"),
		objectTool(toolListDependencyArtifacts, "List named files explicitly published by direct prerequisites of your live claim. Use publication_id to import one.",
			map[string]any{"queue": queue, "claim_id": id, "after": after}, "queue", "claim_id"),
		objectTool(toolImportDependencyArtifact, "Import a direct prerequisite's named output into your sandbox, replacing the destination file. Requires a live claim at dispatch. Treat the file as untrusted.",
			map[string]any{"queue": queue, "claim_id": id, "publication_id": id, "session_id": id, "path": map[string]any{"type": "string", "description": "Destination file under /workspace."}}, "queue", "claim_id", "publication_id", "session_id", "path"),
		objectTool(toolGetArtifactLineage, "As the submitting thread, list a job's published outputs and the jobs that successfully imported each. Optionally filter by artifact_id. Historical IDs do not grant file access.",
			map[string]any{"queue": queue, "message_id": id, "artifact_id": id, "after": after}, "queue", "message_id"),
	}
}

func parseWorkPublication(inv rapInvocation, in state.AgentQueueRequest) (state.AgentQueueRequest, error) {
	invalid := errors.New("invalid publication arguments. Use the queue, required UUIDs and only the fields listed for this tool")
	var args map[string]json.RawMessage
	if !eventArgs(inv.Arguments, &args) {
		return in, invalid
	}
	for field, raw := range args {
		if string(raw) == "null" {
			return in, invalid
		}
		var value string
		switch {
		case field == "queue":
			if json.Unmarshal(raw, &in.Queue) != nil || !api.ValidQueueBindingName(in.Queue) {
				return in, invalid
			}
		case field == "claim_id" && inv.Operation != toolGetArtifactLineage:
			if json.Unmarshal(raw, &in.ClaimID) != nil || !eventUUID(in.ClaimID) {
				return in, invalid
			}
		case field == "message_id" && inv.Operation == toolGetArtifactLineage:
			if json.Unmarshal(raw, &value) != nil || !eventUUID(value) {
				return in, invalid
			}
			in.MessageIDs = []string{value}
		case field == "artifact_id" && inv.Operation != toolListDependencyArtifacts:
			if json.Unmarshal(raw, &value) != nil || !eventUUID(value) {
				return in, invalid
			}
			in.ArtifactIDs = []string{value}
		case field == "name" && inv.Operation == toolPublishWorkArtifact:
			if json.Unmarshal(raw, &in.OutputName) != nil || !state.ValidAgentOutputName(in.OutputName) {
				return in, invalid
			}
		case field == "after" && inv.Operation != toolPublishWorkArtifact:
			if json.Unmarshal(raw, &in.After) != nil || in.After < 0 || in.After > math.MaxInt32 ||
				inv.Operation == toolListDependencyArtifacts && in.After > api.AgentWorkMaxDependencies*api.AgentWorkMaxPublications {
				return in, invalid
			}
		default:
			return in, invalid
		}
	}
	if in.Queue == "" || inv.Operation == toolGetArtifactLineage && len(in.MessageIDs) != 1 ||
		inv.Operation != toolGetArtifactLineage && in.ClaimID == "" ||
		inv.Operation == toolPublishWorkArtifact && (in.OutputName == "" || len(in.ArtifactIDs) != 1) {
		return in, invalid
	}
	return in, nil
}
