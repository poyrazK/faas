package neon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type roleResponse struct {
	Role struct {
		Name string `json:"name"`
	} `json:"role"`
	Operations []operation `json:"operations"`
}

func (p *Provider) IssueBoundedCredentials(ctx context.Context, request managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	if request.ConnectionLimit < 1 || request.ConnectionLimit > api.DataPipelineAuthBindingConnections {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrInvalid
	}
	return p.IssueCredentials(ctx, request)
}

type connectionURIResponse struct {
	URI string `json:"uri"`
}

type parsedConnection struct {
	username string
	password string
	database string
	tlsMode  string
	host     string
	port     uint16
}

func (p *Provider) IssueCredentials(ctx context.Context, request managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	if err := validateCredentialRequest(request); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	if !request.Access.Known() {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
	}
	if request.Access == managedpostgres.CredentialDataAPI && !p.dataAPIEnabled || request.Access == managedpostgres.CredentialAuth && !p.authEnabled {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnsupported
	}
	ref, err := parseResourceRef(request.ProviderResourceID)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	branchID := ref.branchID
	if branchID == "" {
		branchID, err = p.defaultBranch(ctx, ref.projectID)
	}
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	role := p.credentialRole(request)
	started := time.Now()
	owner, err := p.ownerCredentials(ctx, ref.projectID, branchID)
	managedpostgres.TimeStage(ctx, "owner_uri", started)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	started = time.Now()
	err = p.roles.Ensure(ctx, owner, role)
	managedpostgres.TimeStage(ctx, "role_ensure", started)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, credentialSQLError(err)
	}
	defer managedpostgres.TimeStage(ctx, "connection_uris", time.Now())
	return p.credentialMaterial(ctx, ref.projectID, branchID, role.name, request.Access)
}

func (p *Provider) RevokeCredentials(ctx context.Context, request managedpostgres.CredentialRequest) error {
	if err := validateCredentialRequest(request); err != nil {
		return err
	}
	ref, err := parseResourceRef(request.ProviderResourceID)
	if err != nil {
		return err
	}
	branchID := ref.branchID
	if branchID == "" {
		branchID, err = p.defaultBranch(ctx, ref.projectID)
	}
	if err != nil {
		if errors.Is(err, managedpostgres.ErrNotFound) {
			return nil
		}
		return err
	}
	owner, err := p.ownerCredentials(ctx, ref.projectID, branchID)
	if err != nil {
		return err
	}
	if err := p.revokeCredentialIdentity(ctx, owner, ref.projectID, branchID, request); err != nil {
		return err
	}
	if ref.branchID != "" {
		// A verified dataset backfill changes the request's selector, but
		// credentials issued before it still use the project-scoped names.
		// Retire those aliases on this same branch; never resolve its default.
		request.ProviderResourceID = ref.projectID
		return p.revokeCredentialIdentity(ctx, owner, ref.projectID, branchID, request)
	}
	return nil
}

func (p *Provider) revokeCredentialIdentity(ctx context.Context, owner managedpostgres.CredentialMaterial, projectID, branchID string, request managedpostgres.CredentialRequest) error {
	if err := p.roles.Revoke(ctx, owner, p.credentialRole(request)); err != nil {
		return credentialSQLError(err)
	}
	// Previous preview releases created a deterministic API administrator role
	// for this identity. Its retirement remains recoverable after upgrading.
	legacy := p.roleName(request.ProviderResourceID, request.IdentityKey)
	path := "/projects/" + url.PathEscape(projectID) + "/branches/" + url.PathEscape(branchID) + "/roles/" + url.PathEscape(legacy)
	var response roleResponse
	err := p.doJSON(ctx, http.MethodDelete, path, nil, nil, &response, http.StatusOK, http.StatusNoContent)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.waitForOperations(ctx, projectID, response.Operations)
}

