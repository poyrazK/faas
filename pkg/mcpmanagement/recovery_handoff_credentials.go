package mcpmanagement

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

const recoveryHandoffCredentialTTL = 5 * time.Minute
const maxRecoveryHandoffCredentials = 1024

var recoveryRecordCommitSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)

type recoveryHandoffReleaseRecord struct {
	SchemaVersion     int    `json:"schema_version"`
	ProjectID         string `json:"project_id"`
	SchedulePlanID    string `json:"schedule_plan_id"`
	DatabaseID        string `json:"database_id"`
	OperationID       string `json:"operation_id"`
	PromotionPlanID   string `json:"promotion_plan_id"`
	EnvironmentID     string `json:"environment_id"`
	ReviewedCommitSHA string `json:"reviewed_commit_sha"`
}

func validRecoveryHandoffID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func (r recoveryHandoffReleaseRecord) valid() bool {
	return r.SchemaVersion == 1 && validActionID(r.PromotionPlanID) && recoveryRecordCommitSHA.MatchString(r.ReviewedCommitSHA) &&
		validRecoveryHandoffID(r.ProjectID) && validRecoveryHandoffID(r.SchedulePlanID) &&
		validRecoveryHandoffID(r.DatabaseID) && validRecoveryHandoffID(r.OperationID) && validRecoveryHandoffID(r.EnvironmentID)
}

type recoveryHandoffScope struct {
	args        projectBackupScheduleRecoveryStatusArgs
	projectID   string
	operationID string
}

type recoveryHandoffCredential struct {
	scope            recoveryHandoffScope
	grantID          string
	parentAccessHash string
	oidcBindingID    string
	expiresAt        time.Time
}

type recoveryHandoffReadKey struct{}

type recoveryHandoffRead struct {
	management *management
	scope      recoveryHandoffScope
	revocation context.Context
}

func earlierDeadline(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (r *remoteServer) issueRecoveryHandoffCredential(w http.ResponseWriter, req *http.Request) {
	var record recoveryHandoffReleaseRecord
	if !decodeRecoveryHandoffJSON(w, req, &record) {
		oauthError(w, http.StatusBadRequest, "invalid_release_record", "Provide the version 1 PostgreSQL recovery release record")
		return
	}
	credential, g, ok := r.authorizeRecoveryHandoffRecord(w, req, record)
	if ok {
		r.mintRecoveryHandoffCredential(w, req, credential, g, "mcp.recovery_handoff_credential.issued")
	}
}

func decodeRecoveryHandoffJSON(w http.ResponseWriter, req *http.Request, target any) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 8<<10))
	return err == nil && json.Unmarshal(body, target) == nil
}

func (r *remoteServer) authorizeRecoveryHandoffRecord(w http.ResponseWriter, req *http.Request, record recoveryHandoffReleaseRecord) (recoveryHandoffCredential, *oauthGrant, bool) {
	var empty recoveryHandoffCredential
	g, _ := req.Context().Value(grantContextKey{}).(*oauthGrant)
	if g == nil {
		r.challenge(w)
		return empty, nil, false
	}
	if !record.valid() {
		oauthError(w, http.StatusBadRequest, "invalid_release_record", "Provide the version 1 PostgreSQL recovery release record")
		return empty, nil, false
	}

	// The normal authentication middleware holds this management server for the request.
	m := g.management
	plan, found := m.promotionBackupHandoffPlan(record.PromotionPlanID)
	if !found || plan.ProjectID != record.ProjectID || plan.EnvironmentID != record.EnvironmentID {
		oauthError(w, http.StatusBadRequest, "invalid_plan", "The original promotion plan must match this project, destination, and connection")
		return empty, nil, false
	}
	scope := recoveryHandoffScope{
		projectID: record.ProjectID, operationID: record.OperationID,
		args: projectBackupScheduleRecoveryStatusArgs{
			projectBackupScheduleFirstRunArgs: projectBackupScheduleFirstRunArgs{
				Project: plan.Project, PlanID: record.SchedulePlanID, Database: record.DatabaseID,
			},
			PromotionPlanID: record.PromotionPlanID, PromotionEnvironmentID: record.EnvironmentID,
		},
	}
	if _, err := scope.read(req.Context(), m); err != nil {
		problem := recoveryHandoffReadError(err)
		status := http.StatusBadRequest
		switch problem.code {
		case "mcp_busy":
			status = http.StatusTooManyRequests
		case "recovery_handoff_request_failed":
			status = http.StatusBadGateway
		}
		oauthError(w, status, problem.code, problem.message)
		return empty, nil, false
	}
	requestExpiry, _ := req.Context().Deadline()
	return recoveryHandoffCredential{
		scope: scope, grantID: g.id,
		parentAccessHash: tokenHash(strings.Fields(req.Header.Get("Authorization"))[1]),
		expiresAt:        earlierDeadline(plan.ExpiresAt, requestExpiry),
	}, g, true
}

