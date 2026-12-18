// Command pricing-md generates the customer plan page from the authoritative
// api.LimitsFor table. Keeping the renderer in a small pure-Go command makes
// pricing reviewable and lets CI reject hand-edited plan numbers.
package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "pricing-md:", err)
		os.Exit(1)
	}
}

func run(w io.Writer) error {
	_, err := io.WriteString(w, render())
	return err
}

// render is deterministic: api.Plans is the canonical order and every value
// is read from api.LimitsFor. PriceMillicents is converted without floating
// point arithmetic so the generated page cannot round a price incorrectly.
func render() string {
	var b strings.Builder
	b.WriteString("# Plans and pricing\n\n")
	b.WriteString("These are the same limits the API enforces: this page is generated from them. Prices are monthly, shown in US dollars and before tax: the billing provider adds any sales tax or VAT that applies where you live at checkout. Usage beyond the included GB-RAM-hours is billed at " + formatPrice(api.OverageMillicentsPerGBHour) + " per GB-RAM-hour on paid plans.\n\n")
	b.WriteString("## At a glance\n\n")
	b.WriteString("What each plan gets: how many apps you can deploy, how much RAM each instance has, and the rest of its limits. [What each limit means](#what-each-limit-means) explains every column.\n\n")
	b.WriteString("| Plan | Monthly | Deployed apps | PR preview environments | Developer apps | Concurrent instances | RAM / app | Included GB-RAM-hours | App egress / month | App layer | Idle timeout | Max request timeout |\n")
	b.WriteString("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|---:|\n")
	for _, plan := range api.Plans {
		l, ok := api.LimitsFor(plan)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "| **%s** | %s | %d | %d | %d | %d | %d MB | %d | %s GiB | %d MB | %s | %s |\n",
			titlePlan(plan), formatPrice(l.PriceMillicents), l.DeployedApps,
			l.PreviewApps, l.DeveloperApps, l.MaxConcurrency, l.RAMMB, l.IncludedGBHours,
			formatThousands(l.MonthlyEgressGiB), l.AppLayerMaxMB,
			formatDuration(l.IdleTimeoutS), formatDuration(int(l.RequestBudgetMaxDuration().Seconds())))
	}
	b.WriteString("\n## What each limit means\n\n")
	b.WriteString("- **Deployed apps** is the maximum number of production app records on the plan. `gregale dev` environments have a separate developer-app allowance. One [Gregale Auth](application-auth.md) app per account doesn't count; its running time still counts toward the included GB-RAM-hours.\n")
	b.WriteString("- **PR preview environments** is the separate limit for temporary pull-request previews: one per open pull request, however many workloads it runs. One environment runs at most as many workloads as the plan can deploy, and a closed pull request frees its environment at once. See [PR preview environments](preview-environments.md#quota).\n")
	// 80 is production's app_request_concurrency_default (runtime config,
	// ADR-20261101215228); change this line when that value changes.
	b.WriteString("- **Concurrent instances** is the per-app wake/instance ceiling. On every plan one instance takes up to 80 requests at once before Gregale starts another, up to that ceiling; past it, requests wait in the queue set by your [scaling policy](scaling-policy.md).\n")
	fmt.Fprintf(&b, "- **RAM / app** and **app layer** are hard build/runtime ceilings. Smaller resource profiles remain available where the plan permits them. On every plan an app or function takes at least %d MB, the smallest guest that boots, as jobs do.\n", api.AppMinRAMMB)
	b.WriteString("- **CPU** follows each instance's RAM, whatever the plan: one vCPU per GB, at least one (a 1024 MB instance has one vCPU, a 2048 MB instance two). An instance can use any CPU its host has idle; when the host is busy, CPU is shared in proportion to RAM. An app can cap itself at 250 or 500 millicores (`gregale app update APP --cpu-millicores 500`). CPU is not billed separately: compute is billed by RAM and time.\n")
	b.WriteString("- **After a plan ends or shrinks**, for example when a subscription lapses, the plan's limits still bind: your oldest deployed apps up to its deployed-app limit keep serving, and other apps, or any app set above its RAM, park and stop waking until they fit. Delete apps, lower an app's RAM (`gregale app APP --ram MB`) or upgrade. A downgrade you request is refused until your apps fit.\n")
	fmt.Fprintf(&b, "- **App egress / month** is the data your apps send each month, including what Gregale sends for them without waking an instance: responses served from the [response cache](cache.md), fixed edge responses, [log drain](logs.md) deliveries and [realtime](#managed-realtime) messages to subscribers. Free stops serving at it until the month ends or it upgrades. A paid plan stops at it too, unless the account or organization turns on egress overage (`gregale billing egress-overage on`): egress beyond the plan's then costs %s per GiB, up to the [spend cap](billing.md#spend-cap). Each hour's egress counts against the plan in force that hour; see [egress overage](billing.md#egress-overage). Your [managed PostgreSQL](managed-postgres.md) databases' egress does not count toward it: each database has its own 500 GB monthly egress allowance.\n",
		formatPrice(api.EgressOverageMillicentsPerGiB))
	b.WriteString("- **Included GB-RAM-hours** is the monthly compute allowance. Free stops at its allowance; paid plans can accrue overage at the published rate, up to a [spend cap](billing.md#spend-cap). A paid plan starts with a cap of one more allowance of overage (")
	var caps []string
	for _, plan := range api.Plans {
		if cents, ok := plan.DefaultOverageCapCents(); ok {
			caps = append(caps, titlePlan(plan)+" "+formatPrice(cents*api.MillicentsPerCent))
		}
	}
	b.WriteString(strings.Join(caps, ", "))
	b.WriteString("); `gregale billing spend-cap` changes it, up to Hobby $75, Pro $200 or Scale $1,000.\n")
	b.WriteString("- **Idle timeout** is when an inactive app is parked. A later request wakes it from its snapshot; see [scale-to-zero](cold-wake.md).")
	fmt.Fprintf(&b, " Functions default to %s on every plan; any app or function can set its own value from %s up to twice the plan default.\n",
		formatDuration(api.FunctionIdleTimeoutDefaultSeconds), formatDuration(api.IdleTimeoutFloorSeconds))
	fmt.Fprintf(&b, "- **Max request timeout** is the longest `request_timeout_s` an app or function may set (`gregale app APP --request-timeout SECONDS`). Without one, a function request must start its response within %s and an app request within %s; a function's whole invocation, a streamed response included, may then run for the longer of its timeout and %s.\n\n",
		api.RequestBudgetDefault, api.RequestBudgetAppDefault, api.RequestBudgetMax)
	b.WriteString("## Developer environments\n\n")
	fmt.Fprintf(&b, "Each [`gregale dev`](gregale-dev.md) environment keeps a lease that every sync, and a running watcher, renews. The default lease is %s; `--ttl` or `dev.ttl` in `gregale.yaml` chooses another value from %s up to the plan maximum. Developer apps have their own budget, separate from your deployed apps; a developer database (`gregale dev --postgres`) counts toward the plan's managed PostgreSQL database limit together with your other databases. Free developer environments have 256 MB and no authentication, so they use production-shaped builds instead of watch mode.\n\n",
		formatDuration(int(api.DeveloperLeaseDefault.Seconds())), formatDuration(int(api.DeveloperLeaseMin.Seconds())))
	b.WriteString("| Plan | Developer apps | Maximum lease |\n")
	b.WriteString("|---|---:|---:|\n")
	for _, plan := range api.Plans {
		l, ok := api.LimitsFor(plan)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "| **%s** | %d | %s |\n", titlePlan(plan), l.DeveloperApps, formatDuration(l.DeveloperLeaseMaxHours*3600))
	}
	b.WriteString("\n## Builds\n\n")
	b.WriteString("Builds are free. Each plan includes builder time per UTC month, shared by every app of the account or organization that pays for them; a running build counts up to now, and no build counts past the 15-minute build timeout. A build that would start past it is refused with `plan_limit_build_minutes` until the month ends or the plan grows. Deploying a prebuilt image builds nothing and still works.\n\n")
	b.WriteString("| Plan | Build minutes / month |\n")
	b.WriteString("|---|---:|\n")
	for _, plan := range api.Plans {
		l, ok := api.LimitsFor(plan)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "| **%s** | %s |\n", titlePlan(plan), formatThousands(int64(l.BuildMinutesPerMonth)))
	}
	b.WriteString("\n## Managed realtime\n\n")
	b.WriteString("Realtime is included on every paid plan at no extra charge: Gregale bills compute, and channels, consumer groups and delivery are software. Limits apply only where realtime holds real capacity. Retained history is bounded per endpoint, and functions triggered by channel messages bill as normal compute.\n\n")
	b.WriteString("| Plan | Endpoints per app | Endpoints per account | Concurrent connections per account |\n")
	b.WriteString("|---|---:|---:|---:|\n")
	for _, plan := range api.Plans {
		rl, ok := api.RealtimeLimitsFor(plan)
		if !ok {
			continue
		}
		if rl.EndpointsPerApp == 0 {
			fmt.Fprintf(&b, "| **%s** | — | — | — |\n", titlePlan(plan))
			continue
		}
		fmt.Fprintf(&b, "| **%s** | %d | %d | %s |\n", titlePlan(plan), rl.EndpointsPerApp, rl.EndpointsPerAccount, formatCount(rl.ConnectionsPerAccount))
	}
	fmt.Fprintf(&b, "\nThe connection limit counts open WebSocket and SSE connections across all of an account's endpoints. One account may also hold at most %d%% of a single realtime node's connections; see [realtime fair use](realtime.md#fair-use-limits).\n",
		api.RealtimeAccountNodeSharePercent)
	renderObjectStorage(&b)
	renderManagedPostgres(&b)
	renderSandboxRunningTime(&b)
	renderSandboxStorage(&b)
	b.WriteString("\n## Choose a plan\n\n")
	b.WriteString("Start on **Free** for a small public API or a trial. **Hobby** unlocks the paid observability, async, and data surfaces. **Pro** is the normal production tier for teams, while **Scale** raises the app, concurrency, RAM, and usage ceilings. Feature maturity and entitlement are listed in the [capability matrix](capabilities.md).\n\n")
	b.WriteString("Plan changes are safe to preview with `gregale billing plan`; quota errors include the exact observed value, limit, and next action.\n")
	return b.String()
}

