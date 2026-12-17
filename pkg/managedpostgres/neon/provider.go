package neon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

const maximumProjectSearchPages = 10

type endpointSettings struct {
	MinimumCU            float64 `json:"autoscaling_limit_min_cu"`
	MaximumCU            float64 `json:"autoscaling_limit_max_cu"`
	SuspendTimeoutSecond int64   `json:"suspend_timeout_seconds"`
}

type projectSettings struct {
	Quota struct {
		LogicalSizeBytes *int64 `json:"logical_size_bytes"`
	} `json:"quota"`
}

type project struct {
	ID                      string           `json:"id"`
	CreatedAt               string           `json:"created_at"`
	OrganizationID          string           `json:"org_id"`
	Name                    string           `json:"name"`
	RegionID                string           `json:"region_id"`
	PostgresMajor           int              `json:"pg_version"`
	HistoryRetentionSeconds int64            `json:"history_retention_seconds"`
	DefaultEndpointSettings endpointSettings `json:"default_endpoint_settings"`
	Settings                projectSettings  `json:"settings"`
}

type operation struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	ProjectID  string `json:"project_id"`
	BranchID   string `json:"branch_id"`
	EndpointID string `json:"endpoint_id"`
	Action     string `json:"action"`
	CreatedAt  string `json:"created_at"`
}

type branch struct {
	ID              string `json:"id"`
	ProjectID       string `json:"project_id"`
	Name            string `json:"name"`
	ParentID        string `json:"parent_id"`
	ParentTimestamp string `json:"parent_timestamp"`
	ParentLSN       string `json:"parent_lsn"`
	InitSource      string `json:"init_source"`
	CurrentState    string `json:"current_state"`
	PendingState    string `json:"pending_state"`
	RestoreStatus   string `json:"restore_status"`
	RestoredFrom    string `json:"restored_from"`
	RestoredAs      string `json:"restored_as"`
	CreatedAt       string `json:"created_at"`
	Default         bool   `json:"default"`
	// LogicalSize is the branch's current logical size in bytes, which
	// settings.quota.logical_size_bytes limits.
	LogicalSize *int64 `json:"logical_size"`
}

type endpoint struct {
	ID                   string  `json:"id"`
	Name                 string  `json:"name"`
	CreatedAt            string  `json:"created_at"`
	ProjectID            string  `json:"project_id"`
	RegionID             string  `json:"region_id"`
	BranchID             string  `json:"branch_id"`
	Host                 string  `json:"host"`
	Type                 string  `json:"type"`
	CurrentState         string  `json:"current_state"`
	PendingState         string  `json:"pending_state"`
	Disabled             *bool   `json:"disabled"`
	PasswordlessAccess   *bool   `json:"passwordless_access"`
	MinimumCU            float64 `json:"autoscaling_limit_min_cu"`
	MaximumCU            float64 `json:"autoscaling_limit_max_cu"`
	SuspendTimeoutSecond int64   `json:"suspend_timeout_seconds"`
}

func (e endpoint) endpointSettings() endpointSettings {
	return endpointSettings{MinimumCU: e.MinimumCU, MaximumCU: e.MaximumCU, SuspendTimeoutSecond: e.SuspendTimeoutSecond}
}

type projectResponse struct {
	Project project `json:"project"`
}

type projectsResponse struct {
	Projects              []project `json:"projects"`
	UnavailableProjectIDs []string  `json:"unavailable_project_ids,omitempty"`
	Pagination            struct {
		Cursor string `json:"cursor"`
	} `json:"pagination"`
}

type branchesResponse struct {
	Branches []branch `json:"branches"`
}

type createBranchRequest struct {
	Endpoints []createBranchEndpoint `json:"endpoints,omitempty"`
	Branch    struct {
		Name            string `json:"name"`
		ParentID        string `json:"parent_id"`
		ParentTimestamp string `json:"parent_timestamp,omitempty"`
		ParentLSN       string `json:"parent_lsn,omitempty"`
		InitSource      string `json:"init_source"`
	} `json:"branch"`
}

type createBranchEndpoint struct {
	Type string `json:"type"`
	endpointSettings
}

type createdBranchResponse struct {
	Branch     branch      `json:"branch"`
	Endpoints  []endpoint  `json:"endpoints"`
	Operations []operation `json:"operations"`
}

type endpointsResponse struct {
	Endpoints []endpoint `json:"endpoints"`
}

