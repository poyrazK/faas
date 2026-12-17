package state

// ADR-20261215160800. The producer fixes requirements on admission. Only
// the current worker may inspect them and its own last validation report.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrAgentWorkContract = errors.New("invalid output contract. Use a local Draft 2020-12 result_schema and distinct publication names in required_artifacts")

type AgentWorkValidationErrors struct {
	Result                string   `json:"result,omitempty"`
	MissingArtifacts      []string `json:"missing_artifacts,omitempty"`
	StagedFileUnavailable bool     `json:"staged_file_unavailable,omitempty"`
}

// Compile before taking any queue locks. Store the compact wire form once
// per work item, outside both the job payload and the retry routing data.
func prepareWorkContract(in *AgentQueueRequest) error {
	if in.RequiredArtifacts != nil {
		if len(in.RequiredArtifacts) == 0 || len(in.RequiredArtifacts) > api.AgentWorkMaxPublications {
			return ErrAgentWorkContract
		}
		for i, name := range in.RequiredArtifacts {
			if !ValidAgentOutputName(name) || slices.Contains(in.RequiredArtifacts[:i], name) {
				return ErrAgentWorkContract
			}
		}
	}
	if in.ResultSchema == nil {
		return nil
	}
	raw, err := json.Marshal(in.ResultSchema)
	if err != nil || len(raw) > api.AgentWorkSchemaBytes {
		return fmt.Errorf("%w. Maximum schema size is %d bytes", ErrAgentWorkContract, api.AgentWorkSchemaBytes)
	}
	if _, err = executionworkflow.CompileResultSchema(raw); err != nil {
		return ErrAgentWorkContract
	}
	in.ResultSchema = raw
	if in.RequiredArtifacts == nil {
		in.RequiredArtifacts = []string{}
	}
	return nil
}

