package neon

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// Historical routing uses the source BRANCH hostname, not its ordinary
// compute hostname. Sending neon_timestamp to a compute can read today's
// primary while silently ignoring the option. Require recovery, read-only
// mode and a nonzero replay position before using a mapping as evidence.
type historicalPointReader interface {
	ReadLSN(context.Context, string) (string, error)
}

type sqlHistoricalPointReader struct{}

func (sqlHistoricalPointReader) ReadLSN(ctx context.Context, dsn string) (string, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return "", credentialSQLError(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var recovery bool
	var readOnly string
	var lsn *string
	err = conn.QueryRow(ctx, `SELECT pg_is_in_recovery(), current_setting('transaction_read_only'), pg_last_wal_replay_lsn()::text`).Scan(&recovery, &readOnly, &lsn)
	if err != nil {
		return "", credentialSQLError(err)
	}
	if !recovery || readOnly != "on" || lsn == nil {
		return "", managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical connection is not a read-only replay (recovery=%t read_only=%s)", recovery, readOnly)
	}
	if _, err := parseLSN(*lsn); err != nil {
		return "", err
	}
	return *lsn, nil
}

// formatLSN renders an LSN as PostgreSQL does (pg_lsn text).
func formatLSN(lsn uint64) string { return fmt.Sprintf("%X/%X", lsn>>32, uint32(lsn)) }

func parseLSN(value string) (uint64, error) {
	high, low, ok := strings.Cut(value, "/")
	if !ok || len(high) < 1 || len(high) > 8 || len(low) < 1 || len(low) > 8 {
		return 0, managedpostgres.ErrUnavailable
	}
	for _, part := range []string{high, low} {
		for _, c := range part {
			if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
				return 0, managedpostgres.ErrUnavailable
			}
		}
	}
	hi, err := strconv.ParseUint(high, 16, 32)
	lo, lowErr := strconv.ParseUint(low, 16, 32)
	if err != nil || lowErr != nil || hi == 0 && lo == 0 {
		return 0, managedpostgres.ErrUnavailable
	}
	return hi<<32 | lo, nil
}

func historicalDSN(material managedpostgres.CredentialMaterial, primary endpoint, source resourceRef, point time.Time) (string, error) {
	if !validProviderID.MatchString(source.branchID) || !validProviderID.MatchString(primary.ID) ||
		!strings.HasPrefix(primary.ID, "ep-") || primary.BranchID != source.branchID || primary.ProjectID != source.projectID ||
		primary.Type != "read_write" || point.IsZero() || point.Nanosecond()%1000 != 0 || len(material.Endpoints) != 1 ||
		material.Endpoints[0].Role != managedpostgres.EndpointDirect || material.Endpoints[0].Host != primary.Host ||
		material.Endpoints[0].Port != 5432 {
		return "", managedpostgres.ErrUnavailable
	}
	label, suffix, ok := strings.Cut(primary.Host, ".")
	if !ok || label != primary.ID || !strings.HasSuffix(suffix, ".aws.neon.tech") ||
		strings.ContainsAny(suffix, "/:@?# \t\n") {
		return "", managedpostgres.ErrUnavailable
	}
	material.Endpoints[0].Host = source.branchID + "." + suffix
	material.TLSMode = "verify-full"
	dsn, err := probeDSN(material)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", managedpostgres.ErrUnavailable
	}
	query := u.Query()
	query.Set("options", "neon_timestamp:"+point.UTC().Format(time.RFC3339Nano))
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// wakeArchived lets a restore that is not yet proven wake an archived source
// (wakeArchivedSource): its mapping connects to the source's compute anyway,
// which starts it just the same. Callers that only observe pass false.
func (p *Provider) historicalPointLSN(ctx context.Context, source resourceRef, point time.Time, wakeArchived bool) (string, error) {
	if p.historicalPoints == nil || source.branchID == "" || point.IsZero() || point.After(p.now()) {
		return "", managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: no reader or invalid point")
	}
	metadata, err := p.readDatabaseMetadata(ctx, source, false)
	if err != nil {
		return "", managedpostgres.Reasonf(err, "historical point: read source metadata")
	}
	selected, primary, ready := selectBranch(metadata.branches.Branches, metadata.endpoints.Endpoints, source.branchID)
	if !ready && selected.ID == source.branchID && selected.ProjectID == source.projectID && selected.PendingState == "" &&
		primary.RegionID == p.regionID && archivedAndServable(selected, primary) {
		if !wakeArchived {
			return "", managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: source branch archived")
		}
		return "", p.wakeArchivedSource(ctx, source, primary)
	}
	if !ready || selected.ID != source.branchID || selected.ProjectID != source.projectID || selected.PendingState != "" || primary.RegionID != p.regionID {
		return "", managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: source branch or primary endpoint not ready")
	}
	var response connectionURIResponse
	err = p.connectionURIForDatabaseEndpoint(ctx, source.projectID, source.branchID, primary.ID, p.databaseName, ownerLogin, false, &response)
	if err != nil {
		return "", managedpostgres.Reasonf(err, "historical point: owner connection URI")
	}
	parsed, err := parseConnectionURI(response.URI)
	if err != nil || parsed.username != ownerLogin || parsed.database != p.databaseName {
		return "", managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: unexpected owner connection URI")
	}
	material := managedpostgres.CredentialMaterial{Username: parsed.username, Password: parsed.password, Database: parsed.database,
		Endpoints: []managedpostgres.Endpoint{{Role: managedpostgres.EndpointDirect, Host: parsed.host, Port: parsed.port}}}
	dsn, err := historicalDSN(material, primary, source, point)
	if err != nil {
		return "", managedpostgres.Reasonf(err, "historical point: build DSN")
	}
	lsn, err := p.historicalPoints.ReadLSN(ctx, dsn)
	if err != nil {
		return "", managedpostgres.Reasonf(err, "historical point: read LSN")
	}
	return lsn, nil
}

