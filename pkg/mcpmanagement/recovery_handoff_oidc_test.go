package mcpmanagement

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgejwks"
)

func testRecoveryHandoffOIDC(t *testing.T, f *remoteFixture, r *remoteServer, grant *oauthGrant, parent string, record recoveryHandoffReleaseRecord) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwk := jose.JSONWebKey{Key: key, KeyID: "github-fixture", Algorithm: "RS256", Use: "sig"}
	jwks, err := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{jwk.Public()}})
	if err != nil {
		t.Fatal(err)
	}
	r.recoveryOIDCVerifier, err = newRecoveryHandoffOIDCVerifier(edgejwks.Options{
		HTTPClient: &http.Client{Transport: leaseRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.String() != recoveryGitHubOIDCJWKS {
				t.Errorf("unexpected verification key source %s", req.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(jwks))}, nil
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jwk}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Pause one exchange after assertion verification and before the final mint.
	started, finish := make(chan struct{}), make(chan struct{})
	var block atomic.Bool
	native := grant.client.HTTPClient()
	base := native.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	native.Transport = leaseRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v1/account" && block.CompareAndSwap(true, false) {
			close(started)
			select {
			case <-finish:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return base.RoundTrip(req)
	})
	// Always release the exchange, even on failure.
	var released bool
	defer func() {
		if !released {
			close(finish)
		}
	}()

	const bindingsPath = "/mcp/recovery-handoff-oidc-bindings"
	const exchangePath = "/mcp/recovery-handoff-oidc-exchange"
	post := func(path, bearer string, body any, status int, code string) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		res := f.request(http.MethodPost, path, bytes.NewReader(data), "application/json", bearer)
		defer res.Body.Close()
		result, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: got HTTP %d, want %d (%s)", path, res.StatusCode, status, result)
		}
		if code != "" {
			var fields map[string]json.RawMessage
			if json.Unmarshal(result, &fields) != nil || string(fields["error"]) != `"`+code+`"` || fields["access_token"] != nil {
				t.Fatalf("%s: expected safe failure %s (%s)", path, code, result)
			}
		}
		return result
	}
	input := recoveryHandoffOIDCRequest{Record: record, GitHub: api.HostingOIDCTrustRules{
		RepositoryOwnerID: "123", RepositoryID: "456", Repository: "shop/release",
		Ref: "refs/heads/main", WorkflowRef: "shop/release/.github/workflows/release.yml@refs/heads/main",
		EventName: "workflow_dispatch", Environment: "production",
	}}

	post(bindingsPath, "", input, http.StatusUnauthorized, "invalid_token")
	bad := input
	bad.GitHub.EventName = "pull_request"
	post(bindingsPath, parent, bad, http.StatusBadRequest, "invalid_recovery_oidc_binding")
	bad = input
	bad.Record.OperationID = uuid.NewString()
	post(bindingsPath, parent, bad, http.StatusBadRequest, "recovery_scope_mismatch")

	var binding recoveryHandoffOIDCBindingResponse
	if err := json.Unmarshal(post(bindingsPath, parent, input, http.StatusCreated, ""), &binding); err != nil {
		t.Fatal(err)
	}
	if !validRecoveryHandoffID(binding.BindingID) || binding.Audience != recoveryGitHubAudiencePrefix+binding.BindingID ||
		!binding.ExpiresAt.After(time.Now()) || binding.ExpiresAt.After(grant.accessExpires) {
		t.Fatalf("invalid binding: %+v", binding)
	}
	exchange := recoveryHandoffOIDCExchange{BindingID: binding.BindingID, Record: record}
	assertionExpiry := time.Now().Add(30 * time.Second).Truncate(time.Second)
	identity := func(changeClaim, value, audience string, expiry *jwt.NumericDate) string {
		t.Helper()
		repo := input.GitHub
		claims := map[string]any{
			"repository_owner_id": repo.RepositoryOwnerID, "repository_id": repo.RepositoryID, "repository": repo.Repository,
			"ref": repo.Ref, "workflow_ref": repo.WorkflowRef, "event_name": repo.EventName, "environment": repo.Environment,
			"sha": record.ReviewedCommitSHA,
		}
		if changeClaim != "" {
			claims[changeClaim] = value
		}
		token, err := jwt.Signed(signer).Claims(jwt.Claims{
			Issuer: recoveryGitHubOIDCIssuer, Subject: "repo:shop/release:environment:production",
			Audience: jwt.Audience{audience}, Expiry: expiry,
		}).Claims(claims).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	for _, tc := range []struct {
		claim, value, code string
	}{
		{"repository_id", "789", "recovery_oidc_repository_mismatch"},
		{"repository_owner_id", "789", "recovery_oidc_repository_mismatch"},
		{"repository", "fork/release", "recovery_oidc_repository_mismatch"},
		{"workflow_ref", "shop/release/.github/workflows/other.yml@refs/heads/main", "recovery_oidc_workflow_mismatch"},
		{"sha", strings.Repeat("a", 40), "recovery_oidc_commit_mismatch"},
		{"ref", "refs/heads/another", "recovery_oidc_context_mismatch"},
		{"event_name", "pull_request", "recovery_oidc_context_mismatch"},
		{"environment", "staging", "recovery_oidc_context_mismatch"},
	} {
		post(exchangePath, identity(tc.claim, tc.value, binding.Audience, jwt.NewNumericDate(assertionExpiry)),
			exchange, http.StatusForbidden, tc.code)
	}
	post(exchangePath, identity("", "", recoveryGitHubAudiencePrefix+uuid.NewString(), jwt.NewNumericDate(assertionExpiry)),
		exchange, http.StatusUnauthorized, "recovery_oidc_audience_mismatch")
	post(exchangePath, identity("", "", binding.Audience, nil), exchange, http.StatusUnauthorized, "invalid_recovery_oidc_assertion")
	post(exchangePath, identity("", "", binding.Audience, jwt.NewNumericDate(time.Now().Add(-time.Second))),
		exchange, http.StatusUnauthorized, "invalid_recovery_oidc_assertion")

	assertion := identity("", "", binding.Audience, jwt.NewNumericDate(assertionExpiry))
	header, payload, _ := strings.Cut(assertion, ".")
	payload, signature, _ := strings.Cut(payload, ".")
	badSignature := "A"
	if signature[0] == 'A' {
		badSignature = "B"
	}
	post(exchangePath, header+"."+payload+"."+badSignature+signature[1:], exchange, http.StatusUnauthorized, "invalid_recovery_oidc_assertion")
	wrongRecord := exchange
	wrongRecord.Record.OperationID = uuid.NewString()
	post(exchangePath, assertion, wrongRecord, http.StatusForbidden, "recovery_oidc_record_mismatch")

	var token struct {
		AccessToken string    `json:"access_token"`
		TokenType   string    `json:"token_type"`
		ExpiresAt   time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(post(exchangePath, assertion, exchange, http.StatusCreated, ""), &token); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token.AccessToken, "gmcp_at_") || token.AccessToken == parent || token.TokenType != "Bearer" ||
		!token.ExpiresAt.After(time.Now()) || token.ExpiresAt.After(assertionExpiry) || token.ExpiresAt.After(binding.ExpiresAt) {
		t.Fatal("invalid OIDC-issued recovery credential")
	}
	cs, ctx := f.connect(tokenResponse{AccessToken: token.AccessToken}, "2026-07-28")
	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 1 || tools.Tools[0].Name != projectBackupScheduleRecoveryStatusTool {
		t.Fatalf("OIDC-issued catalog: %v (%v)", tools, err)
	}
	args := map[string]any{
		"project": "shop", "plan_id": record.SchedulePlanID, "database": record.DatabaseID,
		"promotion_plan_id": record.PromotionPlanID, "promotion_environment_id": record.EnvironmentID,
	}
	read := callTool(t, ctx, cs, projectBackupScheduleRecoveryStatusTool, args, false)
	if !strings.Contains(string(read["recovery"]), record.OperationID) {
		t.Fatalf("OIDC-issued recovery differs from the binding: %v", read)
	}
	post(bindingsPath, token.AccessToken, input, http.StatusUnauthorized, "invalid_token")

	bindingPath := bindingsPath + "/" + binding.BindingID
	lifecycle := func(method, path, bearer string, expected int, expectedState, expectedCode string) PostgresRecoveryCIBindingStatus {
		t.Helper()
		res := f.request(method, path, nil, "", bearer)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != expected || res.Header.Get("Cache-Control") != "no-store" ||
			bytes.Contains(data, []byte(parent)) || bytes.Contains(data, []byte(token.AccessToken)) {
			t.Fatalf("%s binding: got HTTP %d, want %d (%v): %s", method, res.StatusCode, expected, err, data)
		}
		if expected != http.StatusOK {
			var problem struct {
				Code string `json:"error"`
			}
			if json.Unmarshal(data, &problem) != nil || problem.Code != expectedCode {
				t.Fatalf("wrong binding failure: %s", data)
			}
			return PostgresRecoveryCIBindingStatus{}
		}
		var out PostgresRecoveryCIBindingStatus
		if json.Unmarshal(data, &out) != nil || out.SchemaVersion != 1 || out.Status != expectedState || out.Code != expectedCode ||
			out.GitHub != input.GitHub || out.OperationID != record.OperationID || out.ReviewedCommitSHA != record.ReviewedCommitSHA ||
			out.Project != "shop" || out.ReleaseRecord == nil || *out.ReleaseRecord != record ||
			out.NextStep == "" || path != bindingsPath+"/"+out.BindingID {
			t.Fatalf("wrong binding response: %s", data)
		}
		return out
	}
	lifecycle(http.MethodGet, bindingPath, parent, http.StatusOK, "active", "recovery_oidc_binding_active")
	lifecycle(http.MethodGet, bindingPath, token.AccessToken, http.StatusUnauthorized, "", "invalid_token")
	lifecycle(http.MethodDelete, bindingPath, token.AccessToken, http.StatusUnauthorized, "", "invalid_token")

	const foreignToken = "gmcp_at_other_connection_same_account"
	r.mu.Lock()
	foreign := *grant
	foreign.id, foreign.accessHash = "another-oauth-connection", tokenHash(foreignToken)
	r.grants[foreign.id], r.access[foreign.accessHash] = &foreign, &foreign
	r.mu.Unlock()
	t.Cleanup(func() {
		r.mu.Lock()
		delete(r.grants, foreign.id)
		delete(r.access, foreign.accessHash)
		r.mu.Unlock()
	})
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		lifecycle(method, bindingPath, foreignToken, http.StatusNotFound, "", "recovery_oidc_binding_not_found")
	}

	// A sibling with the same owner and record keeps its own credentials.
	var sibling recoveryHandoffOIDCBindingResponse
	if err := json.Unmarshal(post(bindingsPath, parent, input, http.StatusCreated, ""), &sibling); err != nil {
		t.Fatal(err)
	}
	siblingExchange := recoveryHandoffOIDCExchange{BindingID: sibling.BindingID, Record: record}
	siblingAssertion := identity("", "", sibling.Audience, jwt.NewNumericDate(assertionExpiry))
	var siblingToken tokenResponse
	if err := json.Unmarshal(post(exchangePath, siblingAssertion, siblingExchange, http.StatusCreated, ""), &siblingToken); err != nil {
		t.Fatal(err)
	}

	data, _ := json.Marshal(exchange)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.server.URL+exchangePath, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+assertion)
	req.Header.Set("Content-Type", "application/json")
	type exchangeResult struct {
		status  int
		problem map[string]json.RawMessage
		err     error
	}
	finished := make(chan exchangeResult, 1)
	block.Store(true)
	go func() {
		response, err := f.client.Do(req)
		if err != nil {
			finished <- exchangeResult{err: err}
			return
		}
		defer response.Body.Close()
		result := exchangeResult{status: response.StatusCode}
		result.err = json.NewDecoder(response.Body).Decode(&result.problem)
		finished <- result
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("exchange never reached parent verification")
	}
	revoked := lifecycle(http.MethodDelete, bindingPath, parent, http.StatusOK, "revoked", "recovery_oidc_binding_revoked")
	if revoked.RevokedAt == nil {
		t.Fatal("revocation omitted its timestamp")
	}
	close(finish)
	released = true
	select {
	case result := <-finished:
		if result.err != nil {
			t.Fatal(result.err)
		}
		if result.status != http.StatusConflict || string(result.problem["error"]) != `"recovery_oidc_binding_revoked"` || result.problem["access_token"] != nil {
			t.Fatalf("concurrent exchange did not observe revocation: %d %v", result.status, result.problem)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exchange did not finish after revocation")
	}
	repeated := lifecycle(http.MethodDelete, bindingPath, parent, http.StatusOK, "revoked", "recovery_oidc_binding_revoked")
	if repeated.RevokedAt == nil || !repeated.RevokedAt.Equal(*revoked.RevokedAt) {
		t.Fatal("repeating revocation changed the original timestamp")
	}
	lifecycle(http.MethodGet, bindingPath, parent, http.StatusOK, "revoked", "recovery_oidc_binding_revoked")
	post(exchangePath, assertion, exchange, http.StatusConflict, "recovery_oidc_binding_revoked")
	post(exchangePath, identity("sha", strings.Repeat("a", 40), binding.Audience, jwt.NewNumericDate(assertionExpiry)),
		exchange, http.StatusForbidden, "recovery_oidc_commit_mismatch")
	expectUnauthorized := func(bearer string) {
		t.Helper()
		res := f.request(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`),
			"application/json", bearer)
		defer res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("inactive binding's token was accepted: HTTP %d", res.StatusCode)
		}
	}
	expectUnauthorized(token.AccessToken)
	siblingSession, siblingContext := f.connect(siblingToken, "2026-07-28")
	if _, err := siblingSession.ListTools(siblingContext, nil); err != nil {
		t.Fatalf("revocation affected a sibling binding: %v", err)
	}

	var expiryCase recoveryHandoffOIDCBindingResponse
	if err := json.Unmarshal(post(bindingsPath, parent, input, http.StatusCreated, ""), &expiryCase); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	expired := r.recoveryOIDCBindings[expiryCase.BindingID]
	expired.credential.expiresAt = time.Now().Add(-time.Second)
	r.recoveryOIDCBindings[expiryCase.BindingID] = expired
	r.mu.Unlock()
	expiryPath := bindingsPath + "/" + expiryCase.BindingID
	lifecycle(http.MethodGet, expiryPath, parent, http.StatusOK, "expired", "recovery_oidc_binding_expired")
	post(exchangePath, identity("", "", expiryCase.Audience, jwt.NewNumericDate(assertionExpiry)),
		recoveryHandoffOIDCExchange{BindingID: expiryCase.BindingID, Record: record}, http.StatusConflict, "recovery_oidc_binding_expired")
	r.mu.Lock()
	expired.credential.expiresAt = time.Now().Add(-2 * recoveryOIDCBindingRetention)
	r.recoveryOIDCBindings[expiryCase.BindingID] = expired
	r.mu.Unlock()
	lifecycle(http.MethodGet, expiryPath, parent, http.StatusNotFound, "", "recovery_oidc_binding_not_found")

	const rotatedToken = "gmcp_at_rotated_original_connection"
	r.mu.Lock()
	delete(r.access, grant.accessHash)
	r.access[tokenHash(rotatedToken)] = grant
	r.mu.Unlock()
	t.Cleanup(func() {
		r.mu.Lock()
		delete(r.access, tokenHash(rotatedToken))
		r.access[grant.accessHash] = grant
		r.mu.Unlock()
	})
	lifecycle(http.MethodGet, bindingsPath+"/"+sibling.BindingID, rotatedToken, http.StatusOK, "authorization_ended", "recovery_oidc_authorization_ended")
	post(exchangePath, siblingAssertion, siblingExchange, http.StatusConflict, "recovery_oidc_authorization_ended")
	expectUnauthorized(siblingToken.AccessToken)
}
