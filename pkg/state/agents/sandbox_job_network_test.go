package agents_test

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxJobNetworkUsesCurrentAccountPolicyOnRerun(t *testing.T) {
	_, store := agentdFixture(t)
	ctx := t.Context()
	source, _, err := store.ReserveSandboxSourceSnapshot(ctx, agents.SnapshotReservation{
		AccountID: account, SnapshotID: uuid.NewString(), MaxBytes: 100, QuotaBytes: 1000, ExpiresAt: time.Now().Add(time.Hour),
	}, digest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CompleteSandboxSourceSnapshot(ctx, source.ID, source.StorageKey, 10, digest, 10); err != nil {
		t.Fatal(err)
	}
	tokens, err := sandboxtoken.NewIssuer(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	h := &sandboxes.Handler{Store: store, Jobs: store, Tokens: tokens, WebNetwork: true, EgressPolicy: true}
	acct := state.Account{ID: account, Plan: api.PlanPro}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sandbox-jobs", func(w http.ResponseWriter, r *http.Request) { h.CreateJob(w, r, acct) })
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", func(w http.ResponseWriter, r *http.Request) { h.RerunJob(w, r, acct) })
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", func(w http.ResponseWriter, r *http.Request) { h.GetJob(w, r, acct) })
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewClient(server.URL, "fixture")
	h.JobClient = client

	setPolicy := func(allow, deny []string) {
		t.Helper()
		if _, err := store.PutSandboxEgressPolicy(ctx, account, allow, deny); err != nil {
			t.Fatal(err)
		}
	}
	claimJob := func(job api.SandboxJob, deny []string) agents.SandboxClaim {
		t.Helper()
		claim, found, err := store.ClaimSandbox(ctx, "job-network-agentd", uuid.NewString(), ttl, maxLive(10))
		if err != nil || !found || claim.ID != job.SandboxID || claim.Network != api.SandboxNetworkWeb ||
			!slices.Equal(claim.EgressAllow, []string{"api.example.com"}) || !slices.Equal(claim.EgressDeny, deny) {
			t.Fatalf("network claim = %+v, found=%v, %v", claim, found, err)
		}
		return claim
	}

	originalDenies := []string{"admin.api.example.com", "private.api.example.com"}
	setPolicy([]string{"example.com"}, []string{"private.api.example.com"})
	request := api.CreateSandboxJobRequest{SnapshotID: source.ID, Command: []string{"true"},
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"api.example.com"}, Deny: []string{"admin.api.example.com"}}}
	original, err := client.CreateSandboxJob(ctx, "network-original", request)
	if err != nil || original.Network == nil || original.Network.Mode != api.SandboxNetworkWeb ||
		!slices.Equal(original.Network.Allow, request.Network.Allow) || !slices.Equal(original.Network.Deny, originalDenies) {
		t.Fatalf("original job = %+v, %v", original, err)
	}
	first := claimJob(original, originalDenies)
	if !api.SandboxEgressAllows(first.EgressAllow, first.EgressDeny, "api.example.com") {
		t.Fatal("the claimed policy did not allow the requested API host")
	}
	for _, blocked := range []string{"www.example.com", "admin.api.example.com", "private.api.example.com"} {
		if api.SandboxEgressAllows(first.EgressAllow, first.EgressDeny, blocked) {
			t.Fatalf("the claimed policy allowed %s", blocked)
		}
	}

	setPolicy([]string{"example.com"}, []string{"api.example.com"})
	rerun, err := client.RerunSandboxJob(ctx, original.ID, "network-rerun-with-deny")
	currentDenies := []string{"admin.api.example.com", "api.example.com"}
	if err != nil || rerun.Network == nil || !slices.Equal(rerun.Network.Deny, currentDenies) {
		t.Fatalf("rerun = %+v, %v", rerun, err)
	}
	second := claimJob(rerun, currentDenies)
	if api.SandboxEgressAllows(second.EgressAllow, second.EgressDeny, "api.example.com") {
		t.Fatal("the rerun restored revoked network access")
	}

	setPolicy([]string{"example.org"}, nil)
	_, err = client.RerunSandboxJob(ctx, original.ID, "network-rerun-outside-policy")
	var problem *api.APIError
	if !errors.As(err, &problem) || problem.Problem.Code != api.CodeValidation ||
		!strings.Contains(problem.Problem.Detail, "outside the account's egress policy") {
		t.Fatalf("rerun outside the current allow policy = %v", err)
	}
	if _, found, err := store.ClaimSandbox(ctx, "job-network-agentd", uuid.NewString(), ttl, maxLive(10)); err != nil || found {
		t.Fatalf("a refused rerun enqueued a sandbox: %v, %v", found, err)
	}

	retry, err := client.CreateSandboxJob(ctx, "network-original", request)
	if err != nil || retry.ID != original.ID || retry.Network == nil || !slices.Equal(retry.Network.Deny, originalDenies) {
		t.Fatalf("retry did not preserve the original admission: %+v, %v", retry, err)
	}
	changed := request
	changed.Network = &api.SandboxNetwork{Mode: api.SandboxNetworkNone}
	if _, err := client.CreateSandboxJob(ctx, "network-original", changed); !errors.As(err, &problem) ||
		problem.Problem.Code != api.CodeIdempotencyKeyReused {
		t.Fatalf("reusing a key with a different network = %v", err)
	}

	request.Network = nil
	defaultJob, err := client.CreateSandboxJob(ctx, "network-default", request)
	if err != nil || defaultJob.Network == nil || defaultJob.Network.Mode != api.SandboxNetworkRegistries ||
		len(defaultJob.Network.Allow)+len(defaultJob.Network.Deny) != 0 {
		t.Fatalf("default network job = %+v, %v", defaultJob, err)
	}
}