// Owner credentials are control-plane only and never reach CredentialSink.
func (p *Provider) ownerCredentials(ctx context.Context, projectID, branchID string) (managedpostgres.CredentialMaterial, error) {
	var response connectionURIResponse
	if err := p.connectionURI(ctx, projectID, branchID, ownerLogin, false, &response); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	parsed, err := parseConnectionURI(response.URI)
	if err != nil || parsed.username != ownerLogin || parsed.database != p.databaseName {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
	}
	return managedpostgres.CredentialMaterial{ProviderIdentityID: ownerLogin, Username: parsed.username, Password: parsed.password,
		Database: parsed.database, TLSMode: platformTLSMode, Endpoints: []managedpostgres.Endpoint{{Role: managedpostgres.EndpointDirect, Host: parsed.host, Port: parsed.port}}}, nil
}

func validateCredentialRequest(request managedpostgres.CredentialRequest) error {
	if request.ConnectionLimit < 0 || request.ConnectionLimit > api.DataPipelineAuthBindingConnections {
		return managedpostgres.ErrInvalid
	}
	if request.BindingID != "" {
		id, err := uuid.Parse(request.BindingID)
		if err != nil || id == uuid.Nil || id.String() != request.BindingID {
			return managedpostgres.ErrInvalid
		}
	}
	if _, err := parseResourceRef(request.ProviderResourceID); err != nil || request.IdentityKey == "" || len(request.IdentityKey) > 1024 || request.IdempotencyKey == "" || len(request.IdempotencyKey) > 255 {
		return managedpostgres.ErrInvalid
	}
	if !request.Access.Known() {
		return managedpostgres.ErrInvalid
	}
	return nil
}

func (p *Provider) defaultBranch(ctx context.Context, projectID string) (string, error) {
	branches, err := p.listProjectBranches(ctx, projectID, "")
	if err != nil {
		if errors.Is(err, managedpostgres.ErrConflict) {
			err = managedpostgres.ErrUnavailable
		}
		return "", err
	}
	branchID := ""
	for _, candidate := range branches {
		if !candidate.Default {
			continue
		}
		if branchID != "" || !validProviderID.MatchString(candidate.ID) {
			return "", managedpostgres.ErrUnavailable
		}
		branchID = candidate.ID
	}
	if branchID == "" {
		return "", managedpostgres.ErrUnavailable
	}
	return branchID, nil
}