// renderObjectStorage lists each plan's included object storage, the
// published rate beyond it (ADR-1430), its storage ceiling (ADR-20261101214152)
// and its monthly egress limit (ADR-20261031122757).
func renderObjectStorage(b *strings.Builder) {
	b.WriteString("\n## Object storage\n\n")
	fmt.Fprintf(b, "Object storage bills the bytes it holds. Each plan includes an average amount of stored data per month; storage beyond it costs %s per GiB-month, up to the plan's storage ceiling. Requests and egress are not charged. Free stops at its included storage. Each plan limits the data you read out of your buckets each month to %d times its included storage.\n\n",
		formatPrice(api.ObjectStorageMillicentsPerGiBMonth), api.ObjectStorageEgressPerIncludedByte)
	b.WriteString("| Plan | Included storage | Beyond the included storage | Most stored | Egress each month | Requests each month |\n")
	b.WriteString("|---|---:|---|---:|---:|---:|\n")
	for _, plan := range api.Plans {
		l, ok := api.LimitsFor(plan)
		if !ok {
			continue
		}
		beyond := formatPrice(api.ObjectStorageMillicentsPerGiBMonth) + " per GiB-month"
		if l.ObjectStorage.MaxAccountBytes > 0 && l.ObjectStorage.MaxAccountBytes <= l.ObjectStorage.IncludedBytes {
			beyond = "stops at " + formatGiB(l.ObjectStorage.MaxAccountBytes)
		}
		fmt.Fprintf(b, "| **%s** | %s | %s | %s | %s | %s |\n", titlePlan(plan), formatGiB(l.ObjectStorage.IncludedBytes), beyond, formatGiB(l.ObjectStorage.MaxAccountBytes), formatGiB(l.ObjectStorage.MaxMonthlyEgressBytes), formatThousands(l.ObjectStorage.MaxMonthlyRequests))
	}
	fmt.Fprintf(b, "\nIncluded storage is the average over the month, so 20 GiB held for half a month uses 10 GiB of it. A lower spend cap lowers how much a paid plan stores: a $0 cap stops at the included storage. Need more than the plan stores? Ask support to raise your account's ceiling; your spend cap still applies. At the ceiling, uploads are refused, and downloads stop while you store more than it until you delete objects. A downgrade waits until your data fits. Every plan stores up to %s objects per account, counting retained versions. Egress counts the bytes Gregale serves from your buckets, through `s3.gregale.dev`, signed URLs and public buckets; a public object served from the CDN's cache does not count. At the egress limit, requests other than deletes are refused until the month ends; at the request limit, every request is refused until the month ends. See [object storage](object-storage.md#limits).\n",
		formatCount(api.MaxObjectStorageAccountKeys))
}

