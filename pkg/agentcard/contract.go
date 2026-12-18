package agentcard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executioncontract"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
)

// ErrContract is a handoff output contract the platform refuses.
var ErrContract = errors.New("invalid output contract")

// HandoffContract returns the output contract a handoff carries
// (ADR-20261218143724 §2.3). A handoff to a skill gets the skill's declared
// output. The sender may narrow it, never widen it: required files must be
// a subset of the skill's publications, and a result_schema may be added
// only when the skill declares none. Without a skill the sender's contract
// applies as given.
func HandoffContract(skill *api.AgentCardSkill, schema json.RawMessage, files []string) (api.AgentSkillOutput, error) {
	out := api.AgentSkillOutput{ResultSchema: schema, Publications: files}
	if skill != nil {
		var declared api.AgentSkillOutput
		if skill.Output != nil {
			declared = *skill.Output
		}
		if files == nil {
			out.Publications = declared.Publications
		}
		for _, f := range out.Publications {
			if !slices.Contains(declared.Publications, f) {
				return out, fmt.Errorf("%w: skill %s does not publish %q; required_artifacts may only name its publications %v",
					ErrContract, skill.ID, f, declared.Publications)
			}
		}
		if len(declared.ResultSchema) > 0 {
			if len(schema) > 0 && !bytes.Equal(compact(schema), compact(declared.ResultSchema)) {
				return out, fmt.Errorf("%w: skill %s declares its result_schema; omit result_schema", ErrContract, skill.ID)
			}
			out.ResultSchema = declared.ResultSchema
		}
	}
	if len(out.ResultSchema) > 0 {
		out.ResultSchema = compact(out.ResultSchema)
		if len(out.ResultSchema) > api.AgentWorkSchemaBytes {
			return out, fmt.Errorf("%w: result_schema is over %d bytes", ErrContract, api.AgentWorkSchemaBytes)
		}
		if _, err := executioncontract.Compile(out.ResultSchema); err != nil {
			return out, fmt.Errorf("%w: result_schema: %w", ErrContract, err)
		}
	}
	if len(out.Publications) > api.AgentWorkMaxPublications {
		return out, fmt.Errorf("%w: required_artifacts names at most %d files", ErrContract, api.AgentWorkMaxPublications)
	}
	for i, name := range out.Publications {
		if len(name) > api.AgentWorkOutputNameBytes || !outputName.MatchString(name) || slices.Contains(out.Publications[:i], name) {
			return out, fmt.Errorf("%w: %q is not a valid, unique file name", ErrContract, name)
		}
	}
	return out, nil
}

// CheckResult validates a completion's result against a contract's schema.
// It returns a message for the receiver, or "" when the result passes.
func CheckResult(schema, result json.RawMessage) string {
	if len(schema) == 0 {
		return ""
	}
	compiled, err := executioncontract.Compile(schema)
	if err != nil {
		return "the handoff's result_schema no longer compiles"
	}
	return executionworkflow.ValidateResult(result, compiled)
}

func compact(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}