func (r *remoteServer) mintRecoveryHandoffCredential(w http.ResponseWriter, req *http.Request, credential recoveryHandoffCredential, g *oauthGrant, auditEvent string) {
	token, err := randomToken("gmcp_at_")
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "Could not create a recovery handoff credential")
		return
	}
	r.mu.Lock()
	current, parentExpiry, valid := r.accessLeaseLocked(credential.parentAccessHash)
	now := time.Now()
	if credential.oidcBindingID != "" {
		binding, found := r.recoveryOIDCBindingLocked(credential.oidcBindingID, now)
		if !found {
			r.mu.Unlock()
			recoveryHandoffWindowClosed(w)
			return
		}
		if state := r.recoveryOIDCBindingStateLocked(binding, now); state != PostgresRecoveryCIBindingActive {
			r.mu.Unlock()
			rejectRecoveryOIDCBinding(w, state)
			return
		}
	}
	expires := earlierDeadline(earlierDeadline(now.Add(recoveryHandoffCredentialTTL), credential.expiresAt), parentExpiry)
	if !valid || current != g || req.Context().Err() != nil || !now.Before(expires) {
		r.mu.Unlock()
		recoveryHandoffWindowClosed(w)
		return
	}
	for key, existing := range r.recoveryCredentials {
		_, _, parentValid := r.accessLeaseLocked(existing.parentAccessHash)
		if !now.Before(existing.expiresAt) || !parentValid {
			delete(r.recoveryCredentials, key)
		}
	}
	if len(r.recoveryCredentials) >= maxRecoveryHandoffCredentials {
		r.mu.Unlock()
		oauthError(w, http.StatusTooManyRequests, "recovery_handoff_credential_capacity", "The bridge has reached its recovery credential limit")
		return
	}
	if r.recoveryCredentials == nil {
		r.recoveryCredentials = make(map[string]recoveryHandoffCredential)
	}
	credential.expiresAt = expires
	r.recoveryCredentials[tokenHash(token)] = credential
	r.mu.Unlock()
	r.audit(auditEvent, g)
	writeOAuthJSON(w, http.StatusCreated, map[string]any{
		"access_token": token, "token_type": "Bearer", "expires_at": expires.UTC(),
	})
}

func recoveryHandoffWindowClosed(w http.ResponseWriter) {
	oauthError(w, http.StatusConflict, "recovery_handoff_window_closed", "The original plan or authorization window has ended")
}

func (s recoveryHandoffScope) read(ctx context.Context, m *management) (backupScheduleRecoveryWithHandoff, error) {
	var empty backupScheduleRecoveryWithHandoff
	if !m.toolNames[projectBackupScheduleRecoveryStatusTool] || !m.toolListedForContext(ctx, projectBackupScheduleRecoveryStatusTool) {
		return empty, invalid("tool_not_available", "The original connection cannot read the recovery handoff")
	}
	ctx, cancel := context.WithTimeout(ctx, m.opts.Timeout)
	defer cancel()
	release, err := m.admission.acquire(ctx, false)
	if err != nil {
		return empty, err
	}
	defer release()
	if err := m.authorizeArgs(ctx, s.args); err != nil {
		return empty, err
	}
	result, err := m.getProjectPostgresBackupScheduleRecovery(ctx, s.args)
	if err != nil {
		return empty, err
	}
	receipt, ok := result.(backupScheduleRecoveryWithHandoff)
	if !ok || receipt.Project != s.args.Project || receipt.ProjectID != s.projectID ||
		receipt.PlanID != s.args.PlanID || receipt.DatabaseID != s.args.Database || receipt.Recovery.OperationID != s.operationID ||
		receipt.PromotionHandoff.PlanID != s.args.PromotionPlanID || receipt.PromotionHandoff.EnvironmentID != s.args.PromotionEnvironmentID {
		return empty, invalid("recovery_scope_mismatch", "The receipt no longer matches the exact linked recovery operation")
	}
	if err := m.authorizeArgs(ctx, s.args); err != nil {
		return empty, err
	}
	return receipt, ctx.Err()
}

