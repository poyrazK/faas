package meter

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRetentionOnceTenantUsersDeletesInBoundedBatchesPastNinetyDays(t *testing.T) {
	db := &recordingExecer{rowsFn: func(i int) int64 {
		if i == 0 {
			return RetentionBatchSize
		}
		return 2
	}}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	rows, err := RetentionOnceTenantUsers(context.Background(), db, now)
	if err != nil || rows != RetentionBatchSize+2 {
		t.Fatalf("rows=%d err=%v", rows, err)
	}
	calls := db.callsCopy()
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	want := now.Add(-api.PlatformTenantUserRetention)
	for _, call := range calls {
		if !strings.Contains(call.SQL, "platform_tenant_user_minutes") || !strings.Contains(call.SQL, "LIMIT $1") {
			t.Fatalf("unsafe tenant user retention SQL: %q", call.SQL)
		}
		if len(call.Args) != 2 || call.Args[0] != RetentionBatchSize || call.Args[1] != want {
			t.Fatalf("args = %+v, want [%d %v]", call.Args, RetentionBatchSize, want)
		}
	}
	if api.PlatformTenantUserRetention != 90*24*time.Hour {
		t.Fatalf("retention = %v, want 90 days", api.PlatformTenantUserRetention)
	}
}
