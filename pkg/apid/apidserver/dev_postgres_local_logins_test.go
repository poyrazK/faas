package apidserver_test

// adr: 20261203140817

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// A developer session's database hands out local logins for
// `gregale dev --local`: connection URLs returned once, at most
// DevPostgresLocalLoginsPerSession open, revoked by DELETE or with the
// session, and only to the session's own account and workspace.
func TestDevPostgresLocalLogins(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	e := apidserver.SetupSecrets(t, api.PlanPro)
	apidserver.AttachTestManagedPostgres(t, *e.S(), 3)
	const session = "/v1/dev/sessions/compose-app"
	const logins = session + "/postgres/local-logins"
	workspace := strings.Repeat("c", 32)

	// No session yet, then a session without a database.
	if got := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil); got.Code != http.StatusNotFound {
		t.Fatalf("no session: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodPut, session, api.UpsertDevSessionRequest{WorkspaceID: workspace}, nil); got.Code != http.StatusCreated {
		t.Fatalf("create session: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil); got.Code != http.StatusNotFound ||
		!strings.Contains(got.Body.String(), api.CodeDevPostgresNotProvisioned) {
		t.Fatalf("session without a database: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodPut, session, api.UpsertDevSessionRequest{WorkspaceID: workspace, Postgres: &api.DevPostgresRequest{}}, nil); got.Code != http.StatusOK {
		t.Fatalf("add postgres: %d %s", got.Code, got.Body.String())
	}

	var issued []api.DevPostgresLocalLoginResponse
	for range api.DevPostgresLocalLoginsPerSession {
		got := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil)
		if got.Code != http.StatusCreated {
			t.Fatalf("issue: %d %s", got.Code, got.Body.String())
		}
		if got.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("local login response is cacheable")
		}
		var login api.DevPostgresLocalLoginResponse
		if err := json.Unmarshal(got.Body.Bytes(), &login); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(login.DatabaseURL, "postgres") || !strings.HasPrefix(login.MigrationDatabaseURL, "postgres") ||
			login.DatabaseURL == login.MigrationDatabaseURL || login.ExpiresAt.IsZero() {
			t.Fatalf("login = %+v", login)
		}
		issued = append(issued, login)
	}
	over := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil)
	if over.Code != http.StatusConflict || !strings.Contains(over.Body.String(), api.CodeDevPostgresLocalLoginLimit) {
		t.Fatalf("past the limit: %d %s", over.Code, over.Body.String())
	}

	// Another workspace's session does not reach these logins.
	other := strings.Repeat("d", 32)
	if got := e.Do(t, http.MethodPut, session, api.UpsertDevSessionRequest{WorkspaceID: other}, nil); got.Code != http.StatusCreated {
		t.Fatalf("other session: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodDelete, logins+"/"+issued[0].ID+"?workspace_id="+other, nil, nil); got.Code != http.StatusNotFound {
		t.Fatalf("revoke from another session: %d %s", got.Code, got.Body.String())
	}
	// The refused revoke left the login open: the session is still full.
	if got := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil); got.Code != http.StatusConflict {
		t.Fatalf("issue after a refused foreign revoke: %d %s", got.Code, got.Body.String())
	}

	if got := e.Do(t, http.MethodDelete, logins+"/"+issued[0].ID+"?workspace_id="+workspace, nil, nil); got.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodPost, logins, api.DevPostgresLocalLoginRequest{WorkspaceID: workspace}, nil); got.Code != http.StatusCreated {
		t.Fatalf("issue after a revoke: %d %s", got.Code, got.Body.String())
	}
	if got := e.Do(t, http.MethodDelete, session+"?workspace_id="+workspace, nil, nil); got.Code != http.StatusNoContent {
		t.Fatalf("destroy session: %d %s", got.Code, got.Body.String())
	}
}