type operationsResponse struct {
	Operations []operation `json:"operations"`
	Pagination struct {
		Cursor string `json:"cursor"`
	} `json:"pagination"`
}

type createProjectRequest struct {
	Project struct {
		Name                    string           `json:"name"`
		OrganizationID          string           `json:"org_id"`
		RegionID                string           `json:"region_id"`
		PostgresMajor           int              `json:"pg_version"`
		StorePasswords          bool             `json:"store_passwords"`
		HistoryRetentionSeconds int64            `json:"history_retention_seconds"`
		DefaultEndpointSettings endpointSettings `json:"default_endpoint_settings"`
		Settings                projectSettings  `json:"settings"`
		Branch                  struct {
			Name         string `json:"name"`
			RoleName     string `json:"role_name"`
			DatabaseName string `json:"database_name"`
		} `json:"branch"`
	} `json:"project"`
}

type createdProjectResponse struct {
	Project    project     `json:"project"`
	Operations []operation `json:"operations"`
}

func (p *Provider) Capabilities() managedpostgres.Capabilities {
	access := []managedpostgres.CredentialAccess{managedpostgres.CredentialReadWrite, managedpostgres.CredentialReadOnly, managedpostgres.CredentialMigration}
	if p.sessionEnabled {
		access = append(access, managedpostgres.CredentialSession)
	}
	if p.dataAPIEnabled {
		access = append(access, managedpostgres.CredentialDataAPI)
	}
	if p.authEnabled {
		access = append(access, managedpostgres.CredentialAuth)
	}
	return managedpostgres.Capabilities{
		// PostgreSQL 14 reached upstream end of life in November 2026 and is
		// not offered at all (owner, 2026-11-12); Neon has no in-place major
		// upgrade.
		PostgresMajors:               []int{15, 16, 17, 18},
		ServiceClasses:               []managedpostgres.ServiceClass{managedpostgres.ClassDevelopment, managedpostgres.ClassBurstable, managedpostgres.ClassProduction},
		Availability:                 []managedpostgres.Availability{managedpostgres.AvailabilitySingleZone},
		CredentialAccess:             access,
		ClassResize:                  true,
		ScaleToZeroUpdate:            true,
		ScaleToZero:                  true,
		PooledConnections:            true,
		PointInTimeRestore:           p.maxRestoreWindow > 0,
		RestoreUsageIncludedInSource: p.maxRestoreWindow > 0,
		MaxRestoreWindowSeconds:      p.maxRestoreWindow,
		MaxStorageBytes:              p.maxStorageBytes,
		UsageMeters: []managedpostgres.Meter{
			managedpostgres.MeterComputeUnitSeconds,
			managedpostgres.MeterStorageByteSeconds,
			managedpostgres.MeterHistoryByteSeconds,
			managedpostgres.MeterSnapshotByteSeconds,
			managedpostgres.MeterEgressBytes,
		},
	}
}