// renderSandboxRunningTime prices a running sandbox session's time
// (ADR-20261214155209 amendment 1): plan GB-hours, then overage. Billing
// starts on a date announced by email; until then the charge is shown
// unbilled.
func renderSandboxRunningTime(b *strings.Builder) {
	b.WriteString("\n## Sandbox running time\n\n")
	fmt.Fprintf(b, "A running sandbox session counts as compute, like an app or a job: GiB of private memory held for an hour, with a %d MB floor and 8 MB per running second. Paused and frozen time is free. It draws on your plan's included GB-hours first, then bills at the %s per GB-hour overage rate, and counts toward your [spend cap](billing.md#spend-cap).\n\n",
		api.AgentRunUsageFloorMB, formatPrice(api.OverageMillicentsPerGBHour))
	fmt.Fprintf(b, "Sandbox running time is not billed yet. Accounts that ran sessions in the last %d days get an email with the date billing starts at least %d days before it does. Until then, `gregale sandbox session usage <id>` (`GET /v1/sandboxes/{id}/usage`, field `charge`) shows what a session would cost with `billed: false`, and `gregale billing usage summary` shows the month's sandbox GB-hours that would have been billed.\n",
		api.SandboxRunningBillingNoticeRecentDays, api.SandboxRunningBillingNoticeDays)
}