// A requested timestamp becomes evidence only when an independently routed
// historical source connection resolves to the target's observed parent LSN.
// Re-read the exact target after mapping; a reset or replacement cannot adopt
// the earlier observation. Neon can report the last commit's rounded timestamp
// rather than the requested instant; only an independent LSN match proves that
// earlier timestamp represents the requested state.
//
// resolvedLSN, when not empty, is the mapping this call took just before it
// forked the target there. A target at that LSN is proven by it; any other
// target (one an earlier call made, say) gets a fresh mapping as before.
func (p *Provider) observeRestoredBranch(ctx context.Context, projectID, parentID, name string, target branch, request managedpostgres.RestoreRequest, resolvedLSN string) (managedpostgres.ObservedDatabase, error) {
	observed, err := restoredBranchObservation(projectID, parentID, name, target, request)
	if err == nil || (!errors.Is(err, managedpostgres.ErrUnavailable) && !errors.Is(err, managedpostgres.ErrConflict)) || target.ParentLSN == "" {
		return observed, err
	}
	if !validProviderID.MatchString(target.ID) || target.Name == "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	if target.ID == parentID || target.Name != name || target.ParentID != "" && target.ParentID != parentID ||
		target.ProjectID != "" && target.ProjectID != projectID || target.InitSource != "" && target.InitSource != "parent-data" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrConflict
	}
	if target.ParentTimestamp != "" {
		parentPoint, parseErr := time.Parse(time.RFC3339Nano, target.ParentTimestamp)
		if parseErr != nil || parentPoint.IsZero() {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
		}
		if parentPoint.After(request.PointInTime) {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrConflict
		}
	}
	if target.ProjectID != projectID || target.ParentID != parentID || target.InitSource != "parent-data" || target.CurrentState != "ready" || target.PendingState != "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	created, createdErr := time.Parse(time.RFC3339Nano, target.CreatedAt)
	if createdErr != nil || created.Before(request.PointInTime) || created.After(p.now()) {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	actualLSN, err := parseLSN(target.ParentLSN)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	source := resourceRef{projectID: projectID, branchID: parentID}
	resolved := resolvedLSN
	if forkLSN, parseErr := parseLSN(resolvedLSN); resolvedLSN == "" || parseErr != nil || forkLSN != actualLSN {
		// Only an unproven restore re-maps (a recorded verification is
		// confirmed instead), so waking an archived source here never touches
		// a finished restore's database.
		resolved, err = p.historicalPointLSN(ctx, source, request.PointInTime, true)
		if err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
	}
	expectedLSN, err := parseLSN(resolved)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	if actualLSN != expectedLSN {
		// Neon maps a timestamp to any LSN in the commit-free interval after
		// it, so a mismatch is not evidence of a wrong target (ADR-1259).
		return managedpostgres.ObservedDatabase{}, managedpostgres.Reasonf(managedpostgres.ErrLineageUnproven, "restore branch parent LSN %s does not match the requested point's LSN %s", target.ParentLSN, resolved)
	}
	var response createdBranchResponse
	path := "/projects/" + url.PathEscape(projectID) + "/branches/" + url.PathEscape(target.ID)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, nil, &response, http.StatusOK); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	confirmed := response.Branch
	confirmedLSN, err := parseLSN(confirmed.ParentLSN)
	confirmedCreated, confirmedCreatedErr := time.Parse(time.RFC3339Nano, confirmed.CreatedAt)
	if err != nil || confirmed.ID != target.ID || confirmed.ProjectID != projectID || confirmed.ParentID != parentID || confirmed.Name != name ||
		confirmed.InitSource != "parent-data" || confirmed.ParentTimestamp != target.ParentTimestamp || confirmedLSN != actualLSN || confirmedCreatedErr != nil || !confirmedCreated.Equal(created) {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrConflict
	}
	if confirmed.CurrentState != "ready" || confirmed.PendingState != "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	evidence, err := restoreEvidence(projectID, confirmed)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	targetID := (resourceRef{projectID: projectID, branchID: target.ID}).String()
	return managedpostgres.ObservedDatabase{ProviderResourceID: targetID, DataResourceID: targetID, Status: managedpostgres.ProviderStatusPending,
		Spec: request.Spec, RestoreLineage: &managedpostgres.RestoreLineage{SourceResourceID: source.String(), PointInTime: request.PointInTime.UTC()},
		RestoreVerification: &managedpostgres.RestoreVerification{ProviderResourceID: targetID, SourceResourceID: source.String(),
			PointInTime: request.PointInTime.UTC(), Evidence: evidence}}, nil
}

