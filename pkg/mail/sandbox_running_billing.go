package mail

import (
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxRunningBillingNotice is the email telling an account with recent
// sandbox use that sandbox sessions start billing on LiveDate
// (ADR-20261214155209 amendment 1 rollout).
type SandboxRunningBillingNotice struct {
	LiveDate time.Time
	Plan     api.Plan
}

// SandboxRunningBillingNoticeBodyV1 renders the notice; ok is false for a
// missing date or an unknown plan.
func SandboxRunningBillingNoticeBodyV1(email string, n SandboxRunningBillingNotice) (subject, body string, ok bool) {
	if n.LiveDate.IsZero() || !n.Plan.Valid() {
		return "", "", false
	}
	day := n.LiveDate.UTC().Format("January 2, 2006")
	subject = "Sandbox sessions start billing on " + day
	included := n.Plan.PlanIncludedGBHours()
	freeGiB := api.SandboxPausedBytesFreePerAccount[n.Plan.PlanIndex()] >> 30
	body = fmt.Sprintf(`Hi,

Your Gregale account (%s) ran sandbox sessions in the last %d days.
From %s, sandbox sessions are billed:

- Running time counts as compute, the same way apps and jobs do: GiB of
  memory a session holds for an hour, with a %d MB floor and 8 MB per
  running second. Paused and frozen time is free. It draws on your plan's
  %d included GB-hours a month first, then bills at $%.2f per GB-hour.
- Stored paused sessions (captures, volumes, browser profiles and
  recordings) above %d GiB a month bill at $%.2f per GiB-month.

Until then nothing is billed. See what a session would cost with
gregale sandbox session usage <id>, and your month with gregale billing usage summary.

— Gregale
`, safeRecipient(email), api.SandboxRunningBillingNoticeRecentDays, day, api.AgentRunUsageFloorMB, included,
		float64(api.OverageMillicentsPerGBHour)/float64(100*api.MillicentsPerCent),
		freeGiB, float64(api.SandboxStorageMillicentsPerGiBMonth)/float64(100*api.MillicentsPerCent))
	return subject, body, true
}
