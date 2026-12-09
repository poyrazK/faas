// adr: 20261208174206 §8 — a job secret with broker becomes a credential
// of the job's session: its value is sealed with the session's credentials,
// and the command's environment never holds it.
package sandboxes_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// jobSecretVault holds one sealed job secret per binding: the "ciphertext"
// is namespace|value, opened by jobSecretOpen.
type jobSecretVault struct {
	records map[string]agentstore.SandboxJobSecret
}

func (v jobSecretVault) FindSandboxJobSecret(context.Context, string, string, string) (string, error) {
	return "", agentstore.ErrNotFound
}

func (v jobSecretVault) PutSandboxJobSecret(context.Context, string, string, string, []byte) (string, int64, error) {
	return "", 0, nil
}

func (v jobSecretVault) ReadSandboxJobSecret(_ context.Context, _, binding string) (agentstore.SandboxJobSecret, error) {
	r, ok := v.records[binding]
	if !ok {
		return r, agentstore.ErrNotFound
	}
	return r, nil
}

func (v jobSecretVault) RevokeSandboxJobSecret(context.Context, string, string, string) error {
	return nil
}

func (v jobSecretVault) SandboxJobUsesSecrets(context.Context, string, string) (bool, error) {
	return false, nil
}

func jobSecretOpen(ciphertext []byte) (string, []byte, error) {
	ns, value, _ := bytes.Cut(ciphertext, []byte("|"))
	return string(ns), append([]byte(nil), value...), nil
}

func TestJobSecretsBrokeredIntoTheSession(t *testing.T) {
	f := credentialFixture(t)
	sealed := func(env, key, value string) agentstore.SandboxJobSecret {
		ns := sandboxes.SandboxJobSecretNamespace(account, env, key)
		return agentstore.SandboxJobSecret{EnvironmentID: env, Key: key, Ciphertext: []byte(ns + "|" + value), Version: 3}
	}
	f.h.JobSecrets = &sandboxes.SandboxJobSecretService{Enabled: true, Open: jobSecretOpen, Vault: jobSecretVault{records: map[string]agentstore.SandboxJobSecret{
		"b-gh":  sealed("env-1", "GITHUB_TOKEN", "ghp_secret"),
		"b-npm": sealed("env-1", "NPM_TOKEN", "npm_plain"),
	}}}
	brokered := api.SandboxJobSecretBinding{SandboxJobSecretRef: api.SandboxJobSecretRef{Env: "GITHUB_TOKEN", Reference: "app/staging/GITHUB_TOKEN",
		Broker: &api.SandboxJobSecretBroker{Hosts: []string{"api.github.com"}}}, BindingID: "b-gh"}
	plain := api.SandboxJobSecretBinding{SandboxJobSecretRef: api.SandboxJobSecretRef{Env: "NPM_TOKEN", Reference: "app/staging/NPM_TOKEN"}, BindingID: "b-npm"}
	input := agentstore.SandboxJobInput{CreateSandboxJobRequest: api.CreateSandboxJobRequest{
		Secrets: []api.SandboxJobSecretRef{brokered.SandboxJobSecretRef, plain.SandboxJobSecretRef}}}
	input.SecretBindings = []api.SandboxJobSecretBinding{brokered, plain}

	admission := agentstore.SandboxAdmission{AccountID: account, NetworkMode: api.SandboxNetworkWeb}
	r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs", nil)
	if prob := f.h.JobCredentials(r, pro(), &input, &admission, false); prob != nil {
		t.Fatalf("job credentials: %+v", prob)
	}
	if len(admission.Credentials) != 1 || admission.Credentials[0].Env != "GITHUB_TOKEN" || admission.Credentials[0].Hosts[0] != "api.github.com" {
		t.Fatalf("credentials = %+v", admission.Credentials)
	}
	_, blob := openTestBlob(t, admission.CredentialsSealed)
	if len(blob.Credentials) != 1 || blob.Credentials[0].Value != "ghp_secret" {
		t.Fatalf("sealed = %+v", blob.Credentials)
	}

	env, resolved, prob := f.h.JobSecrets.CommandEnv(context.Background(), account, input)
	if prob != nil {
		t.Fatalf("command env: %+v", prob)
	}
	if _, ok := env["GITHUB_TOKEN"]; ok || env["NPM_TOKEN"] != "npm_plain" {
		t.Fatalf("command env = %v; a brokered secret must stay out of it", env)
	}
	if len(resolved) != 2 || resolved[0].Version != 3 || resolved[1].Version != 3 {
		t.Fatalf("resolved = %+v", resolved)
	}

	// A session without a network has nowhere to send a brokered value.
	none := agentstore.SandboxAdmission{AccountID: account, NetworkMode: api.SandboxNetworkNone}
	if prob := f.h.JobCredentials(r, pro(), &input, &none, false); prob == nil {
		t.Fatal("a job without a network admitted a brokered secret")
	}

	// A dry run validates the bindings but opens and seals nothing.
	opened := false
	f.h.JobSecrets.Open = func(c []byte) (string, []byte, error) { opened = true; return jobSecretOpen(c) }
	checked := agentstore.SandboxAdmission{AccountID: account, NetworkMode: api.SandboxNetworkWeb}
	if prob := f.h.JobCredentials(r, pro(), &input, &checked, true); prob != nil {
		t.Fatalf("check: %+v", prob)
	}
	if opened || checked.CredentialsSealed != nil || checked.CredentialsSet != "" {
		t.Fatalf("check opened %v or sealed %+v", opened, checked)
	}
	if prob := f.h.JobCredentials(r, pro(), &input, &none, true); prob == nil {
		t.Fatal("a check without a network admitted a brokered secret")
	}
}

func TestJobSecretBrokerIsValidated(t *testing.T) {
	for name, tc := range map[string]struct {
		broker *api.SandboxJobSecretBroker
		ok     bool
	}{
		"no broker":  {nil, true},
		"one host":   {&api.SandboxJobSecretBroker{Hosts: []string{"api.github.com"}}, true},
		"no hosts":   {&api.SandboxJobSecretBroker{}, false},
		"bad host":   {&api.SandboxJobSecretBroker{Hosts: []string{"localhost"}}, false},
		"hop header": {&api.SandboxJobSecretBroker{Hosts: []string{"api.github.com"}, Headers: []string{"bad header"}}, false},
	} {
		req := api.CreateSandboxJobRequest{Command: []string{"true"}, Secrets: []api.SandboxJobSecretRef{
			{Env: "GITHUB_TOKEN", Reference: "app/staging/GITHUB_TOKEN", Broker: tc.broker}}}
		if prob := req.ValidateCommand(); (prob == nil) != tc.ok {
			t.Errorf("%s: problem %+v, want ok %v", name, prob, tc.ok)
		}
	}
}