// verifyRestoredBranch confirms a recorded verification when the request
// carries one, and otherwise proves the lineage independently (ADR-677).
func (p *Provider) verifyRestoredBranch(ctx context.Context, projectID, parentID, name string, target branch, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	return p.verifyRestoredBranchAt(ctx, projectID, parentID, name, target, request, "")
}

// verifyRestoredBranchAt is verifyRestoredBranch for a target this call
// forked at resolvedLSN ("" for one it did not create).
func (p *Provider) verifyRestoredBranchAt(ctx context.Context, projectID, parentID, name string, target branch, request managedpostgres.RestoreRequest, resolvedLSN string) (managedpostgres.ObservedDatabase, error) {
	if request.Verification != nil {
		return p.confirmRestoreVerification(ctx, projectID, parentID, name, target.ID, request)
	}
	return p.observeRestoredBranch(ctx, projectID, parentID, name, target, request, resolvedLSN)
}

// restoreEvidence fingerprints a settled restore branch's immutable metadata
// (ADR-1259): identifiers only, never credentials. Values are normalized so a
// formatting change in Neon's response cannot break a recorded verification.
func restoreEvidence(projectID string, target branch) (string, error) {
	lsn, lsnErr := parseLSN(target.ParentLSN)
	created, createdErr := time.Parse(time.RFC3339Nano, target.CreatedAt)
	if lsnErr != nil || createdErr != nil || !validProviderID.MatchString(target.ID) || !validProviderID.MatchString(target.ParentID) || target.InitSource == "" {
		return "", managedpostgres.ErrUnavailable
	}
	return strings.Join([]string{"neon-branch-v1", projectID, target.ID, target.ParentID, formatLSN(lsn),
		created.UTC().Format(time.RFC3339Nano), target.InitSource}, "|"), nil
}

