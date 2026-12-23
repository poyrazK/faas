package mail

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261214155209 amendment 1 rollout — the live-date notice names the
// date, the compute and storage prices and the plan's allowances.
func TestSandboxRunningBillingNoticeBodyV1(t *testing.T) {
	live := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	subject, body, ok := SandboxRunningBillingNoticeBodyV1("owner@example.test", SandboxRunningBillingNotice{LiveDate: live, Plan: api.PlanHobby})
	if !ok || subject != "Sandbox sessions start billing on January 15, 2027" {
		t.Fatalf("subject = %q ok %v", subject, ok)
	}
	for _, want := range []string{"owner@example.test", "last 30 days", "256 MB floor", "200 included GB-hours", "$0.05 per GB-hour",
		"above 10 GiB a month bill at $0.03 per GiB-month", "Until then nothing is billed"} {
		if !strings.Contains(strings.Join(strings.Fields(body), " "), want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	for _, n := range []SandboxRunningBillingNotice{{Plan: api.PlanHobby}, {LiveDate: live, Plan: "gold"}} {
		if _, _, ok := SandboxRunningBillingNoticeBodyV1("owner@example.test", n); ok {
			t.Errorf("rendered %+v", n)
		}
	}
}