// renderSandboxStorage lists each plan's free stored bytes of paused sandbox
// sessions and the rate beyond them (ADR-20261122132055 §8 amendment 2).
func renderSandboxStorage(b *strings.Builder) {
	b.WriteString("\n## Sandbox storage\n\n")
	fmt.Fprintf(b, "Paused sandbox sessions keep their memory capture, volume backup, browser profiles and recordings in storage. Each paid plan stores an average amount free each month; storage beyond it costs %s per GiB-month. It is separate from the plan's object storage. Free has no persistent sessions.\n\n",
		formatPrice(api.SandboxStorageMillicentsPerGiBMonth))
	b.WriteString("| Plan | Free sandbox storage | Beyond it |\n")
	b.WriteString("|---|---:|---|\n")
	for _, plan := range api.Plans {
		free := api.SandboxPausedBytesFreePerAccount[plan.PlanIndex()]
		if free == 0 {
			fmt.Fprintf(b, "| **%s** | — | — |\n", titlePlan(plan))
			continue
		}
		fmt.Fprintf(b, "| **%s** | %s | %s per GiB-month |\n", titlePlan(plan), formatGiB(free), formatPrice(api.SandboxStorageMillicentsPerGiBMonth))
	}
	b.WriteString("\nStorage is measured every hour and averaged over the month, so 20 GiB held for half a month counts as 10 GiB. A fork's own capture is not counted. The charge counts toward your [spend cap](billing.md#spend-cap). `GET /v1/sandbox-storage` shows the hours measured so far.\n")
}

