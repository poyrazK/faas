package apidserver

import (
	"net/http"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func authorizeSandboxJobSecretRead(r *http.Request) *api.Problem {
	p, ok := principalFrom(r)
	if !ok || !sandboxAccountGrant(p) || !principalHasScope(p, []string{api.ScopeAdmin, api.ScopeSecretsRead}) {
		return api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sandbox job secret access required", "Use an account-wide credential with secrets:read.")
	}
	return nil
}

func sealSandboxJobSecret(namespace string, value []byte) ([]byte, error) {
	var legacy *agekey.Recipient
	if mfaRecipient != nil {
		legacy = mfaRecipient()
	}
	recipients, err := accountRecipients(legacy)
	if err != nil {
		return nil, err
	}
	return secretbox.SealBytesTo(recipients, namespace, value, api.SandboxJobSecretMaxBytes)
}

func openSandboxJobSecret(ciphertext []byte) (string, []byte, error) {
	return secretbox.OpenBytesMulti(accountIdentities(), ciphertext)
}