// An absent contract is different from a contract whose issuer has been
// revoked. The latter must never permit an unchecked completion.
func lockWorkContract(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, inv Invocation, expected bool) (*sqlc.LockAgentWorkContractRow, error) {
	c, err := sqlc.New().LockAgentWorkContract(ctx, tx, mustPgUUID(inv.ID))
	if errors.Is(err, pgx.ErrNoRows) {
		if expected {
			return nil, ErrAgentWorkMissing
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !c.Live {
		return nil, ErrAgentWorkMissing
	}
	c.ResultSchema, err = in.payloads.Open(ctx, "result-schema", c.ResultSchema, in.AccountID, inv.ID)
	if err != nil {
		return nil, err
	}
	if in.Operation == AgentGetWorkValidationErrors {
		c.ValidationErrors, err = in.payloads.Open(ctx, "validation-errors", c.ValidationErrors, in.AccountID, inv.ID)
		if err != nil {
			return nil, err
		}
	}
	return &c, nil
}

func readAgentWorkContract(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	if in.Wait != 0 || in.ResumeID != "" || len(in.MessageIDs) != 0 || in.BatchID != "" || in.Result != nil {
		return out, ErrInvalidArgument
	}
	inv, err := liveAgentWorkClaim(ctx, tx, in, r)
	if err != nil {
		return out, err
	}
	c, err := lockWorkContract(ctx, tx, in, inv, false)
	if err != nil {
		return out, err
	}
	clock, err := sqlc.New().QueueLeaseClock(ctx, tx)
	if err != nil {
		return out, err
	}
	if !inv.LeaseExpiresAt.After(clock.Time) {
		return out, ErrAgentQueueStale
	}
	out = AgentQueueResult{Queue: in.Queue, MessageID: inv.ID, Status: "none"}
	if c == nil {
		return out, nil
	}
	out.HasContract = true
	switch {
	case in.Operation == AgentGetWorkContract:
		out.Status, out.ResultSchema, out.RequiredArtifacts = "contract", c.ResultSchema, c.RequiredArtifacts
	case c.CheckedClaimID != mustPgUUID(in.ClaimID):
		out.Status = "unchecked"
	case len(c.ValidationErrors) == 0:
		out.Status = "valid"
	default:
		out.Status = "invalid"
		if err = json.Unmarshal(c.ValidationErrors, &out.ValidationErrors); err != nil {
			return AgentQueueResult{}, err
		}
	}
	return out, nil
}

func validateContractResult(raw, result json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", nil
	}
	if len(result) == 0 {
		return "result is required", nil
	}
	schema, err := executionworkflow.CompileResultSchema(raw)
	if err != nil {
		return "", ErrAgentWorkContract
	}
	detail := executionworkflow.ValidateResult(result, schema)
	// Leave room for all four output names, claim metadata and escaping
	// in the durable queue receipt, even for verbose schema diagnostics.
	if encoded, _ := json.Marshal(detail); len(encoded) > api.AgentWorkValidationDetailBytes {
		detail = "result does not match result_schema"
	}
	return detail, nil
}

func validateContractArtifacts(ctx context.Context, tx pgx.Tx, p sqlc.StagedAgentWorkArtifactsParams, names []string, issues *AgentWorkValidationErrors) error {
	files, err := sqlc.New().StagedAgentWorkArtifacts(ctx, tx, p)
	if err != nil {
		return err
	}
	available := make(map[string]bool, len(files))
	for _, f := range files {
		available[f.Name] = f.Available
		if !f.Available {
			issues.StagedFileUnavailable = true
		}
	}
	for _, name := range names {
		if !available[name] {
			issues.MissingArtifacts = append(issues.MissingArtifacts, name)
		}
	}
	return nil
}

// Native jobs can be acknowledged, but have no agent work item to receive
// results or files. Preview the destination without publishing or granting access.
func previewAgentWorkOutput(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, id string) error {
	if in.Result == nil && len(in.ArtifactIDs) == 0 {
		return nil
	}
	if _, err := ownedAgentWorkFiles(ctx, tx, in, r, in.ArtifactIDs, api.AgentWorkResultArtifacts); err != nil {
		return err
	}
	ok, err := sqlc.New().CanFinishAgentWork(ctx, tx, sqlc.CanFinishAgentWorkParams{
		MessageID: mustPgUUID(id), AccountID: mustPgUUID(in.AccountID), AppID: r.AppID,
		BindingID: r.BindingID, OrgID: r.OrgID, ShareArtifacts: in.ShareArtifacts})
	if err != nil {
		return err
	}
	if !ok {
		return ErrAgentWorkMissing
	}
	return nil
}

// A preview never authorizes an acknowledgement. Completion validates
// again under the invocation lock and atomically stages the final result.
func checkAgentWorkOutput(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, inv Invocation, expected bool) (AgentQueueResult, error) {
	var out AgentQueueResult
	if len(in.Result) > api.AgentWorkResultBytes || in.Result != nil && !json.Valid(in.Result) ||
		in.ShareArtifacts && len(in.ArtifactIDs) == 0 || in.Wait != 0 || in.ResumeID != "" {
		return out, ErrInvalidArgument
	}
	c, err := lockWorkContract(ctx, tx, in, inv, expected)
	if err != nil {
		return out, err
	}
	if c == nil && in.Operation == AgentCompleteWork {
		return out, nil
	}
	if in.Operation == AgentValidateWorkOutput {
		if err = previewAgentWorkOutput(ctx, tx, in, r, inv.ID); err != nil {
			return out, err
		}
	}
	var issues AgentWorkValidationErrors
	var required []string
	if c != nil {
		issues.Result, err = validateContractResult(c.ResultSchema, in.Result)
		if err != nil {
			return out, err
		}
		required = c.RequiredArtifacts
	}
	p := sqlc.StagedAgentWorkArtifactsParams{MessageID: mustPgUUID(inv.ID), ClaimID: mustPgUUID(in.ClaimID)}
	if err = validateContractArtifacts(ctx, tx, p, required, &issues); err != nil {
		return out, err
	}
	out = AgentQueueResult{Status: "valid", Queue: in.Queue, MessageID: inv.ID, ClaimID: in.ClaimID, ExpiresAt: inv.LeaseExpiresAt, HasContract: c != nil}
	var encoded []byte
	q := sqlc.New()
	if issues.Result != "" || len(issues.MissingArtifacts) > 0 || issues.StagedFileUnavailable {
		out.Status, out.ValidationErrors = "invalid", &issues
		encoded, err = json.Marshal(issues)
		if err != nil {
			return AgentQueueResult{}, err
		}
		// A valid settlement stays possible at quota. An invalid
		// completion is a validation call and consumes the normal budget.
		if in.Operation == AgentCompleteWork {
			usage, e := q.AgentQueueCallUsage(ctx, tx, mustPgUUID(in.AccountID))
			if e != nil {
				return AgentQueueResult{}, e
			}
			if usage.Calls > api.AgentQueueCallsPerDay {
				return AgentQueueResult{}, ErrQuotaExceeded
			}
		}
	}
	if c != nil {
		sealed, err := in.payloads.Seal("validation-errors", encoded, 768, in.AccountID, inv.ID)
		if err != nil {
			return AgentQueueResult{}, err
		}
		n, e := q.RecordAgentWorkValidation(ctx, tx, sqlc.RecordAgentWorkValidationParams{
			MessageID: p.MessageID, ClaimID: p.ClaimID, ValidationErrors: sealed})
		if e != nil {
			return AgentQueueResult{}, e
		}
		if n != 1 {
			return AgentQueueResult{}, ErrAgentQueueStale
		}
	}
	return out, nil
}