func (p *Provider) Provision(ctx context.Context, request managedpostgres.ProvisionRequest) (managedpostgres.ObservedDatabase, error) {
	if request.ResourceID == "" || len(request.ResourceID) > 255 || request.IdempotencyKey == "" || len(request.IdempotencyKey) > 255 {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	if err := p.Capabilities().Supports(request.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	name := p.projectName(request.ResourceID)
	existingID, err := p.findProject(ctx, name)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	if existingID != "" {
		return p.Inspect(ctx, existingID)
	}

	payload := p.projectPayload(name, request.Spec)
	var created createdProjectResponse
	if err := p.doJSON(ctx, http.MethodPost, "/projects", nil, payload, &created, http.StatusCreated); err != nil {
		// A successful create can lose its response. While the provider
		// context still has budget, discover the deterministic name once so
		// the caller can persist the opaque ID immediately. There is no
		// second POST here.
		if errors.Is(err, managedpostgres.ErrUnavailable) && ctx.Err() == nil {
			recoveredID, recoveryErr := p.findProject(ctx, name)
			if recoveryErr != nil {
				return managedpostgres.ObservedDatabase{}, recoveryErr
			}
			if recoveredID != "" {
				return managedpostgres.ObservedDatabase{
					ProviderResourceID: recoveredID,
					Status:             managedpostgres.ProviderStatusPending,
					Spec:               request.Spec,
				}, nil
			}
		}
		return managedpostgres.ObservedDatabase{}, err
	}
	if !validProviderID.MatchString(created.Project.ID) || created.Project.Name != name {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	// Always persist the accepted upstream ID before polling. A later
	// reconcile uses Inspect and never repeats Neon's non-idempotent POST.
	return managedpostgres.ObservedDatabase{
		ProviderResourceID: created.Project.ID,
		Status:             managedpostgres.ProviderStatusPending,
		Spec:               request.Spec,
	}, nil
}

func (p *Provider) Restore(ctx context.Context, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	return p.RestoreWithCreationReceipt(ctx, request, nil, nil)
}

func (p *Provider) RestoreWithCreationReceipt(ctx context.Context, request managedpostgres.RestoreRequest, accepted *managedpostgres.CreationAcknowledgement, record managedpostgres.CreationRecorder) (managedpostgres.ObservedDatabase, error) {
	return p.RestoreWithDeferredAccounting(ctx, request, accepted, record, nil)
}

// RestoreWithDeferredAccounting makes only read-only Neon calls (find the
// branch, map the point) before it adopts or creates the target, and calls
// beginAccounting, when set, immediately before either
// (managedpostgres.DeferredRestoreAccounting). Mapping an archived source may
// start the source's own compute (wakeArchivedSource), as the mapping's
// connection to it would: that touches no target, so it needs no reservation.
func (p *Provider) RestoreWithDeferredAccounting(ctx context.Context, request managedpostgres.RestoreRequest, accepted *managedpostgres.CreationAcknowledgement, record managedpostgres.CreationRecorder, beginAccounting managedpostgres.AccountingHook) (managedpostgres.ObservedDatabase, error) {
	if beginAccounting == nil {
		beginAccounting = func(context.Context) error { return nil }
	}
	if p == nil {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
	}
	if request.ResourceID == "" || len(request.ResourceID) > 255 || request.SourceResourceID == "" || len(request.SourceResourceID) > 255 || request.IdempotencyKey == "" || len(request.IdempotencyKey) > 255 || request.PointInTime.IsZero() {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	if err := p.Capabilities().Supports(request.Spec); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	source, err := parseResourceRef(request.SourceResourceID)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	parentID := source.branchID
	if parentID == "" {
		record = nil
	} // legacy project selectors cannot establish exact-source custody
	if parentID == "" {
		parentID, err = p.defaultBranch(ctx, source.projectID)
		if err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
	}
	branchName := p.restoreBranchName(request.ResourceID)
	if accepted != nil {
		// A recorded acknowledgement means an earlier pass already committed
		// the obligation; committing again is idempotent.
		if err := beginAccounting(ctx); err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
		target, err := p.readRestoreCreation(ctx, request, *accepted)
		if errors.Is(err, managedpostgres.ErrNotFound) {
			err = managedpostgres.ErrUnavailable
		}
		if err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
		return p.awaitRestoredBranch(ctx, source.projectID, parentID, branchName, target, request)
	}
	findStarted := time.Now()
	existing, err := p.findBranch(ctx, source.projectID, branchName)
	managedpostgres.TimeStage(ctx, "neon_find_branch", findStarted)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	if existing.ID != "" {
		if err := beginAccounting(ctx); err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
		return p.awaitRestoredBranch(ctx, source.projectID, parentID, branchName, existing, request)
	}
	payload := createBranchRequest{}
	payload.Branch.Name = branchName
	payload.Branch.ParentID = parentID
	payload.Branch.InitSource = "parent-data"
	// An exact source's target forks at the LSN an independent historical
	// connection maps the requested point to (ADR-1259 amendment 2026-11-29).
	// That mapping is ADR-677's proof, taken before the fork: Neon maps a
	// timestamp to the WAL head of the moment, so a mapping taken after a
	// timestamp fork can drift past the fork's LSN, and on an idle source
	// the proof then never matches.
	resolvedLSN := ""
	if p.historicalPoints != nil && source.branchID != "" {
		// The same deadline as every mapping after a fork: a historical host
		// that is slow to wake fails this pass as unavailable, to be retried.
		mapContext, cancel := context.WithTimeout(ctx, restoreLineageTimeout)
		mapStarted := time.Now()
		mapped, err := p.historicalPointLSN(mapContext, resourceRef{projectID: source.projectID, branchID: parentID}, request.PointInTime, true)
		managedpostgres.TimeStage(ctx, "neon_map_point", mapStarted)
		// Read before cancel(), which sets Err on every context: checked
		// after it, any failure read as a timeout and hid its own cause
		// (prod 2026-12-16, an archived source branch).
		timedOut := errors.Is(mapContext.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			if timedOut && ctx.Err() == nil {
				err = managedpostgres.Reasonf(managedpostgres.ErrUnavailable, "historical point: mapping before the fork timed out")
			}
			return managedpostgres.ObservedDatabase{}, err
		}
		lsn, err := parseLSN(mapped)
		if err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
		resolvedLSN = formatLSN(lsn)
		payload.Branch.ParentLSN = resolvedLSN
	} else {
		payload.Branch.ParentTimestamp = request.PointInTime.UTC().Format(time.RFC3339Nano)
	}
	// Branch endpoints otherwise inherit today's project defaults. Those can
	// differ from the immutable configuration selected for an environment clone.
	payload.Endpoints = []createBranchEndpoint{{Type: "read_write", endpointSettings: p.endpointSettingsForSpec(request.Spec)}}
	// The first provider mutation: commit the obligation before it, under
	// the lease, so a lost reply still leaves an accountable reservation.
	if err := beginAccounting(ctx); err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	var created createdBranchResponse
	path := "/projects/" + url.PathEscape(source.projectID) + "/branches"
	createStarted := time.Now()
	err = p.doJSON(ctx, http.MethodPost, path, nil, payload, &created, http.StatusCreated)
	managedpostgres.TimeStage(ctx, "neon_create_branch", createStarted)
	if err != nil {
		if errors.Is(err, managedpostgres.ErrUnavailable) && ctx.Err() == nil {
			recovered, recoveryErr := p.findBranch(ctx, source.projectID, branchName)
			if recoveryErr != nil {
				return managedpostgres.ObservedDatabase{}, recoveryErr
			}
			if recovered.ID != "" {
				return p.awaitRestoredBranchWithCreation(ctx, source.projectID, parentID, branchName, recovered, request, nil, resolvedLSN)
			}
		}
		return managedpostgres.ObservedDatabase{}, err
	}
	return p.awaitRestoredBranchWithCreation(ctx, source.projectID, parentID, branchName, created.Branch, request, record, resolvedLSN)
}

func (p *Provider) Inspect(ctx context.Context, providerResourceID string) (managedpostgres.ObservedDatabase, error) {
	return p.inspect(ctx, providerResourceID, nil)
}

func (p *Provider) InspectRestore(ctx context.Context, providerResourceID string, request managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	target, err := parseResourceRef(providerResourceID)
	source, sourceErr := parseResourceRef(request.SourceResourceID)
	if err != nil || sourceErr != nil || target.branchID == "" || source.branchID == "" ||
		target.projectID != source.projectID || target.branchID == source.branchID || request.ResourceID == "" ||
		len(request.ResourceID) > 255 || request.PointInTime.IsZero() || request.PointInTime.After(p.now()) {
		return managedpostgres.ObservedDatabase{}, managedpostgres.ErrInvalid
	}
	return p.inspect(ctx, providerResourceID, &request)
}

func (p *Provider) inspect(ctx context.Context, providerResourceID string, restore *managedpostgres.RestoreRequest) (managedpostgres.ObservedDatabase, error) {
	ref, err := parseResourceRef(providerResourceID)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	metadataStarted := time.Now()
	metadata, err := p.readDatabaseMetadata(ctx, ref, true)
	managedpostgres.TimeStage(ctx, "neon_inspect_metadata", metadataStarted)
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	selectedBranch, primaryEndpoint, resourcesReady := selectBranch(metadata.branches.Branches, metadata.endpoints.Endpoints, ref.branchID)
	status := operationStatus(metadata.operations.Operations, resourcesReady)
	observedComputeState := computeState(primaryEndpoint.CurrentState)
	observedSpec := p.observedSpec(metadata.project.Project, primaryEndpoint)
	if selectedBranch.ID == "" {
		status = managedpostgres.ProviderStatusPending
	}
	lineage, err := observedBranchLineage(ref.projectID, selectedBranch)
	var verification *managedpostgres.RestoreVerification
	if restore != nil {
		source, _ := parseResourceRef(restore.SourceResourceID)
		verified, verifyErr := p.verifyRestoredBranch(ctx, ref.projectID, source.branchID, p.restoreBranchName(restore.ResourceID), selectedBranch, *restore)
		lineage, verification, err = verified.RestoreLineage, verified.RestoreVerification, verifyErr
	}
	if err != nil {
		return managedpostgres.ObservedDatabase{}, err
	}
	dataID := ""
	if selectedBranch.ID != "" {
		if !validProviderID.MatchString(selectedBranch.ID) || selectedBranch.ProjectID != "" && selectedBranch.ProjectID != ref.projectID {
			return managedpostgres.ObservedDatabase{}, managedpostgres.ErrUnavailable
		}
		dataID = (resourceRef{projectID: ref.projectID, branchID: selectedBranch.ID}).String()
	}
	// A held database's endpoint is disabled (the delete grace period, or the
	// compute cap sweep holding it at its ceiling) and refuses every
	// connection, so the inherited-login restriction cannot run and nothing
	// can log in to need it. Report the endpoint's own state instead of
	// failing: the cap qualification of 2026-11-22 saw Inspect answer
	// unavailable for a held database until its hold was released, and the
	// next Inspect after a release restricts again before anyone connects.
	if ref.branchID != "" && status == managedpostgres.ProviderStatusReady && !endpointDisabled(primaryEndpoint) {
		owner, err := p.ownerCredentials(ctx, ref.projectID, ref.branchID)
		if err != nil {
			return managedpostgres.ObservedDatabase{}, err
		}
		role := p.credentialRole(managedpostgres.CredentialRequest{ProviderResourceID: providerResourceID, Access: managedpostgres.CredentialReadWrite})
		restrictStarted := time.Now()
		err = p.roles.RestrictInherited(ctx, owner, role.scope)
		managedpostgres.TimeStage(ctx, "neon_restrict_inherited", restrictStarted)
		if err != nil {
			return managedpostgres.ObservedDatabase{}, credentialSQLError(err)
		}
		observedComputeState = managedpostgres.ComputeStateActive
	}
	return managedpostgres.ObservedDatabase{ProviderResourceID: providerResourceID, DataResourceID: dataID, Status: status, ComputeState: observedComputeState,
		Spec: observedSpec, RestoreLineage: lineage, RestoreVerification: verification}, nil
}

// ProbeScaleToZero is used only by the isolated operator qualification run.
// It proves the configured endpoint actually suspends and wakes; lifecycle
// routine source lifecycle reconciliation never opens customer connections.
func (p *Provider) ProbeScaleToZero(ctx context.Context, providerResourceID string, material managedpostgres.CredentialMaterial) (managedpostgres.ScaleToZeroProbeResult, error) {
	dsn, err := probeDSN(material)
	if err != nil {
		return managedpostgres.ScaleToZeroProbeResult{}, err
	}
	if err := probeQuery(ctx, dsn); err != nil {
		return managedpostgres.ScaleToZeroProbeResult{}, err
	}
	for {
		observed, inspectErr := p.Inspect(ctx, providerResourceID)
		if inspectErr != nil {
			return managedpostgres.ScaleToZeroProbeResult{}, inspectErr
		}
		if observed.ComputeState == managedpostgres.ComputeStateSuspended {
			break
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return managedpostgres.ScaleToZeroProbeResult{}, ctx.Err()
		case <-timer.C:
		}
	}
	wakeStarted := time.Now()
	if err := probeQuery(ctx, dsn); err != nil {
		return managedpostgres.ScaleToZeroProbeResult{}, err
	}
	return managedpostgres.ScaleToZeroProbeResult{Suspended: true, Resumed: true, WakeLatency: time.Since(wakeStarted)}, nil
}

func probeDSN(material managedpostgres.CredentialMaterial) (string, error) {
	var selected managedpostgres.Endpoint
	for _, endpoint := range material.Endpoints {
		if endpoint.Role == managedpostgres.EndpointDirect {
			selected = endpoint
			break
		}
	}
	if selected.Host == "" {
		for _, endpoint := range material.Endpoints {
			if endpoint.Role == managedpostgres.EndpointPooled {
				selected = endpoint
				break
			}
		}
	}
	if selected.Host == "" || selected.Port == 0 || material.Username == "" || material.Password == "" || material.Database == "" {
		return "", managedpostgres.ErrInvalid
	}
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(material.Username, material.Password),
		Host:   net.JoinHostPort(selected.Host, fmt.Sprintf("%d", selected.Port)),
		Path:   "/" + material.Database,
	}
	// Every connection built here is the platform's own (owner role SQL,
	// probes, qualification), across the public internet to Neon. Neon's
	// connection URI says sslmode=require, which encrypts but checks no
	// certificate, so pin verify-full as the maintenance, copy and pipeline
	// connections do; Neon endpoints carry publicly trusted certificates.
	query := url.Values{"sslmode": {platformTLSMode}}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

// platformTLSMode is the sslmode of every connection Gregale itself opens to
// a Neon endpoint.
const platformTLSMode = "verify-full"

func probeQuery(ctx context.Context, dsn string) error {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	var result int
	return conn.QueryRow(ctx, "SELECT 1").Scan(&result)
}

func computeState(current string) managedpostgres.ComputeState {
	switch strings.ToLower(strings.TrimSpace(current)) {
	case "active":
		return managedpostgres.ComputeStateActive
	case "idle":
		return managedpostgres.ComputeStateSuspended
	case "init", "starting", "resuming", "stopping":
		return managedpostgres.ComputeStateWaking
	default:
		return managedpostgres.ComputeStateUnknown
	}
}

func (p *Provider) Discover(ctx context.Context, request managedpostgres.ResourceDiscoveryRequest) (string, error) {
	if request.ResourceID == "" || len(request.ResourceID) > 255 {
		return "", managedpostgres.ErrInvalid
	}
	if request.RestoreSourceResourceID != "" {
		source, err := parseResourceRef(request.RestoreSourceResourceID)
		if err != nil {
			return "", err
		}
		candidate, err := p.findBranch(ctx, source.projectID, p.restoreBranchName(request.ResourceID))
		if err != nil {
			return "", err
		}
		if candidate.ID == "" {
			return "", managedpostgres.ErrNotFound
		}
		return (resourceRef{projectID: source.projectID, branchID: candidate.ID}).String(), nil
	}
	identity, err := p.findProject(ctx, p.projectName(request.ResourceID))
	if err == nil && identity == "" {
		err = managedpostgres.ErrNotFound
	}
	return identity, err
}

func (p *Provider) Delete(ctx context.Context, request managedpostgres.DeleteRequest) (managedpostgres.DeleteResult, error) {
	if request.IdempotencyKey == "" || (request.ProviderResourceID == "" && request.ResourceID == "") {
		return managedpostgres.DeleteResult{}, managedpostgres.ErrInvalid
	}
	providerResourceID := request.ProviderResourceID
	if providerResourceID == "" {
		if request.RestoreSourceResourceID != "" {
			if request.RestorePointInTime.IsZero() {
				return managedpostgres.DeleteResult{}, managedpostgres.ErrInvalid
			}
			source, sourceErr := parseResourceRef(request.RestoreSourceResourceID)
			if sourceErr != nil {
				return managedpostgres.DeleteResult{}, sourceErr
			}
			candidate, findErr := p.findBranch(ctx, source.projectID, p.restoreBranchName(request.ResourceID))
			if findErr != nil {
				return managedpostgres.DeleteResult{}, findErr
			}
			if candidate.ID == "" {
				return managedpostgres.DeleteResult{Done: true}, nil
			}
			parentID := source.branchID
			if parentID == "" {
				parentID, sourceErr = p.defaultBranch(ctx, source.projectID)
				if sourceErr != nil {
					return managedpostgres.DeleteResult{}, sourceErr
				}
			}
			observed, lineageErr := p.awaitRestoredBranch(ctx, source.projectID, parentID, p.restoreBranchName(request.ResourceID), candidate,
				managedpostgres.RestoreRequest{PointInTime: request.RestorePointInTime})
			if lineageErr != nil {
				return managedpostgres.DeleteResult{}, lineageErr
			}
			providerResourceID = observed.ProviderResourceID
		}
	}
	if providerResourceID == "" {
		if len(request.ResourceID) > 255 {
			return managedpostgres.DeleteResult{}, managedpostgres.ErrInvalid
		}
		var err error
		providerResourceID, err = p.Discover(ctx, managedpostgres.ResourceDiscoveryRequest{
			ResourceID: request.ResourceID, RestoreSourceResourceID: request.RestoreSourceResourceID,
		})
		if errors.Is(err, managedpostgres.ErrNotFound) {
			return managedpostgres.DeleteResult{Done: true}, nil
		}
		if err != nil {
			return managedpostgres.DeleteResult{}, err
		}
	}
	ref, err := parseResourceRef(providerResourceID)
	if err != nil {
		return managedpostgres.DeleteResult{}, err
	}
	path := "/projects/" + url.PathEscape(ref.projectID)
	if ref.branchID != "" {
		path += "/branches/" + url.PathEscape(ref.branchID)
	}
	var response createdBranchResponse
	accepted := []int{http.StatusOK, http.StatusNoContent}
	err = p.doJSON(ctx, http.MethodDelete, path, nil, nil, &response, accepted...)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return managedpostgres.DeleteResult{Done: true}, nil
	}
	if err != nil {
		return managedpostgres.DeleteResult{}, err
	}
	if ref.branchID != "" {
		for _, op := range response.Operations {
			if op.Status == "error" || op.Status == "cancelled" {
				return managedpostgres.DeleteResult{}, managedpostgres.ErrUnavailable
			}
		}
		for _, op := range response.Operations {
			if op.ID == "" || !operationFinished(op.Status) {
				return managedpostgres.DeleteResult{Done: false}, nil
			}
		}
		if len(response.Operations) == 0 {
			// An accepted request alone is not evidence that the branch has
			// disappeared. Confirm synchronous/empty-operation responses.
			var remaining createdBranchResponse
			err := p.doJSON(ctx, http.MethodGet, path, nil, nil, &remaining, http.StatusOK)
			if errors.Is(err, managedpostgres.ErrNotFound) {
				return managedpostgres.DeleteResult{Done: true}, nil
			}
			return managedpostgres.DeleteResult{Done: false}, err
		}
	}
	return managedpostgres.DeleteResult{Done: true}, nil
}

func (p *Provider) projectPayload(name string, spec managedpostgres.Spec) createProjectRequest {
	var request createProjectRequest
	request.Project.Name = name
	request.Project.OrganizationID = p.organizationID
	request.Project.RegionID = p.regionID
	request.Project.PostgresMajor = spec.PostgresMajor
	request.Project.StorePasswords = true
	request.Project.HistoryRetentionSeconds = spec.RestoreWindowSeconds
	request.Project.DefaultEndpointSettings = p.endpointSettingsForSpec(spec)
	request.Project.Settings.Quota.LogicalSizeBytes = &spec.StorageLimitBytes
	request.Project.Branch.Name = "production"
	request.Project.Branch.RoleName = ownerLogin
	request.Project.Branch.DatabaseName = p.databaseName
	return request
}

var _ managedpostgres.SuspendTimeoutSetter = (*Provider)(nil)

// SetSuspendTimeout implements managedpostgres.SuspendTimeoutSetter.
func (p *Provider) SetSuspendTimeout(seconds int64) {
	p.suspendTimeout.Store(seconds)
}

func (p *Provider) suspendTimeoutSeconds() int64 {
	if seconds := p.suspendTimeout.Load(); seconds > 0 {
		return seconds
	}
	return managedpostgres.DefaultSuspendTimeoutSeconds
}

// endpointSettingsForSpec is the compute a spec asks for now. A scale-to-zero
// endpoint's timeout follows the live setting, so an existing endpoint is
// compared with sameEndpointSettings, not ==.
func (p *Provider) endpointSettingsForSpec(spec managedpostgres.Spec) endpointSettings {
	profile := profiles[spec.Class]
	suspendTimeout := int64(-1)
	if spec.ScaleToZero {
		suspendTimeout = p.suspendTimeoutSeconds()
	}
	return endpointSettings{MinimumCU: profile.minimumCU, MaximumCU: profile.maximumCU, SuspendTimeoutSecond: suspendTimeout}
}

// sameEndpointSettings compares sizes by the class they map to (an accepted
// range is its class's; sizes of no class must be equal) and the suspend timeout only as scale-to-zero or
// always-on (-1): the timeout of a scale-to-zero endpoint moves with the
// operator setting and is not drift.
func sameEndpointSettings(actual, want endpointSettings) bool {
	class := classForSize(want.MinimumCU, want.MaximumCU)
	sameSize := classForSize(actual.MinimumCU, actual.MaximumCU) == class
	if class == "" {
		sameSize = actual.MinimumCU == want.MinimumCU && actual.MaximumCU == want.MaximumCU
	}
	return sameSize && sameSuspendPolicy(actual.SuspendTimeoutSecond, want.SuspendTimeoutSecond)
}

func sameSuspendPolicy(actual, want int64) bool {
	return (actual == -1) == (want == -1)
}

func (p *Provider) projectName(resourceID string) string {
	sum := sha256.Sum256([]byte(p.organizationID + "\x00" + resourceID))
	return "gregale-" + hex.EncodeToString(sum[:20])
}

func (p *Provider) restoreBranchName(resourceID string) string {
	sum := sha256.Sum256([]byte(p.organizationID + "\x00restore\x00" + resourceID))
	return "gregale-restore-" + hex.EncodeToString(sum[:16])
}

func (p *Provider) findBranch(ctx context.Context, projectID, name string) (branch, error) {
	actual, err := p.findOwnedBranch(ctx, projectID, "", name)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		// Preserve the ordinary restore/discovery seam's absence convention.
		return branch{}, nil
	}
	return actual, err
}

func (p *Provider) findProject(ctx context.Context, name string) (string, error) {
	cursor := ""
	match := ""
	seenCursors := map[string]bool{}
	for page := 0; page < maximumProjectSearchPages; page++ {
		query := url.Values{"limit": {"400"}, "search": {name}, "org_id": {p.organizationID}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		var response projectsResponse
		if err := p.doJSON(ctx, http.MethodGet, "/projects", query, nil, &response, http.StatusOK); err != nil {
			return "", err
		}
		if response.Projects == nil || len(response.UnavailableProjectIDs) > 0 {
			return "", managedpostgres.ErrUnavailable
		}
		for _, candidate := range response.Projects {
			if candidate.Name != name {
				continue
			}
			if match != "" || !validProviderID.MatchString(candidate.ID) {
				return "", managedpostgres.ErrConflict
			}
			match = candidate.ID
		}
		if len(response.Projects) == 0 || response.Pagination.Cursor == "" {
			return match, nil
		}
		if seenCursors[response.Pagination.Cursor] {
			return "", managedpostgres.ErrUnavailable
		}
		cursor = response.Pagination.Cursor
		seenCursors[cursor] = true
	}
	return "", managedpostgres.ErrUnavailable
}

func selectBranch(branches []branch, endpoints []endpoint, branchID string) (branch, endpoint, bool) {
	var primaryBranch branch
	for _, candidate := range branches {
		if (branchID == "" && !candidate.Default) || (branchID != "" && candidate.ID != branchID) {
			continue
		}
		if primaryBranch.ID != "" {
			return branch{}, endpoint{}, false
		}
		primaryBranch = candidate
	}
	var primaryEndpoint endpoint
	for _, candidate := range endpoints {
		if candidate.BranchID != primaryBranch.ID || candidate.Type != "read_write" {
			continue
		}
		if primaryEndpoint.ID != "" {
			return primaryBranch, endpoint{}, false
		}
		primaryEndpoint = candidate
	}
	branchReady := primaryBranch.CurrentState == "ready"
	endpointReady := primaryEndpoint.CurrentState == "active" || primaryEndpoint.CurrentState == "idle"
	return primaryBranch, primaryEndpoint, branchReady && endpointReady
}

func operationStatus(operations []operation, resourcesReady bool) managedpostgres.ProviderStatus {
	pending := false
	terminalFailure := false
	for _, candidate := range operations {
		switch candidate.Status {
		case "finished", "skipped":
		case "error", "cancelled":
			terminalFailure = true
		default:
			pending = true
		}
	}
	if resourcesReady && !pending {
		return managedpostgres.ProviderStatusReady
	}
	if terminalFailure && !resourcesReady && !pending {
		return managedpostgres.ProviderStatusFailed
	}
	return managedpostgres.ProviderStatusPending
}

func (p *Provider) observedSpec(project project, primary endpoint) managedpostgres.Spec {
	storageLimit := int64(-1)
	if project.Settings.Quota.LogicalSizeBytes != nil {
		storageLimit = *project.Settings.Quota.LogicalSizeBytes
	}
	observed := managedpostgres.Spec{
		Region:               p.logicalRegion,
		PostgresMajor:        project.PostgresMajor,
		Availability:         managedpostgres.AvailabilitySingleZone,
		ScaleToZero:          primary.SuspendTimeoutSecond != -1,
		StorageLimitBytes:    storageLimit,
		RestoreWindowSeconds: project.HistoryRetentionSeconds,
	}
	if project.RegionID != p.regionID {
		observed.Region = ""
	}
	observed.Class = classForSize(primary.MinimumCU, primary.MaximumCU)
	return observed
}

// classForSize maps an endpoint's autoscaling range to its service class:
// the provisioned profiles, then the accepted ones, so an endpoint at a range
// another release provisions keeps its class instead of reading as drift.
func classForSize(minimumCU, maximumCU float64) managedpostgres.ServiceClass {
	for _, table := range []map[managedpostgres.ServiceClass]classProfile{profiles, acceptedProfiles} {
		for class, profile := range table {
			if closeFloat(minimumCU, profile.minimumCU) && closeFloat(maximumCU, profile.maximumCU) {
				return class
			}
		}
	}
	return ""
}

func closeFloat(left, right float64) bool {
	return math.Abs(left-right) < 0.000001
}
