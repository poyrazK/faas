package apidserver

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

const RuntimeConfigProjectReleaseStart = runtimeConfigProjectReleaseStart

type releaseStartProbes func(deploymentID string) routeprobe.Outcome

func (releaseStartProbes) Configured() bool { return true }

func (f releaseStartProbes) Probe(ctx context.Context, _, deploymentID, token, _, _ string) (routeprobe.Outcome, error) {
	if token == "" {
		return routeprobe.Unattributed, nil
	}
	return f(deploymentID), ctx.Err()
}

// SetReleaseStartProbes answers route probes with outcome.
func (r *server) SetReleaseStartProbes(t *testing.T, outcome func(deploymentID string) routeprobe.Outcome) {
	t.Helper()
	delay, probes := routeProbeChallengeDelay, r.routeProbes
	routeProbeChallengeDelay, r.routeProbes = 0, releaseStartProbes(outcome)
	t.Cleanup(func() { routeProbeChallengeDelay, r.routeProbes = delay, probes })
}

// DuringReleaseStart runs write as a value write behind the release start check.
func (r *server) DuringReleaseStart(w http.ResponseWriter, req *http.Request, acct state.Account, write func(http.ResponseWriter)) {
	r.duringReleaseStart(func(w http.ResponseWriter, _ *http.Request, _ state.Account) { write(w) })(w, req, acct)
}

// releaseStartSink delivers a binding's credential to the app's secrets, where
// MemStore's release start plan reads bindings from.
type releaseStartSink struct{ store state.Store }

func (s releaseStartSink) Put(ctx context.Context, b managedpostgres.Binding, _ managedpostgres.CredentialMaterial) (string, error) {
	ref := "release-start-" + b.ID
	return ref, s.store.PutManagedPostgresSecret(ctx, state.AppSecret{AccountID: b.AccountID, AppID: b.AppID, Scope: b.Scope, Key: b.EnvironmentKey,
		ManagedPostgresBindingID: b.ID, ManagedPostgresDatabaseID: b.DatabaseID, ManagedPostgresAccess: string(b.Access),
		ManagedCredentialRef: ref, ManagedCredentialGeneration: b.CredentialGeneration, Ciphertext: []byte(ref), ValueHash: b.ID})
}

func (s releaseStartSink) Delete(ctx context.Context, b managedpostgres.Binding) error {
	return s.store.DeleteManagedPostgresSecret(ctx, "release-start-"+b.ID)
}

// AttachReleaseStartPostgres gives r a managed Postgres whose bindings deliver
// into the server's store.
func (r *server) AttachReleaseStartPostgres(t *testing.T) *managedpostgres.MemoryStore {
	t.Helper()
	return attachManagedPostgresSink(t, r, 3, "test", composeTestProvider{}, managedpostgres.ServiceOptions{}, releaseStartSink{r.store})
}