func (p *Provider) waitForOperations(ctx context.Context, projectID string, operations []operation) error {
	for _, initial := range operations {
		current := initial
		if current.ID == "" {
			return managedpostgres.ErrUnavailable
		}
		for !operationFinished(current.Status) {
			if current.Status == "error" || current.Status == "cancelled" {
				return managedpostgres.ErrUnavailable
			}
			timer := time.NewTimer(p.credentialPollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			path := "/projects/" + url.PathEscape(projectID) + "/operations/" + url.PathEscape(current.ID)
			var response struct {
				Operation operation `json:"operation"`
			}
			if err := p.doJSON(ctx, http.MethodGet, path, nil, nil, &response, http.StatusOK); err != nil {
				return err
			}
			current = response.Operation
		}
	}
	return nil
}

func operationFinished(status string) bool {
	return status == "finished" || status == "skipped"
}

func (p *Provider) credentialMaterial(ctx context.Context, projectID, branchID, roleName string, access managedpostgres.CredentialAccess) (managedpostgres.CredentialMaterial, error) {
	var directResponse connectionURIResponse
	var pooledResponse connectionURIResponse
	// Migration and auth logins run DDL and rely on the role's session
	// defaults (SET role, search_path), so they never use the pooler.
	if access.DirectOnly() {
		if err := p.connectionURI(ctx, projectID, branchID, roleName, false, &directResponse); err != nil {
			return managedpostgres.CredentialMaterial{}, err
		}
		direct, err := parseConnectionURI(directResponse.URI)
		if err != nil || direct.username != roleName || direct.database != p.databaseName {
			return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
		}
		material := managedpostgres.CredentialMaterial{ProviderIdentityID: roleName, Username: direct.username, Password: direct.password, Database: direct.database, TLSMode: direct.tlsMode, Endpoints: []managedpostgres.Endpoint{{Role: managedpostgres.EndpointDirect, Host: direct.host, Port: direct.port}}}
		if material.Validate() != nil {
			return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
		}
		return material, nil
	}
	group, groupContext := errgroup.WithContext(ctx)
	group.Go(func() error {
		return p.connectionURI(groupContext, projectID, branchID, roleName, false, &directResponse)
	})
	group.Go(func() error {
		return p.connectionURI(groupContext, projectID, branchID, roleName, true, &pooledResponse)
	})
	if err := group.Wait(); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	direct, err := parseConnectionURI(directResponse.URI)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	pooled, err := parseConnectionURI(pooledResponse.URI)
	if err != nil || direct.username != roleName || direct.database != p.databaseName || direct.username != pooled.username || direct.password != pooled.password || direct.database != pooled.database || direct.tlsMode != pooled.tlsMode {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
	}
	material := managedpostgres.CredentialMaterial{
		ProviderIdentityID: roleName,
		Username:           direct.username,
		Password:           direct.password,
		Database:           direct.database,
		TLSMode:            direct.tlsMode,
		Endpoints: []managedpostgres.Endpoint{
			{Role: managedpostgres.EndpointPooled, Host: pooled.host, Port: pooled.port},
			{Role: managedpostgres.EndpointDirect, Host: direct.host, Port: direct.port},
		},
	}
	if err := material.Validate(); err != nil {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
	}
	return material, nil
}

func (p *Provider) connectionURI(ctx context.Context, projectID, branchID, roleName string, pooled bool, response *connectionURIResponse) error {
	return p.connectionURIForDatabase(ctx, projectID, branchID, p.databaseName, roleName, pooled, response)
}

func (p *Provider) connectionURIForDatabase(ctx context.Context, projectID, branchID, databaseName, roleName string, pooled bool, response *connectionURIResponse) error {
	return p.connectionURIForDatabaseEndpoint(ctx, projectID, branchID, "", databaseName, roleName, pooled, response)
}

func (p *Provider) connectionURIForDatabaseEndpoint(ctx context.Context, projectID, branchID, endpointID, databaseName, roleName string, pooled bool, response *connectionURIResponse) error {
	query := url.Values{
		"branch_id":     {branchID},
		"database_name": {databaseName},
		"role_name":     {roleName},
		"pooled":        {strconv.FormatBool(pooled)},
	}
	if endpointID != "" {
		query.Set("endpoint_id", endpointID)
	}
	path := "/projects/" + url.PathEscape(projectID) + "/connection_uri"
	return p.doJSON(ctx, http.MethodGet, path, query, nil, response, http.StatusOK)
}

func parseConnectionURI(value string) (parsedConnection, error) {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.User == nil || parsed.Hostname() == "" || parsed.RawQuery == "" || parsed.Fragment != "" {
		return parsedConnection{}, managedpostgres.ErrUnavailable
	}
	password, ok := parsed.User.Password()
	if !ok || password == "" {
		return parsedConnection{}, managedpostgres.ErrUnavailable
	}
	port := uint64(5432)
	if parsed.Port() != "" {
		port, err = strconv.ParseUint(parsed.Port(), 10, 16)
		if err != nil || port == 0 {
			return parsedConnection{}, managedpostgres.ErrUnavailable
		}
	}
	database, err := url.PathUnescape(strings.TrimPrefix(parsed.EscapedPath(), "/"))
	if err != nil || database == "" || strings.Contains(database, "/") {
		return parsedConnection{}, managedpostgres.ErrUnavailable
	}
	tlsMode := parsed.Query().Get("sslmode")
	if tlsMode != "require" && tlsMode != "verify-ca" && tlsMode != "verify-full" {
		return parsedConnection{}, managedpostgres.ErrUnavailable
	}
	return parsedConnection{
		username: parsed.User.Username(), password: password, database: database,
		tlsMode: tlsMode, host: parsed.Hostname(), port: uint16(port),
	}, nil
}

func (p *Provider) roleName(projectID, identityKey string) string {
	sum := sha256.Sum256([]byte(p.organizationID + "\x00" + projectID + "\x00" + identityKey))
	return "gregale_" + hex.EncodeToString(sum[:20])
}
