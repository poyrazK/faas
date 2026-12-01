package apidserver_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func (f configGuardFixture) plainExists(key string) bool {
	f.t.Helper()
	rows, err := (*f.e.Store()).ListAppEnvInScope(context.Background(), f.app.AccountID, f.app.ID, "default")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, row := range rows {
		if row.Key == key {
			return true
		}
	}
	return false
}

// ADR-20261128195037 §1.3: a key holds one kind per scope. Writing the other
// kind answers 409 env_key_kind_conflict; with replace_kind=true the new kind
// is saved and the old row removed, in both directions.
func TestEnvKeyKindConflict(t *testing.T) {
	tests := []struct {
		name                string
		first, second       string
		firstBody, secBody  any
		wantSecret, wantEnv bool
	}{
		{"sealed to plain", "/secrets/LOG_LEVEL", "/env/LOG_LEVEL", api.PutAppSecretRequest{Value: "debug"}, api.PutAppEnvRequest{Value: "info"}, false, true},
		{"plain to sealed", "/env/LOG_LEVEL", "/secrets/LOG_LEVEL", api.PutAppEnvRequest{Value: "info"}, api.PutAppSecretRequest{Value: "debug"}, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newConfigGuardFixture(t, "kind-conflict", true)
			f.write(http.MethodPut, tt.first+"?guard=false", tt.firstBody, http.StatusOK)

			rec := f.e.Do(t, http.MethodPut, "/v1/apps/"+f.app.Slug+tt.second+"?guard=false", tt.secBody, nil)
			if rec.Code != http.StatusConflict {
				t.Fatalf("implicit kind change = %d %s, want 409", rec.Code, rec.Body.String())
			}
			if got := decodeProblem(t, rec.Body.Bytes()).Code; got != api.CodeEnvKeyKindConflict {
				t.Fatalf("code = %q, want %q", got, api.CodeEnvKeyKindConflict)
			}

			f.write(http.MethodPut, tt.second+"?guard=false&replace_kind=true", tt.secBody, http.StatusOK)
			if got := f.secretExists("LOG_LEVEL"); got != tt.wantSecret {
				t.Fatalf("sealed row exists = %v, want %v", got, tt.wantSecret)
			}
			if got := f.plainExists("LOG_LEVEL"); got != tt.wantEnv {
				t.Fatalf("plain row exists = %v, want %v", got, tt.wantEnv)
			}
		})
	}
}
