package managedpostgres

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// Stage times add up per name, keep the order stages first finished in, and
// cost nothing on a context that does not collect them.
func TestStageTimes(t *testing.T) {
	TimeStage(context.Background(), "ignored", time.Now())

	ctx, times := WithStageTimes(context.Background())
	TimeStage(ctx, "owner_uri", time.Now().Add(-20*time.Millisecond))
	TimeStage(ctx, "role_ensure", time.Now().Add(-5*time.Millisecond))
	TimeStage(ctx, "owner_uri", time.Now().Add(-10*time.Millisecond))
	attrs := times.LogAttrs()
	if len(attrs) != 4 || attrs[0] != "owner_uri_ms" || attrs[2] != "role_ensure_ms" {
		t.Fatalf("attrs = %v; want owner_uri_ms then role_ensure_ms", attrs)
	}
	if owner := attrs[1].(int64); owner < 30 {
		t.Fatalf("owner_uri_ms = %d; want the two owner_uri stages added (>= 30)", owner)
	}
	if (*StageTimes)(nil).LogAttrs() != nil {
		t.Fatal("nil stage times have attrs")
	}
}

// A provisioned binding logs one line with the time each step took, and no
// credential.
func TestBindingServiceLogsProvisionStages(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	enabled := true
	provider := &bindingProvider{}
	store := &failFinishBindingStore{MemoryStore: NewMemoryStore()}
	service, _, database := readyBindingFixture(t, provider, store, &now, &enabled)
	var out bytes.Buffer
	service.log = slog.New(slog.NewJSONHandler(&out, nil))

	binding, err := service.Create(context.Background(), CreateBindingRequest{
		AccountID: "account-a", DatabaseID: database.ID, AppID: "app-a",
		Scope: "pr-1", EnvironmentKey: "DATABASE_URL", Access: CredentialReadWrite,
	})
	if err != nil || binding.State != BindingStateReady {
		t.Fatalf("create binding: %+v %v", binding, err)
	}
	var line map[string]any
	if err := json.Unmarshal(out.Bytes(), &line); err != nil {
		t.Fatalf("log line %q: %v", out.String(), err)
	}
	if line["msg"] != "managed postgres binding provisioned" || line["binding_id"] != binding.ID {
		t.Fatalf("log line = %v", line)
	}
	for _, key := range []string{"total_ms", "credential_issue_ms", "secret_write_ms", "finish_ms"} {
		if _, ok := line[key]; !ok {
			t.Errorf("log line has no %s: %v", key, line)
		}
	}
	if strings.Contains(out.String(), `"`+provider.material.Password+`"`) || strings.Contains(out.String(), provider.material.Endpoints[0].Host) {
		t.Fatal("log line holds the credential's password")
	}
}
