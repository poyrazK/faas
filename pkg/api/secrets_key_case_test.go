package api

import "testing"

// ADR-20261128195037 §1.1: lower-case letters in sealed keys wait for the
// runtime rollout. Without a hook (CLI, tests) they are allowed; with the
// hook off they are refused and upper-case keys still pass.
func TestValidateSecretKeyMixedCaseGate(t *testing.T) {
	t.Cleanup(func() { sealedKeyMixedCase.Store(nil) })
	tests := []struct {
		name    string
		hook    func() bool
		key     string
		wantErr bool
	}{
		{"no hook lower", nil, "api_token", false},
		{"hook off upper", func() bool { return false }, "API_TOKEN", false},
		{"hook off lower", func() bool { return false }, "api_token", true},
		{"hook off mixed", func() bool { return false }, "ApiToken", true},
		{"hook on lower", func() bool { return true }, "api_token", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sealedKeyMixedCase.Store(nil)
			if tt.hook != nil {
				SetSealedKeyMixedCase(tt.hook)
			}
			if got := ValidateSecretKey(tt.key); (got != nil) != tt.wantErr {
				t.Fatalf("ValidateSecretKey(%q) = %v, want error %v", tt.key, got, tt.wantErr)
			}
		})
	}
}