// renderManagedPostgres lists each plan's managed PostgreSQL allowances and
// the overage prices past them (ADR-20261102072425, ADR-20261110160000,
// ADR-20261123062111). docs/postgres.md states the same figures.
func renderManagedPostgres(b *strings.Builder) {
	b.WriteString("\n## Managed PostgreSQL\n\n")
	b.WriteString("Each paid plan includes [managed PostgreSQL](postgres.md) databases, with storage pooled across them and a monthly compute allowance. Restore history and snapshots are included up to the size of the storage pool, averaged over the month.\n\n")
	b.WriteString("| Plan | Databases | Pooled storage | Compute per month | Included restore history |\n")
	b.WriteString("|---|---:|---:|---:|---:|\n")
	for _, plan := range api.Plans {
		l, ok := api.ManagedPostgresLimitsFor(plan)
		if !ok || !api.ManagedPostgresIncluded(plan) {
			fmt.Fprintf(b, "| **%s** | — | — | — | — |\n", titlePlan(plan))
			continue
		}
		fmt.Fprintf(b, "| **%s** | %d | %s | %s CU-hours | %s |\n", titlePlan(plan), l.DatabasesMax, formatGiB(l.StorageLimitBytes),
			formatThousands(l.MonthlyComputeUnitSeconds/3600), formatGiB(api.ManagedPostgresIncludedHistoryBytes(l.StorageLimitBytes)))
	}
	fmt.Fprintf(b, "\nWith overage on (`gregale postgres overage on`), compute past the allowance costs %s per CU-hour, storage past the pool %s per GiB-month, restore history past the included history %s per GB-month and snapshots past it %s per GB-month. Restore history uses the included history first. With egress overage on, a database's egress past its own 500 GB costs %s per GB. Overage counts toward your [spend cap](billing.md#spend-cap). A GB is 10^9 bytes. See [usage and limits](postgres.md#usage-and-limits).\n",
		formatExactPrice(api.ManagedPostgresOverageMillicentsPerComputeUnitHour), formatExactPrice(api.ManagedPostgresStorageOverageMillicentsPerGiBMonth),
		formatExactPrice(api.ManagedPostgresRestoreHistoryOverageMillicentsPerGBMonth), formatExactPrice(api.ManagedPostgresSnapshotOverageMillicentsPerGBMonth),
		formatExactPrice(api.ManagedPostgresEgressOverageMillicentsPerGB))
}

// formatExactPrice renders a unit price to the millicent, with at least
// cents: 23310 → "$0.2331", 9450 → "$0.0945", 50000 → "$0.50".
func formatExactPrice(millicents int64) string {
	frac := fmt.Sprintf("%05d", millicents%100_000)
	for len(frac) > 2 && frac[len(frac)-1] == '0' {
		frac = frac[:len(frac)-1]
	}
	return fmt.Sprintf("%s%d.%s", api.BillingCurrencySymbol, millicents/100_000, frac)
}

func formatGiB(bytes int64) string {
	return formatCount(int(bytes>>30)) + " GiB"
}

// formatCount groups thousands with commas, e.g. 5000 → "5,000".
func formatCount(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func titlePlan(plan api.Plan) string {
	s := string(plan)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func formatPrice(millicents int64) string {
	if millicents == 0 {
		return api.BillingCurrencySymbol + "0"
	}
	// The current catalog uses whole-dollar prices. Keep the cents path for a
	// future plan so generation remains correct without a code change.
	whole := millicents / 100_000
	minor := (millicents % 100_000) / 1_000
	if minor == 0 {
		return fmt.Sprintf("%s%d", api.BillingCurrencySymbol, whole)
	}
	return fmt.Sprintf("%s%d.%02d", api.BillingCurrencySymbol, whole, minor)
}

func formatDuration(seconds int) string {
	if seconds <= 0 {
		return "—"
	}
	if seconds%3600 == 0 {
		return fmt.Sprintf("%dh", seconds/3600)
	}
	if seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	return fmt.Sprintf("%ds", seconds)
}

// formatThousands renders n with comma thousands separators.
func formatThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