// Only the destination and fields used by CI are visible through this bearer.
func recoveryHandoffReadProjection(receipt backupScheduleRecoveryWithHandoff, leaseExpires time.Time) (map[string]any, error) {
	handoff := receipt.PromotionHandoff
	if receipt.PromotionRecheck == nil {
		return nil, invalid("recovery_scope_mismatch", "The receipt omitted the exact destination's backup check")
	}
	index := slices.IndexFunc(receipt.PromotionRecheck.Environments, func(row api.BackupSchedulePromotionEnvironmentCheck) bool {
		return row.EnvironmentID == handoff.EnvironmentID
	})
	if index < 0 {
		return nil, invalid("recovery_scope_mismatch", "The receipt omitted the exact destination's backup check")
	}
	if handoff.PollUntil != nil {
		until := earlierDeadline(*handoff.PollUntil, leaseExpires)
		if time.Now().Add(time.Duration(handoff.PollAfterSeconds) * time.Second).Before(until) {
			handoff.PollUntil = &until
		} else {
			handoff.PollUntil, handoff.PollAfterSeconds = nil, 0
		}
	}
	row := receipt.PromotionRecheck.Environments[index]
	environment := map[string]any{
		"environment": row.Environment, "environment_id": row.EnvironmentID, "status": row.Status, "reason_code": row.ReasonCode,
	}
	if row.BackupCheck != nil {
		databases := make([]map[string]any, 0, len(row.BackupCheck.Databases))
		for _, db := range row.BackupCheck.Databases {
			check := db.BackupCheck
			databases = append(databases, map[string]any{"backup_check": map[string]any{
				"database_id": check.DatabaseID, "status": check.Status, "code": check.Code, "passed": check.Passed,
			}})
		}
		environment["backup_check"] = map[string]any{"databases": databases}
	}
	return map[string]any{
		"project": receipt.Project, "project_id": receipt.ProjectID, "plan_id": receipt.PlanID, "database_id": receipt.DatabaseID,
		"recovery":          map[string]any{"operation_id": receipt.Recovery.OperationID, "status": receipt.Recovery.Status},
		"promotion_recheck": map[string]any{"status": row.Status, "environments": []any{environment}},
		"promotion_handoff": handoff,
	}, nil
}

func recoveryHandoffReadError(err error) *inputError {
	var problem *inputError
	if errors.As(err, &problem) {
		return problem
	}
	if requestBusy(err) {
		return &inputError{"mcp_busy", "The original connection has reached its concurrent request limit"}
	}
	return &inputError{"recovery_handoff_request_failed", "Could not verify the exact recovery handoff"}
}

func newRecoveryHandoffReadServer(version string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "gregale-recovery-handoff", Version: version}, nil)
	registerAuthorizationLease(s)
	mcp.AddTool(s, &mcp.Tool{
		Name: projectBackupScheduleRecoveryStatusTool, Description: "Read the single linked PostgreSQL recovery and destination allowed by this credential.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args projectBackupScheduleRecoveryStatusArgs) (*mcp.CallToolResult, any, error) {
		read, ok := ctx.Value(recoveryHandoffReadKey{}).(recoveryHandoffRead)
		if !ok {
			return errorResult(ToolError{Code: "invalid_token", Message: "A scoped recovery handoff credential is required"}), nil, nil
		}
		if read.revocation != nil {
			// Restore cancellation for SDK peers that detach the HTTP request context.
			var cancel context.CancelFunc
			ctx, cancel = context.WithCancel(ctx)
			defer cancel()
			stop := context.AfterFunc(read.revocation, cancel) //nolint:contextcheck // Binding revocation can cancel a tool call after the SDK detaches it.
			defer stop()
			if read.revocation.Err() != nil {
				cancel()
			}
		}
		// The bound promotion plan already requests a live policy recheck.
		args.CheckPromotion = false
		if args != read.scope.args {
			return read.management.toolError(invalid("recovery_scope_mismatch", "The requested handoff is outside this credential's scope")), nil, nil
		}
		receipt, err := read.scope.read(ctx, read.management)
		if read.revocation != nil && read.revocation.Err() != nil {
			return read.management.toolError(invalid("recovery_oidc_binding_revoked", "The recovery CI binding was revoked")), nil, nil
		}
		if err != nil {
			return read.management.toolError(recoveryHandoffReadError(err)), nil, nil
		}
		leaseExpires, _ := ctx.Value(authorizationLeaseExpiresKey{}).(time.Time)
		projected, err := recoveryHandoffReadProjection(receipt, leaseExpires)
		if err != nil {
			return read.management.toolError(recoveryHandoffReadError(err)), nil, nil
		}
		data, err := read.management.safeOutput(projected)
		if err != nil {
			return read.management.toolError(recoveryHandoffReadError(err)), nil, nil
		}
		raw := data.(json.RawMessage)
		return &mcp.CallToolResult{StructuredContent: raw, Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}}, nil, nil
	})
	return s
}
