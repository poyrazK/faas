package managedpostgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A failed credential revoke reaches callers only as "unavailable", so the
// operator log must say why: a timeout (2026-12-04: branch resets failed while
// Neon connects stalled on dead IPv6) or the adapter's reason. Raw provider
// text stays out of the log.
func TestBindingServiceLogsWhyProviderStepFailed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		revokeErr  error
		wantCause  string
		wantReason string
	}{
		{"deadline", fmt.Errorf("neon: revoke role secret-host.example: %w", context.DeadlineExceeded), "deadline_exceeded", ""},
		{"adapter reason", Reasonf(ErrUnavailable, "revoke: owner credentials unavailable"), "", "revoke: owner credentials unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
			enabled := true
			provider := &bindingProvider{}
			store := &failFinishBindingStore{MemoryStore: NewMemoryStore()}
			service, _, database := readyBindingFixture(t, provider, store, &now, &enabled)
			var logs bytes.Buffer
			service.log = slog.New(slog.NewJSONHandler(&logs, nil))
			binding, err := service.Create(context.Background(), CreateBindingRequest{
				AccountID: "account-a", DatabaseID: database.ID, AppID: "app-a",
				Scope: "pr-1", EnvironmentKey: "DATABASE_URL", Access: CredentialReadWrite,
			})
			if err != nil {
				t.Fatalf("create binding: %v", err)
			}
			provider.revokeErr = tc.revokeErr
			_, err = service.Delete(context.Background(), binding.AccountID, binding.ID)
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("delete = %v, want ErrUnavailable", err)
			}
			if got := LoggableReason(err); got != tc.wantReason {
				t.Fatalf("returned reason = %q, want %q", got, tc.wantReason)
			}
			var entry map[string]any
			for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
				var candidate map[string]any
				if json.Unmarshal([]byte(line), &candidate) == nil && candidate["msg"] == "managed postgres binding provider step failed" {
					entry = candidate
				}
			}
			if entry == nil {
				t.Fatalf("no provider step log:\n%s", logs.String())
			}
			if entry["binding_id"] != binding.ID || entry["stage"] != "credential_revoke" || entry["code"] != "credential_revoke_unavailable" ||
				entry["cause"] != tc.wantCause || entry["reason"] != tc.wantReason || entry["access"] != string(CredentialReadWrite) {
				t.Fatalf("provider step log = %v", entry)
			}
			if strings.Contains(logs.String(), "secret-host.example") {
				t.Fatalf("raw provider text reached the log:\n%s", logs.String())
			}
		})
	}
}