// confirmRestoreVerification re-reads the exact target and requires it to
// reproduce the recorded evidence. It reports the recorded lineage without
// remapping the requested time, which Neon resolves to a drifting LSN.
func (p *Provider) confirmRestoreVerification(ctx context.Context, projectID, parentID, name, branchID string, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	source := resourceRef{projectID: projectID, branchID: parentID}
	targetID := (resourceRef{projectID: projectID, branchID: branchID}).String()
	if !validProviderID.MatchString(branchID) || branchID == parentID || request.SourceResourceID != source.String() {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrConflict
	}
	if err := request.Verification.Validate(targetID, request); err != nil {
		return managedpostgres.ObservedDatabase{}, managedpostgres.Reasonf(err, "recorded restore verification does not describe this restore")
	}
	var response createdBranchResponse
	path := "/projects/" + url.PathEscape(projectID) + "/branches/" + url.PathEscape(branchID)
	if err := p.doJSON(ctx, http.MethodGet, path, nil, nil, &response, http.StatusOK); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	confirmed := response.Branch
	if confirmed.ID != branchID || confirmed.ProjectID != projectID || confirmed.ParentID != parentID || confirmed.Name != name || confirmed.InitSource != "parent-data" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.Reasonf(managedpostgres.ErrConflict, "restore target no longer matches its recorded verification")
	}
	if confirmed.ParentTimestamp != "" {
		parentPoint, err := time.Parse(time.RFC3339Nano, confirmed.ParentTimestamp)
		if err != nil || parentPoint.IsZero() {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
		}
		if parentPoint.After(request.PointInTime) {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrConflict
		}
	}
	evidence, err := restoreEvidence(projectID, confirmed)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	if evidence != request.Verification.Evidence {
		return managedpostgres.ObservedDatabase{}, managedpostgres.Reasonf(managedpostgres.ErrConflict, "restore target metadata no longer matches its recorded verification")
	}
	if confirmed.CurrentState != "ready" || confirmed.PendingState != "" {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	verification := *request.Verification
	return managedpostgres.ObservedDatabase{ProviderResourceID: targetID, DataResourceID: targetID, Status: managedpostgres.ProviderStatusPending,
		Spec: request.Spec, RestoreLineage: &managedpostgres.RestoreLineage{SourceResourceID: source.String(), PointInTime: request.PointInTime.UTC()},
		RestoreVerification: &verification}, nil
}

var _ managedpostgres.RestoreInspector = (*Provider)(nil)

// wakeArchivedSource starts the read-write compute of a source branch Neon
// archived for inactivity, which makes Neon restore the branch from cold
// storage, and answers unavailable so the restore retries until the branch
// is "ready" again (ADR-1259 amendment 2026-12-17). Nothing is mapped or
// forked from the archived branch itself. Prod 2026-12-16: a full clone of an
// idle project retried to its deadline against an archived source branch.
func (p *Provider) wakeArchivedSource(ctx context.Context, source resourceRef, primary endpoint) error {
	if endpointDisabled(primary) {
		// A held compute (a deletion hold, say) cannot be started, so nothing
		// will restore the branch: the restore fails now instead of retrying
		// to its deadline.
		return managedpostgres.Reasonf(managedpostgres.ErrRestoreSourceHeld, "historical point: source branch archived and its compute is disabled; it cannot be woken")
	}
	if primary.CurrentState != "idle" {
		return managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: source branch archived; its compute is starting, waiting for Neon to restore it")
	}
	path := "/projects/" + url.PathEscape(source.projectID) + "/endpoints/" + url.PathEscape(primary.ID) + "/start"
	if err := p.doJSON(ctx, http.MethodPost, path, nil, nil, nil, http.StatusOK); err != nil {
		if ctx.Err() != nil {
			return err
		}
		// A busy project (409 while another operation runs, 423, 429, 5xx)
		// is retried: the branch is only waking. Any other refusal (the
		// endpoint gone, a key scope problem) keeps its own class.
		if projectBusy(err) || errors.Is(err, managedpostgres.ErrConflict) || errors.Is(err, managedpostgres.ErrUnavailable) {
			reason := managedpostgres.LoggableReason(err)
			if reason == "" {
				reason = err.Error()
			}
			return managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: wake archived source branch failed: %s", reason)
		}
		return managedpostgres.Reasonf(err, "historical point: wake archived source branch")
	}
	return managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: source branch archived; waking it")
}
