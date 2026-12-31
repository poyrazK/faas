// Package dashboard holds the server-rendered dashboard surface that
// apid exposes for M7.5 (ADR-011). The decision is to ship a thin Go
// html/template + HTMX shell — no SPA build chain, no JS framework —
// so the whole funnel fits inside the 6 GB control-plane slice
// (spec §13). gatewayd-internal reverse-proxies /dashboard/* and /oauth/* to
// apid's loopback listener so the §11 single-public-listener invariant
// stays intact (ADR-011).
//
// Templates live under templates/ and are baked into the binary via
// embed.FS so deploys ship one artefact per daemon (CLAUDE.md).
// Slice 2 ships just enough to prove the surface renders; slice 4
// fills in the real data.
package dashboard

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/dashboard/views"
	"github.com/onebox-faas/faas/pkg/edgeruletrace"
	"github.com/onebox-faas/faas/pkg/presetwhy"
	"github.com/onebox-faas/faas/pkg/state"
)

//go:embed templates/*.html
var tmplFS embed.FS

// Page is the data each dashboard handler hands to Render. Keeping it
// in this package (not pkg/api) means dashboard handlers don't grow
// new fields in the public DTO surface by accident.
type Page struct {
	// Title is the <title> tag content.
	Title string
	// Flash is a one-line status banner rendered above the page body.
	// Used by /login and /auth/verify to surface "check your email".
	Flash string
	// Account is the signed-in account for authed pages. nil for
	// /login + /auth/*; dashboardAuth rejects unauthed requests for the
	// rest of /dashboard/*.
	Account *AccountView
	// Auth is the sign-in OAuth capability surface (issue #419 /
	// ADR-046). Set only on /login (the only unauthed template that
	// needs to render OAuth buttons); nil/zero elsewhere means
	// "render no OAuth buttons" so a future template that fails to
	// populate Auth can't accidentally show a 500-bound button.
	Auth *AuthCapabilitiesView
	// Nonce is the per-request CSP nonce minted by the
	// httpsec.Nonce middleware (cmd/apid/server.go). Render stamps it
	// onto every <script> and <style> tag inside the rendered HTML so
	// the browser accepts the inline code under the page's
	// Content-Security-Policy header. Empty string is tolerated (the
	// template renders the tags without a nonce attribute) so unit
	// tests don't need to mint a nonce; production always sets it.
	Nonce string
	// Body is the per-page template name (without the .html suffix).
	// Render looks up templates/<Body>.html inside the layout.
	Body string
	// Data is the page-specific payload (struct, map, etc.).
	Data any
}

// AccountView is the dashboard-facing slice of state.Account. Never
// log secrets here. Source data is pkg/state.Account; slices 3+4 expand.
type AccountView struct {
	ID                         string
	Email                      string
	Plan                       string
	AppCount                   int
	EmailVerified              bool
	EmailVerificationGraceEnds string
	// LegalNotice is a pending legal change (pkg/legal ChangeNotice),
	// shown in the account banner until it takes effect.
	LegalNotice           string
	DeployRateUsed        int
	DeployRateLimit       int
	DeployRateRemaining   int
	DeployRateResetsAt    string
	DeployRateResetsLabel string
}

// DPAView is the page-specific payload for the dashboard DPA route
// (/dashboard/account/dpa). Markdown is the rendered DPA plaintext
// the apid main passes in after reading the configured dpaPath file.
// Keeping the body opaque here means a future maintainer can swap
// the markdown processor (goldmark, blackfriday, etc.) without
// touching the page template.
type DPAView struct {
	Markdown string
}

// MFAChallengeData is the /dashboard/mfa payload: the TOTP challenge an
// mfa_pending session must pass before any other dashboard page. Enrolled
// is false for an account an explicit policy requires to enroll; it has
// no code to enter yet and is linked to browser enrollment.
type MFAChallengeData struct {
	CSRFToken string
	Failed    bool
	// Reused marks a failure where the code was right but had already
	// verified a session; the page asks for the next code, not a retype.
	Reused   bool
	Enrolled bool
	// Next is where a passed challenge continues (already validated as a
	// same-origin dashboard or CLI-approval path).
	Next string
	// OfferRemember shows "Remember this browser" at the sign-in check.
	OfferRemember bool
}

// IndexData is the /dashboard/ overview payload.
type IndexData struct {
	RunPipelines       bool
	DeployedAppCount   int
	DeveloperAppCount  int
	DeveloperAppsLimit int
	Plan               string
	// Attention counts account restrictions that need the customer's
	// action; the overview links to /dashboard/account/health when it is
	// non-zero (ADR-20261112210000).
	Attention int
}

// ProjectsData backs the durable project lifecycle list and detail pages.
// The public API DTOs are reused so the dashboard presents the same recovery
// facts as `gregale projects info`.
type ProjectsData struct {
	Projects      []api.ProjectSummaryResponse
	Project       *api.ProjectResponse
	DeletePreview *api.ProjectDeletePreviewResponse
	Environments  []string
	CSRFToken     string
	Flash         string
	// CalledBy lists, by service name, the Project services that declare
	// they call that service.
	CalledBy map[string][]string
	// ServiceCalls are the measured calls between Project's services over
	// ServiceCallsRange, from the service map (ADR-1131). ServiceCallsRange
	// is empty while the map is not released to the account or its plan has
	// no per-app metrics; ServiceCallsNote explains degraded telemetry.
	ServiceCalls      []api.ServiceMapEdge
	ServiceCallsRange string
	ServiceCallsNote  string
	HighErrorRatePct  float64
}

type EnvironmentGitOpsData struct {
	Project                 string
	Environment             string
	CSRFToken               string
	Status                  *api.EnvironmentGitOpsStatusResponse
	Review                  *api.PreviewEnvironmentGitRevisionResponse
	Recovery                *api.ListEnvironmentGitReleasesResponse
	RecoveryError           string
	RecoveryCommit          string
	PlanPreview             *api.PreviewEnvironmentGitPlanResponse
	Definition              string
	Adoption                *api.EnvironmentGitOpsPlan
	Runs                    []EnvironmentGitOpsRunView
	SourcePollStale         bool
	SourceVerificationStale bool
}

type EnvironmentGitOpsRunView struct {
	Run  api.EnvironmentGitOpsRun
	Plan *api.EnvironmentGitOpsPlan
}

// AppListItem is one row on /dashboard/apps.
type AppListItem struct {
	Slug         string
	Status       string
	URL          string
	LastDeployed string // empty when no deploys yet
	// StateBadge* is the cold-wake status glyph ux_spec §6.3 asks
	// for: ● running / ◌ sleeping / ⟳ waking / · idle (failed/
	// stopped). Set by renderAppsList via BadgeFor based on the
	// newest instance row for the app; "" until the dashboard
	// plumbs it (kept on the type so templates can render an empty
	// glyph during partial migrations).
	StateBadge      string
	StateBadgeGlyph string
	StateBadgeLabel string
	// Finding 6 (issue #314): per-app rate-limit bucket column. The
	// handler renders a static placeholder ("—" — "not yet wired") at
	// this PR; the dashboard /v1/internal/quota wiring is the
	// follow-up that adds the apid→gatewayd-internal loopback dial so a real
	// Peek value can land here without going through the self-DoS-ing
	// public listener. AppID + Plan are pre-supplied as data-attrs on
	// the cell so the follow-up PR can wire hx-get without re-templating.
	AppID      string
	Plan       string
	QuotaLabel string
	// SLO is the per-row SLO badge (issue #696 / ADR-082
	// dashboard follow-up PR). nil = no badge (Prometheus not
	// configured, or the row is beyond the apps-list badge
	// cap). When non-nil the template renders the Label +
	// Glyph ("ok" / "warn" / "down") inside the row's
	// "SLO" cell.
	SLO *views.SLOBadge
	// IsPreview (ADR-095 PR-C / issue #272) is true when this row
	// is a preview-app entry (apps.preview_of_slug != ''). The
	// dashboard's apps list uses it to add a "preview" badge and
	// indent the row so production apps and their previews read
	// as a hierarchy. Mirrors state.App.PreviewOfSlug but lives
	// here so pkg/dashboard stays free of pkg/state imports.
	IsPreview bool
	// Scope is the canonical preview subdomain ("pr-42.acme" for a
	// PR #42 preview of the acme app) used as the copy target for
	// the dashboard's preview-panel "Copy URL" button. Empty when
	// IsPreview is false. Pre-formatted at the handler edge so
	// the template stays a pure renderer.
	Scope string
	// Labels are the app's labels (ADR-20261031100025); nil while the
	// account does not have resource labels.
	Labels map[string]string
}

// AppsListData backs /dashboard/apps.
type AppsListData struct {
	Items []AppListItem
	// LabelsOn is true while the account has resource labels
	// (ADR-20261031100025): the list shows each app's labels and takes a
	// selector.
	LabelsOn bool
	// Selector is the label selector the list is filtered by, as typed.
	Selector string
	// SelectorError explains a selector the list could not apply; Items
	// is empty then.
	SelectorError string
}

// PreviewListItem is one row on /dashboard/previews (issue #961
// Mega-C PR-1 leaf 3). The shape mirrors AppListItem for the
// columns the customer expects (slug, parent, pr, state,
// expires) plus a Hostname (the customer-facing preview URL)
// and a DestroyAction (the dashboard's CSRF-wrapped POST target
// for the new destroy endpoint).
type PreviewListItem struct {
	Slug          string
	ParentSlug    string
	PRNumber      int
	IsDev         bool
	PRState       string
	ExpiresAt     *time.Time
	CreatedAt     time.Time
	Hostname      string
	DestroyAction string
	// DestroyCSRF is the token the Tear down form posts with DestroyAction.
	DestroyCSRF string
}

// PRPreviewEnvironmentView is the current-head, whole-PR status shown on the
// root preview's app-detail page. Members are projected from the recorded set,
// not from every preview app that happens to share the PR number.
type PRPreviewEnvironmentView struct {
	RepoFullName string
	PRNumber     int
	PRURL        string
	CommitSHA    string
	Phase        string
	Summary      string
	LiveCount    int
	TotalCount   int
	Members      []PRPreviewMemberView
}

type PRPreviewMemberView struct {
	WorkloadName     string
	Slug             string
	AppStatus        string
	PreviewState     string
	DeploymentStatus string
	DeploymentID     string
	ExpiresAt        *time.Time
	Changes          *api.PreviewProductionChangesResponse
	Links            *api.PreviewResourceLinksResponse
}

// DeveloperEnvironmentsData backs /dashboard/developers. It gives the
// remote `gregale dev` loop a browser-visible home without introducing a
// second control-plane model: the handler projects the existing developer
// preview rows, instance state, and latest deployment.
type DeveloperEnvironmentsData struct {
	Environments []DeveloperEnvironmentItem
	Used         int
	Limit        int
}

// DeveloperEnvironmentItem is one active `gregale dev` environment. The
// latest deployment is intentionally represented by DeploymentItem so its
// status and timestamp stay aligned with the app detail dashboard.
type DeveloperEnvironmentItem struct {
	Slug             string
	ParentSlug       string
	Runtime          string
	Status           string
	URL              string
	StateBadge       string
	StateBadgeGlyph  string
	StateBadgeLabel  string
	ExpiresAt        *time.Time
	HasDeployment    bool
	LatestDeployment DeploymentItem
	SyncSummary      DeveloperSyncSummary
	SyncHistory      []DeveloperSyncHistoryItem
	DetailsURL       string
	LogsURL          string
	AnalyticsURL     string
	EnvironmentURL   string
}

// DeveloperSyncHistoryItem is the presentation form of one redacted
// edit-to-live receipt. Durations are preformatted so the template remains a
// pure renderer.
type DeveloperSyncHistoryItem struct {
	Status     string
	EditToLive string
	CreatedAt  string
	WithinSLO  bool
}

// DeveloperSyncSummary is the dashboard's compact trend and regression
// surface for a developer environment.
type DeveloperSyncSummary struct {
	Count          int
	WithinSLOCount int
	P50            string
	P95            string
	SLOTarget      string
	Guidance       string
}

// ManifestView is the runner-scaffold snapshot shown on the app detail
// page. Names are JSONish to avoid a second copy of pkg/api.AppManifest.
type ManifestView struct {
	Entrypoint []string
	Env        map[string]string
	WorkingDir string
	Port       int
	Healthz    string
	User       string
}

// DeploymentItem is one row on the app detail page's deploy list.
type DeploymentItem struct {
	ID string
	// Revision (ADR-198) is the per-app deployment number rendered as `v42`.
	// The deploy list leads with it because it is the handle a customer can
	// carry into `gregale rollback --to` or an incident channel; the uuid
	// stays on the row for the rows that predate the column (Revision 0),
	// which the template renders as "—".
	Revision              int
	Status                string
	Kind                  string
	CreatedAt             string
	RolloutState          string
	ServiceHandoffAction  string
	ServiceHandoffPhase   string
	ServiceHandoffRetries int
	ServiceHandoffMissing []string
	ServiceHandoffError   string
	Error                 string
	// Issue #606 / SAFE-RELEASES-E.1: structured deployer
	// attribution. All four fields are server-stamped from the
	// HTTP request context (never client-supplied) and rendered
	// by deployment_detail.html as a chip row. The dashboard
	// deploy list (app_detail.html) shows a compact via-only
	// chip on each row; the drill-down page surfaces the full
	// triple (user / pusher / IP). Pre-#606 rows carry empty
	// strings here; the via-chip conditional render keeps the
	// wire + UI byte-identical for those rows.
	DeployedByUserID string
	DeployedVia      string
	DeployedFromIP   string
	PusherLogin      string
	// Reason / Tag / DeployedBy / PRNumber (issue #977 / ADR-116)
	// are the deploy-annotation projection. The detail page renders
	// the full Reason in a `<code>` block; the list view renders a
	// 40-char preview chip when Reason is non-empty and suppresses
	// the chip entirely when blank. Tag mirrors the DB CHECK closed
	// set (incident_recovery|hotfix|scheduled_maintenance|
	// compliance_hold|partner_request) and renders as a coloured
	// badge per the existing chip vocabulary (audit_events.html).
	// DeployedBy carries the operator label (CLI: git config
	// user.name; githubd: pusher.name; Action: github.actor); the
	// template renders "—" on empty so the column stays dense.
	// PRNumber is the GitHub PR number when the deploy came in via
	// a pull_request event or the Action's --pr-number input;
	// 0 means absent (push-to-main, local-tarball without PR).
	Reason     string
	Tag        string
	DeployedBy string
	PRNumber   int
	// RepoFullName (issue #977 / ADR-116 review fix) is the
	// "owner/name" string parsed off the deployment's SourceURL
	// (which carries the github:// scheme for githubd deploys).
	// Empty when the deploy didn't come through GitHub (local
	// tarball, image-deploy). The list-view template uses it to
	// build the PR link target instead of App.Slug (which is the
	// app slug, not the repo owner/name) so a clickable `#4242`
	// chip actually lands on GitHub.
	RepoFullName string
	// GitHub source links are populated only for deployments with a
	// validated GitHub repository and canonical commit SHA. Empty values
	// preserve the existing rendering for non-GitHub and legacy rows.
	CommitSHA       string
	CommitShort     string
	GitHubRepoURL   string
	GitHubCommitURL string
	GitHubChecksURL string
	// ScanSummary is the per-deploy grype scan chip rendered
	// in the deploy list (issue #464 / ADR-055). Nil when no
	// scan has run yet (the deploy is mid-pipeline or predates
	// #464 entirely) — the template renders "scan pending"
	// on the nil. Non-nil carries the Status string
	// (complete|failed|skipped) plus the severity counts;
	// the dashboard's deploy detail page (deployment_detail.html)
	// is the drill-down surface for the full CVE list.
	ScanSummary *ScanSummary
	// Error-explanations cluster (spec §6.4 amendment 1):
	// typed prose stamped on the deployments row alongside the
	// legacy raw Error string. Empty on pre-cluster rows;
	// the deployment_detail template gates the new section
	// on ErrorCode != "" so legacy renders unchanged.
	ErrorCode         string
	ErrorHint         string
	ErrorWhy          string
	ErrorFix          string
	ErrorRelevantLogs []api.LogExcerpt
}

// LogsData is the dashboard-facing payload for /dashboard/apps/{slug}/logs.
// The page consumes the existing gateway SSE endpoint directly; the handler
// keeps the URL and selector options together so templates remain render-only.
type LogsData struct {
	AppSlug           string
	AppStatus         string
	StreamURL         string
	ArchiveBase       string
	ArchiveURL        string
	ArchiveDate       string
	ArchiveInstanceID string
	ArchiveEnabled    bool
	Level             string
	Grep              string
	Since             string
	Deployment        string
	Deployments       []LogDeploymentItem
	Instances         []LogInstanceItem
}

// LogDeploymentItem is one deployment option in the logs filter.
type LogDeploymentItem struct {
	ID        string
	Status    string
	CreatedAt string
}

// LogInstanceItem is one instance option in the archived-log selector.
type LogInstanceItem struct {
	ID        string
	State     string
	StartedAt string
}

// EnvSecretsData is the dashboard-facing payload for the combined
// environment and secrets editor (/dashboard/apps/{slug}/env and
// /dashboard/apps/{slug}/secrets). Values for runtime env vars are shown
// because env is explicitly non-sensitive configuration; secret values are
// never projected and can only be supplied to a write or rotation form.
type EnvSecretsData struct {
	AppSlug                                string
	AppStatus                              string
	SelectedScope                          string
	WriteScope                             string
	ScopeOptions                           []string
	Env                                    []EnvItem
	Secrets                                []SecretItem
	EnvCount                               int
	EnvQuota                               int
	SecretCount                            int
	SecretQuota                            int
	EnvCSRF                                string
	SecretCSRF                             string
	Flash                                  string
	SecretReferences                       []SecretReferenceItem
	SecretReferenceEnvironments            []string
	SecretReferenceUnsupportedEnvironments []string
	SecretReferenceError                   string
}

type SecretReferenceItem struct {
	Environment, Key, Reference string
	Suppressed                  bool
}

// EnvItem is one editable, non-sensitive app environment variable.
type EnvItem struct {
	Scope     string
	Key       string
	Value     string
	CreatedAt string
	UpdatedAt string
}

// SecretItem is the write-only projection of an app secret. ValueHashPrefix
// is intentionally short so the page can help identify a row without
// disclosing its value; Managed is true for provider-owned credentials that
// reject customer delete/rotate mutations.
type SecretItem struct {
	Scope           string
	Key             string
	ValueHashPrefix string
	Kid             string
	CreatedAt       string
	UpdatedAt       string
	Managed         bool
}

// AppErrorsData is the dashboard-facing payload for the automatic error
// grouping page (/dashboard/apps/{slug}/errors). It mirrors the existing
// summary, drill-down, and first-sample API surfaces without exposing any
// unredacted request data.
type AppErrorsData struct {
	AppSlug             string
	AppStatus           string
	Plan                string
	PlanAllowed         bool
	WindowStart         string
	WindowEnd           string
	WindowClamped       bool
	Limit               int
	SummaryURL          string
	Window24hURL        string
	Window7dURL         string
	Items               []ErrorSummaryItem
	NextSummaryURL      string
	SelectedFingerprint string
	Detail              *ErrorDetail
	ErrorMessage        string
}

// ErrorSummaryItem is one grouped error fingerprint in the dashboard.
type ErrorSummaryItem struct {
	Fingerprint   string
	ErrorClass    string
	Route         string
	HTTPStatus    int32
	Count         int64
	RequestCount  int64
	FirstSeenAt   string
	LastSeenAt    string
	SampleMessage string
	TriageState   string
	DetailURL     string
}

// ErrorDetail contains the bounded request history and oldest sample for a
// selected fingerprint. Headers and messages are already redacted by the
// app-errors writer before they reach this projection.
type ErrorDetail struct {
	Fingerprint     string
	ErrorClass      string
	Route           string
	HTTPStatus      int32
	Requests        []ErrorRequestItem
	NextRequestsURL string
	Sample          *ErrorSample
	TriageState     string
}

// ErrorRequestItem is one redacted request associated with a fingerprint.
type ErrorRequestItem struct {
	RequestID     string
	ReceivedAt    string
	Route         string
	HTTPStatus    int32
	ErrorClass    string
	SampleMessage string
	DeploymentID  string
}

// ErrorSample is the oldest redacted request sample for a fingerprint.
type ErrorSample struct {
	RequestID         string
	ReceivedAt        string
	Route             string
	HTTPStatus        int32
	ErrorClass        string
	SampleMessage     string
	DeploymentID      string
	HeadersSample     map[string]string
	RedactionsApplied []string
}

// ScanSummary is the per-deploy grype scan summary
// (issue #464 / ADR-055). The full typed payload lives on
// the deployments row (state.Deployment.ScanResult +
// ScanStatus + ScannedAt); this struct is the dashboard's
// trimmed projection for the deploy list view (counts only,
// no CVE list — the list view would overflow with a 200-row
// CVE list per deployment).
type ScanSummary struct {
	Status    string // complete|failed|skipped
	ScannedAt string // RFC 3339 UTC; empty when not scanned
	Critical  int
	High      int
	Medium    int
	Low       int
	Unknown   int
}

// PreviewItem (ADR-095 PR-C / issue #272) is one row on the
// app detail page's preview-environments panel. The panel
// surfaces every preview app whose preview_of_slug matches the
// parent (apps.preview_of_slug), with status, the full preview
// URL ("https://pr-42-acme.gregale.dev"), the underlying
// PR number, and the current PR state (open / closed / stale /
// torn_down). Pre-format all labels at the handler edge so the
// template stays a pure renderer.
//
// Branch / HeadSHA are intentionally absent: the preview-app
// schema (migrations/00220_preview_app_columns.sql) only carries
// preview_of_slug / preview_pr_number / preview_pr_state /
// preview_expires_at; per-deploy source-ref details are out of
// scope for PR-C and arrive with the preview-deploy webhook
// follow-up tracked separately.
//
// URL is the FULL https form (matching apps-list appListItem.URL)
// so the rendered <a href> and the Copy URL button both hand the
// user a clickable absolute URL. A bare host label here would
// emit a relative href and a non-clickable clipboard copy.
type PreviewItem struct {
	Slug       string // preview app slug (e.g. "demo-pr-42")
	URL        string // full preview URL (e.g. "https://pr-42-demo.gregale.dev")
	PrNumber   int
	IsDev      bool
	PrState    string // closed vocab: open / closed / stale / torn_down
	CreatedAt  string // RFC 3339 UTC
	ExpiresAt  string // RFC 3339 UTC; empty when no TTL
	StateLabel string // pre-formatted chip label ("open", "closed", etc.)
	StateClass string // CSS class matching PrState for the chip
}

// DomainItem is the compact durable custom-domain projection rendered on an
// app detail page. The cert fields come from custom_domains, so a dashboard
// refresh does not block on a live TLS handshake.
type DomainItem struct {
	Domain           string
	Verified         bool
	CertStatus       string
	CertExpiresAt    string
	CertLastError    string
	DNSLastCheckedAt string
	DoctorURL        string
}

// AppDomainsData is the dashboard-facing payload for the per-app custom
// domains page. The page is read-only: domain mutations continue through the
// existing API/CLI paths, while this view combines durable TLS state with the
// cached domain-doctor observation.
type AppDomainsData struct {
	App          AppListItem
	Domains      []DomainPageItem
	WWWApexHint  string
	ErrorMessage string
}

// AppInstancesData is the dashboard-facing payload for the per-app
// instances page. The page combines the durable instance rows with the
// wake-boot event metadata and deployment lifecycle fields that already
// exist in the control plane. Lifecycle actions are app-scoped (park, wake,
// restart), because schedd owns the individual instance state machine.
type AppInstancesData struct {
	App          AppListItem
	AppStatus    string
	Instances    []InstancePageItem
	ActionCSRF   string
	Action       string
	WakeID       string
	ErrorMessage string
}

// JobsQueuesData is the dashboard-facing payload for the account-level jobs
// and queues page. Jobs, runs, and async invocation history are account-scoped;
// queue sections are app-scoped and include bounded pending/dead-letter samples.
type JobsQueuesData struct {
	RunPipelines            bool
	Jobs                    []JobPageItem
	Runs                    []JobRunPageItem
	Queues                  []QueuePageItem
	AsyncInvocations        []AsyncInvocationPageItem
	NextAsyncInvocationsURL string
	AsyncInvocationError    string
	SelectedApp             string
	ActionCSRF              string
	Action                  string
	SchedulePolicyCSRF      string
	ReplayFailedCSRF        string
	ScheduledWorkFlash      string
	ErrorMessage            string
}

// FailedEventsData backs the account-level Failed Events inbox. The handler
// reads the account-wide ledger so app-owned and account-owned failures share
// one bounded, newest-first view.
type FailedEventsData struct {
	Events       []FailedEventPageItem
	Apps         []AppListItem
	SelectedApp  string
	NextPageURL  string
	ActionCSRF   string
	Action       string
	ActionCount  int
	ErrorMessage string
}

// FailedEventPageItem is deliberately a display projection. Raw payload and
// error detail are bounded by the handler before reaching the template.
type FailedEventPageItem struct {
	ID             string
	EventDetailURL string
	AppSlug        string
	Source         string
	Origin         string
	ErrorKind      string
	Payload        string
	Headers        string
	ErrorDetail    string
	RetryCount     int
	FirstFailed    string
	LastFailed     string
	ReplayedAt     string
	Status         string
	// Replayable is false for an entry replay cannot redrive (event_route);
	// it can only be discarded.
	Replayable bool
}

// AppWebhooksData is the customer-facing projection for the per-app
// outbound-webhook page (issue #1397 / G8). Secrets are never projected;
// the page only carries the masked marker returned by the API contract.
type AppWebhooksData struct {
	App              AppListItem
	PlanAllowed      bool
	Events           []string
	RetryPolicies    []string
	Webhooks         []WebhookPageItem
	SelectedDelivery *WebhookDeliveryHistoryPageItem
	ActionCSRF       string
	Action           string
	ErrorMessage     string
}

// WebhookDeliveryHistoryPageItem is loaded only when a customer opens one
// delivery, keeping the subscription page's query count bounded.
type WebhookDeliveryHistoryPageItem struct {
	ID        string
	Event     string
	Attempts  []WebhookAttemptPageItem
	NextToken string
}

type WebhookAttemptPageItem struct {
	ReplayGeneration int
	AttemptNumber    int
	Outcome          string
	ResponseCode     int
	Error            string
	StartedAt        string
	DurationMS       int64
	NextAttemptAt    string
}

// AppLogDrainsData is the customer-facing delivery-health projection for one
// app. It intentionally contains only the masked destination and sanitized
// health summary; credentials and raw transport errors never reach a
// template.
type AppLogDrainsData struct {
	App          AppListItem
	PlanAllowed  bool
	Drains       []LogDrainPageItem
	ErrorMessage string
}

type LogDrainPageItem struct {
	ID        string
	Kind      string
	TargetURL string
	Enabled   bool
	// PlanPaused marks an enabled drain the app owner's plan does not cover,
	// which delivery leaves out until the plan covers it again.
	PlanPaused              bool
	Status                  string
	Active                  bool
	QueueDepth              int
	QueueCapacity           int
	PendingRecords          int
	PendingBytes            int64
	PendingBytesCapacity    int64
	DeadLetterTotal         int64
	OldestPendingAt         string
	DeliveredTotal          int64
	FailedTotal             int64
	DroppedTotal            int64
	RetriesTotal            int64
	StreamReconnectsTotal   int64
	GapsTotal               int64
	LastSuccessAt           string
	LastFailureAt           string
	LastError               string
	UpdatedAt               string
	AnalyticsComplete       bool
	AnalyticsFrom           string
	AnalyticsTo             string
	AnalyticsAvailable      bool
	AnalyticsDelivered      int64
	AnalyticsFailed         int64
	AnalyticsDropped        int64
	AnalyticsRetries        int64
	AnalyticsSuccessRate    string
	AnalyticsAverageLatency string
}

// TenantSurfacesData is the customer-facing projection for the per-app
// tenant-surface page (issue #1397 / G9). Hostname verification and durable
// certificate state are kept as display fields so the template never needs
// to know about pkg/state enums or timestamps.
type TenantSurfacesData struct {
	App            AppListItem
	PlanAllowed    bool
	FeatureEnabled bool
	Surfaces       []TenantSurfacePageItem
	ActionCSRF     string
	Action         string
	ErrorMessage   string
}

// TenantSurfacePageItem is one managed hostname surface and its bounded
// hostname list.
type TenantSurfacePageItem struct {
	ID            string
	Name          string
	CertKind      string
	Status        string
	CertState     string
	CertNotAfter  string
	CertLastError string
	CreatedAt     string
	UpdatedAt     string
	Hostnames     []TenantHostnamePageItem
}

// TenantHostnamePageItem is the safe dashboard projection of a hostname.
// Challenge tokens are deliberately omitted from the page.
type TenantHostnamePageItem struct {
	Hostname   string
	Verified   bool
	VerifiedAt string
	LastError  string
	TXTRecord  string
}

// MirrorsData is the customer-facing projection for the per-app traffic
// mirror page (issue #1397 / G9). Each rule carries the server-side aggregate
// counters for the last-hour summary window.
type MirrorsData struct {
	App          AppListItem
	PlanAllowed  bool
	Rules        []MirrorPageItem
	ActionCSRF   string
	Action       string
	ErrorMessage string
}

// MirrorPageItem is one mirror rule plus its comparison summary.
type MirrorPageItem struct {
	ID                    string
	SourceDeploymentID    string
	MirrorDeploymentID    string
	Percent               int
	Enabled               bool
	IncludeBody           bool
	AllowUnsafeMethods    bool
	RedactHeaders         []string
	AlwaysStrippedHeaders []string
	CreatedAt             string
	UpdatedAt             string
	Summary               MirrorSummaryPageItem
}

// MirrorSummaryPageItem mirrors api.MirrorSummaryResponse without exposing
// API package types to dashboard templates.
type MirrorSummaryPageItem struct {
	TotalInvocations                int64
	ChangedResponseCount            int64
	ChangedResponsePct              float64
	StatusDiffCount                 int64
	SchemaDiffCount                 int64
	BodyDiffCount                   int64
	MeanLatencyDiffMs               int64
	P99LatencyDiffMs                int64
	CrashCount                      int64
	IncompleteComparisonCount       int64
	SchedulerAdmissionTimeoutCount  int64
	SchedulerAdmissionRejectedCount int64
	SchedulerAdmissionErrorCount    int64
	WindowLabel                     string
}

// StorageData is the customer-facing projection for the per-app object
// storage page (issue #1397 / G10). Bucket placement stays deliberately
// small; provider names, credentials, leases, and physical bucket names are
// never sent to the template.
type StorageData struct {
	App              AppListItem
	Enabled          bool
	Configured       bool
	Regions          []string
	DefaultRegion    string
	MaxUploadBytes   int64
	MaxBucketsPerApp int
	Buckets          []StorageBucketPageItem
	SelectedBucketID string
	Prefix           string
	Cursor           string
	Objects          []StorageObjectPageItem
	NextCursor       string
	Usage            *StorageUsagePageItem
	ActionCSRF       string
	Action           string
	ErrorMessage     string
	SignedURL        *StorageSignedURLPageItem
}

// StorageBucketPageItem is the safe dashboard projection of an object bucket.
type StorageBucketPageItem struct {
	ID        string
	Name      string
	Scope     string
	Region    string
	State     string
	Public    bool
	ServeAt   string
	CreatedAt string
}

// StorageObjectPageItem is one bounded provider object-list row.
type StorageObjectPageItem struct {
	Key          string
	SizeBytes    int64
	LastModified string
}

// StorageUsagePageItem mirrors one row from GET /v1/usage/storage.
type StorageUsagePageItem struct {
	Day           string
	SnapshotBytes int64
	LayerBytes    int64
	TotalBytes    int64
}

// StorageSignedURLPageItem is shown only in the immediate response to the
// signed-URL form. It is never persisted or placed in a redirect query.
type StorageSignedURLPageItem struct {
	URL       string
	Method    string
	ExpiresAt string
}

// WebhookPageItem is one outbound webhook subscription plus a bounded slice
// of recent deliveries. Payloads are deliberately omitted from the dashboard
// projection because they may contain arbitrary customer data.
type WebhookPageItem struct {
	ID          string
	TargetURL   string
	EventFilter []string
	RetryPolicy string
	Enabled     bool
	CreatedAt   string
	UpdatedAt   string
	Deliveries  []WebhookDeliveryPageItem
	Health      *WebhookHealthPageItem
}

type WebhookHealthPageItem struct {
	PendingCount          int64
	InFlightCount         int64
	DeadCount             int64
	OldestOverdueAge      string
	ReceiverState         string
	ReceiverCooldownUntil string
	RecentSucceededCount  int64
	RecentDeadCount       int64
	RecentSuccessRate     string
}

// WebhookDeliveryPageItem is the safe, compact delivery ledger projection
// shown on the webhooks page. A retry action is rendered only for dead rows.
type WebhookDeliveryPageItem struct {
	ID               string
	Event            string
	Attempt          int
	Status           string
	LastError        string
	LastResponseCode int
	NextAttemptAt    string
	DeliveredAt      string
	CreatedAt        string
	Retryable        bool
}

// AppEdgeRulesData is the bounded, account-scoped projection rendered by the
// per-app edge-rules page. Rules and presets are read from the same Store
// paths used by the API; mutations are form adapters that delegate to those
// API handlers so validation and RFC7807 errors stay consistent.
type AppEdgeRulesData struct {
	App                    AppListItem
	Rules                  []EdgeRulePageItem
	CorsPresets            []CorsPresetPageItem
	Trace                  EdgeRuleTraceFormData
	ActionCSRF             string
	Action                 string
	SecurityHeadersEnabled bool
	ErrorMessage           string
	// Protection summarizes what the edge rejected over the last hour.
	Protection api.EdgeProtectionResponse
	// AttackModeAvailable is false while attack mode is not released to the
	// account (ADR-20261021220456 amendment 1); the card then offers no
	// switch to turn it on.
	AttackModeAvailable bool
	// ChallengeAvailable is false while the browser challenge is not released
	// to the account; the create form then offers no challenge kind.
	ChallengeAvailable bool
	// Lists are the account's edge rule lists, which every app's rules may
	// use; Versions are this app's recorded rule sets, newest first
	// (ADR-091 amendment 2026-10-30).
	Lists    []EdgeRuleListPageItem
	Versions []EdgeRuleVersionPageItem
	// Events is the ADR-964 security-events section.
	Events EdgeRuleEventsPageData
	// WAFReview is the WAF false-positive review (ADR-831 amendment 13).
	WAFReview EdgeWAFReviewPageData
	// Recipes is the protection-recipes section (ADR-986).
	Recipes []EdgeRuleRecipeView
	// RecipeAlerts is set when the plan includes alert rules, so recipe
	// forms offer "alert me".
	RecipeAlerts bool
	// Suggestions recommends recipes from the app's own traffic (ADR-20261020105000).
	Suggestions []EdgeRuleSuggestionView
	// WAFPromotions offers block for WAF rules whose review is clean
	// (ADR-20261020105000 amendment 2).
	WAFPromotions []EdgeWAFPromotionView
	// Hosts lists the hostnames the app serves and how many enabled rules
	// apply to each (ADR-1191), so an uncovered custom domain stands out.
	Hosts []EdgeRuleHostCoverage
	// Review lists log-mode rules to decide on and rules that went quiet
	// (ADR-20261020105001).
	Review []EdgeRuleReviewView
}

// EdgeRuleReviewView is one rule in the rule review (ADR-20261020105001). Status is
// one of the api.EdgeRuleReview* values; Matches and PerDay count from
// Since, the rule's last change or the start of the 7-day window.
type EdgeRuleReviewView struct {
	ID            string
	Label         string
	Match         string
	Status        string
	Since         string
	ObservedHours int64
	Matches       int64
	PerDay        int64
}

// EdgeRuleHostCoverage is one hostname of the app and the number of
// enabled edge rules that apply to it.
type EdgeRuleHostCoverage struct {
	Host   string
	Custom bool
	Rules  int
	// Selector names the companion, or the public listener when PublicPort
	// is set, that this <app>--<name> hostname reaches instead of the main
	// workload (ADR-069, ADR-176).
	Selector   string
	PublicPort bool
}

// EdgeRuleRecipeView is one protection recipe on the edge-rules page.
// Added is set when a rule created from the recipe already exists; Blocked
// explains why the account's plan cannot use the recipe's rule kind.
type EdgeRuleRecipeView struct {
	ID      string
	Title   string
	Summary string
	LogNote string
	Params  []EdgeRuleRecipeParamView
	Added   bool
	Blocked string
}

// EdgeRuleRecipeParamView is one input of a protection recipe form.
type EdgeRuleRecipeParamView struct {
	Name        string
	Label       string
	Help        string
	Default     string
	Placeholder string
	Required    bool
}

// EdgeWAFReviewPageData is the WAF false-positive review (ADR-831
// amendment 13). Show is set when the app has a kind=waf rule.
type EdgeWAFReviewPageData struct {
	Show         bool
	SinceLabel   string
	Scanned      int
	Truncated    bool
	Groups       []EdgeWAFReviewView
	ErrorMessage string
}

// EdgeWAFReviewView is one rule's detections by one CRS rule in one field on
// one path.
type EdgeWAFReviewView struct {
	Field            string
	RuleID           string
	RuleLabel        string
	RuleMode         string
	CRSRuleID        int
	Category         string
	Path             string
	Events           int
	Clients          int
	Assessment       string
	AssessmentLabel  string
	Reason           string
	ExampleRequestID string
	Excluded         bool
	// CanExclude shows the Exclude button: likely false positives only
	// (ADR-831 amendment 25).
	CanExclude bool
	// ExcludeField and ExcludePath limit the button's exclusion to where the
	// group matched (amendment 30); empty excludes the CRS rule everywhere
	// the WAF rule applies.
	ExcludeField string
	ExcludePath  string
}

// EdgeRuleEventsPageData is the filterable security-events table (ADR-964).
// Filter values echo the request; NextURL continues the listing.
type EdgeRuleEventsPageData struct {
	Rule         string
	Outcome      string
	Since        string
	SinceLabel   string
	Events       []EdgeRuleEventPageItem
	NextURL      string
	ErrorMessage string
}

// EdgeRuleEventPageItem is one sampled rule match.
type EdgeRuleEventPageItem struct {
	OccurredAt string
	RuleID     string
	RuleLabel  string
	Outcome    string
	Method     string
	HostPath   string
	ClientIP   string
	Country    string
	UserAgent  string
	RequestID  string
	// WAF summarizes a kind=waf detection (categories, CRS rules, score).
	WAF string
}

// EdgeRuleTraceFormData keeps the submitted request context and read-only
// simulation result on the edge-rules page. Result is nil until input passes
// validation and the current app rules can be loaded.
type EdgeRuleTraceFormData struct {
	Submitted    bool
	Host         string
	Path         string
	Method       string
	Headers      string
	BodyProvided bool
	ClientIP     string
	Country      string
	ErrorMessage string
	Result       *edgeruletrace.Result
}

// EdgeRuleListPageItem is one account edge rule list on the edge-rules page.
// Items is newline-separated for the edit textarea.
type EdgeRuleListPageItem struct {
	Name        string
	Kind        string
	Description string
	ItemCount   int
	Items       string
	UsedBy      int
}

// EdgeRuleVersionPageItem is one recorded rule-set version of the app.
type EdgeRuleVersionPageItem struct {
	Version    int
	RuleCount  int
	RecordedAt string
	Current    bool
}

// EdgeRulePageItem is a template-safe edge rule projection. ActionJSON is
// intentionally a display string rather than a parsed map so the dashboard
// never executes customer-provided JSON.
type EdgeRulePageItem struct {
	ID             string
	Kind           string
	MatchHost      string
	MatchPath      string
	MatchMethods   string
	Priority       int
	Enabled        bool
	ActionJSON     string
	ActionSummary  string
	CreatedAt      string
	UpdatedAt      string
	SecurityPreset bool
	// AppWide is set for a match_host "@app" rule (ADR-1191).
	AppWide bool
	// AttackMode is set for the app's attack-mode rule
	// (ADR-20261021220456), which changes only through its switch.
	AttackMode bool
	// EditActionJSON is the action in the shape the edit form sends back
	// (ADR-091 amendment 2026-10-30).
	EditActionJSON string
	// ADR-960/964: name, mode and 24 h hit counts.
	Name       string
	Mode       string
	Matched24h int64
	Logged24h  int64
	// ADR-20261020105001: matches over the last 7 days, as an SVG polyline of
	// 6-hour totals and their sum.
	SparkPoints string
	Matches7d   int64
	// Unreleased labels the gated features the rule uses that are not yet
	// available to the account (ADR-20261023113721); the edge does not
	// enforce them.
	Unreleased []string
}

// CorsPresetPageItem is the read-only preset summary shown beside an app's
// edge rules. AppID is empty for an account-wide preset.
type CorsPresetPageItem struct {
	ID               string
	Name             string
	Description      string
	Scope            string
	AllowOrigins     []string
	AllowMethods     []string
	AllowHeaders     []string
	ExposeHeaders    []string
	AllowCredentials bool
	MaxAgeSeconds    int
	CreatedAt        string
	UpdatedAt        string
}

// JobPageItem is the safe, read-only projection of one run-to-completion job.
type JobPageItem struct {
	ID               string
	Name             string
	Kind             string
	ImageRef         string
	Status           string
	RAMMB            int
	TaskTimeoutSec   int
	MaxParallelism   int
	RetryMax         int
	CreatedAt        string
	UpdatedAt        string
	Schedule         string
	Timezone         string
	OverlapPolicy    string
	DeadlineSeconds  int
	MissedRunsPolicy string
	FailureRulesJSON string
	PolicyCSRF       string
	PolicyURL        string
	Occurrences      []ScheduleOccurrencePageItem
	OccurrencesCount int
	HistoryAvailable bool
}

// JobRunPageItem is the compact run projection shown on the jobs page.
type JobRunPageItem struct {
	ID              string
	JobID           string
	JobName         string
	TriggerKind     string
	AggregateStatus string
	Tasks           int
	TasksSucceeded  int
	TasksFailed     int
	TasksCancelled  int
	TasksRunning    int
	DeadLetterCount int
	StartedAt       string
	FinishedAt      string
	CreatedAt       string
	Replayable      bool
	ReplayURL       string
	ReplayCSRF      string
}

// ScheduleOccurrencePageItem is the compact decision history shared by
// recurring Jobs and deployment-command Crons. Each entry shows the durable
// outcome and its reason, without task payloads or execution output.
type ScheduleOccurrencePageItem struct {
	ScheduledFor string
	DeadlineAt   string
	Status       string
	StatusClass  string
	Reason       string
	RunID        string
	TaskID       string
	InvocationID string
	BlockingID   string
}

// QueuePageItem combines queue counters with bounded samples for one app.
type QueuePageItem struct {
	App             AppListItem
	Depth           int
	InFlight        int
	PlanCap         int
	OldestPendingAt string
	Pending         []QueueMessageItem
	DeadLetters     []QueueMessageItem
}

// QueueMessageItem is a redacted/truncated dashboard projection of an
// invocation. Payloads are bounded before they reach the template.
type QueueMessageItem struct {
	ID         string
	CreatedAt  string
	FailedAt   string
	Attempts   int
	Payload    string
	LastError  string
	Replayable bool
}

// AsyncInvocationPageItem is the metadata-only dashboard projection of one
// durable asynchronous HTTP request. Payloads, headers, and results are
// intentionally omitted from the account-wide history table.
type AsyncInvocationPageItem struct {
	ID          string
	DetailURL   string
	AppSlug     string
	Method      string
	Path        string
	State       string
	StateClass  string
	Outcome     string
	Attempts    int
	CreatedAt   string
	CompletedAt string
}

// AsyncInvocationDetailData backs the account-scoped, metadata-only
// drill-down for one durable asynchronous HTTP request. Request and result
// bodies are intentionally omitted; operators can use the authenticated CLI
// when they explicitly need the full invocation record.
type AsyncInvocationDetailData struct {
	Invocation AsyncInvocationDetailItem
}

// AsyncInvocationDetailItem is the safe dashboard projection of one async
// invocation, including lifecycle settings and the configured completion
// destinations but excluding payloads, headers, and result bodies.
type AsyncInvocationDetailItem struct {
	ID                      string
	AppSlug                 string
	Method                  string
	Path                    string
	State                   string
	StateClass              string
	Outcome                 string
	Attempts                int
	CreatedAt               string
	DueAt                   string
	ReceivedAt              string
	CompletedAt             string
	DeadlineAt              string
	ResultRetentionUntil    string
	RetryPolicy             string
	LastError               string
	OnSuccessDestinationID  string
	OnSuccessDestinationURL string
	OnFailureDestinationID  string
	OnFailureDestinationURL string
}

// InstancePageItem is the safe dashboard projection of one instance. It
// deliberately carries no guest credentials or namespace internals; node,
// wake method, liveness restart count, and parked reason are the customer
// useful diagnostics from #1395 B6.
type InstancePageItem struct {
	ID                   string
	DeploymentID         string
	State                string
	StateClass           string
	StateGlyph           string
	StateLabel           string
	NodeID               string
	HostIP               string
	RAMMB                int
	WakeID               string
	WakeMethod           string
	WakeTier             string
	LivenessRestartCount int
	ParkedReason         string
	StartedAt            string
	LastRequestAt        string
	ParkedAt             string
	TerminalAt           string
}

// DomainPageItem is one custom-domain row on the app domains page.
type DomainPageItem struct {
	Domain           string
	Verified         bool
	VerifiedAt       string
	TXTRecord        string
	CertStatus       string
	CertExpiresAt    string
	CertLastError    string
	DNSLastCheckedAt string
	// DNSRecords are the records to publish (ADR-520): the TXT ownership
	// proof, the routing CNAME, and A/AAAA alternatives for a zone apex.
	DNSRecords []api.DNSRecordInstruction
	DoctorURL  string
	Doctor     *DomainDoctorSummary
}

// DomainDoctorSummary is the latest cached doctor result. The page does not
// trigger a network probe for every row; the doctor link performs the existing
// bounded refresh when the observation is missing or stale.
type DomainDoctorSummary struct {
	Healthy    bool
	Stale      bool
	ObservedAt string
	Checks     []DashboardDoctorCheck
}

// CronItem is one row on the app detail page's crons tab
// (issue #791 PR-E / ADR-090 §"Sub-decision 7"). The inline runs
// panel + fire-now form are projected into the same struct so the
// template is a pure renderer — handler does the formatting.
type CronItem struct {
	ID          string
	Schedule    string
	Path        string
	Enabled     bool
	LastFiredAt string // empty until first fire

	// Runs is the bounded last-N invocations for this cron
	// (default 10). Rendered inside a server-rendered <details> on
	// the app detail page so the customer can scan "Last 10 runs"
	// without leaving the page. Empty slice → template renders an
	// empty-state hint rather than zero rows.
	Runs []CronRunRow
	// RunsCount is len(Runs), exposed as a sibling field so the
	// Go html/template parser can render "Last N runs" in the
	// <details> summary without needing a FuncMap. The template
	// can't call `len` on a slice directly (no FuncMap wired),
	// so the handler computes it once and stores the integer.
	RunsCount int
	// FireNowConfirmToken is the per-request CSRF envelope for the
	// "Fire now" POST form. Mandated by handlers_dashboard.go's
	// CSRF middleware (delete-account uses the same shape, see
	// handlers_dashboard.go:915). Always set when the cron is
	// enabled; empty (zero) when disabled → template suppresses
	// the form.
	FireNowConfirmToken   string
	SchedulePolicyEnabled bool
	IsCommandCron         bool
	OverlapPolicy         string
	DeadlineSeconds       int
	MissedRunsPolicy      string
	FailureRulesJSON      string
	SchedulePolicyCSRF    string
	PolicyURL             string
	Occurrences           []ScheduleOccurrencePageItem
	OccurrencesCount      int
	HistoryAvailable      bool
	// Labels are the cron's labels (ADR-20261031100025); nil while the
	// account does not have resource labels.
	Labels map[string]string
}

// CronRunRow is one projected row inside CronItem.Runs. Pre-formatted
// at the handler edge so the template is a pure renderer (same
// pattern as RecentInstanceItem and InstanceChipDurationMS). The
// closed-vocabulary Outcome string matches api.CronRunOutcome — the
// handler projects both fields so the template never invents its own
// outcome label.
type CronRunRow struct {
	Glyph      string // "✓" | "✗" | "⟳" (running)
	StartedAt  string // pre-formatted HH:MM (relative-day suppressed for density)
	DurationMS string // "1.2s" | "980ms" | "timeout" | "—" — pre-formatted at handler
	Outcome    string // closed vocab matching api.CronRunOutcome
}

// AppRestartProgressData renders the status of one accepted fresh restart.
type AppRestartProgressData struct {
	App            AppListItem
	WakeID         string
	Status         *api.RuntimeConfigRestartStatusResponse
	Unavailable    string
	RefreshSeconds int
}

// AppCostsView is the preformatted, app-scoped cost card shown on the app
// detail page. The card contains attributed retained usage only; account
// invoices and application forecasts are not part of this view.
type AppCostsView struct {
	Month                 string
	SelectedMonth         string
	MaxMonth              string
	SelectionNotice       string
	KnownUsage            string
	AsOf                  string
	Unavailable           string
	Meters                []AppCostMeterView
	MissingBillComponents []string
	Comparison            *AppCostComparisonView
	ComparisonUnavailable string
	ComparisonCoverage    *AppCostComparisonCoverageView
}

type AppCostComparisonView struct {
	SelectedPeriod string
	PreviousPeriod string
	SelectedTotal  string
	PreviousTotal  string
	Difference     string
	Meters         []AppCostComparisonMeterView
}

type AppCostComparisonMeterView struct {
	Meter        string
	SelectedCost string
	PreviousCost string
	Difference   string
}

type AppCostComparisonCoverageView struct {
	SelectedPeriod string
	PreviousPeriod string
	Meters         []AppCostComparisonCoverageMeterView
}

type AppCostComparisonCoverageMeterView struct {
	Meter    string
	Selected string
	Previous string
}

type AppCostTrendData struct {
	Months      []AppCostTrendMonthView
	Unavailable string
}

type AppCostTrendMonthView struct {
	Month           string
	MonthURL        string
	ComputeCost     string
	EgressCost      string
	TotalCost       string
	CoverageStatus  string
	CoverageDetails string
	Unavailable     string
	ComputeBarWidth int
	EgressBarWidth  int
	ComputeNegative bool
	EgressNegative  bool
	Complete        bool
	Selected        bool
	Current         bool
}

type AppCostMeterView struct {
	Meter    string
	Quantity string
	NetCost  string
	Coverage string
	Drivers  []AppCostDriverView
}

type AppCostDriverView struct {
	Name     string
	Quantity string
	NetCost  string
}

// AppCostsOverviewData is the account-wide retained cost ranking for a UTC
// month. Costs remain attributed to stable application IDs; source coverage is
// account-wide and is repeated on each row for clear spreadsheet-like reading.
type AppCostsOverviewData struct {
	Month                 string
	SelectedMonth         string
	MaxMonth              string
	Sort                  string
	AsOf                  string
	KnownUsageTotal       string
	AppAttributedTotal    string
	SelectionNotice       string
	Unavailable           string
	MissingBillComponents []string
	Apps                  []AppCostOverviewRow
}

type AppCostOverviewRow struct {
	Slug            string
	URL             string
	Lifecycle       string
	ComputeCost     string
	EgressCost      string
	TotalCost       string
	CoverageStatus  string
	CoverageClass   string
	CoverageDetails string
}

// AppDetailData combines the bits the app detail page renders.
type ProductionRolloutHistoryData struct {
	Page      api.ProductionRolloutHistory
	Repair    *ProductionRolloutRepairView
	Status    string
	AttemptID string
	Limit     string
	AllURL    string
	NextURL   string
	Notice    string
}

type ProductionRolloutRepairView struct {
	StartCommand         string
	ResumeCommand        string
	PublishCommand       string
	PublishURL           string
	PublishCSRF          string
	PublishNotice        string
	RevalidateURL        string
	RevalidateCSRF       string
	AwaitingRevalidation bool
	VerifyCommand        string
	Submission           *api.PromotionRepairSubmission
	PullRequest          string
	PreviewURL           string
	PreviewStatus        string
	Verification         *api.PreviewVerificationResponse
	Production           *RolloutRepairProductionView
}

type RolloutRepairProductionView struct {
	Status, ReviewURL, PromotionAttempt string
	CanReview                           bool
	Verification                        *api.PromotionServingVerification
}

type AppDetailData struct {
	// AnnouncedCaptures is the banner for profile captures the platform
	// took on its own or that an OOM kill followed (ADR-1155); nil hides it.
	AnnouncedCaptures  *AnnouncedProfileCapturesView
	ProductControlURL  string
	ProfilingAvailable bool
	// ApplicationAuth shows the application Auth screens' link, a dark
	// launch (api.ApplicationAuthEnabled).
	ApplicationAuth bool
	App             AppListItem
	Manifest        ManifestView
	AppCosts        *AppCostsView
	// RefreshQuery preserves the selected app-detail filters when an SSE
	// event refreshes the page content.
	RefreshQuery     string
	AnalyticsGroupBy string
	AnalyticsRoute   string
	AnalyticsMethod  string
	// Operational is the same read-only summary returned to gregale inspect.
	Operational *api.AppOperationalSummary
	// GitHubConnection is the account-scoped GitHub App binding for this
	// app. A nil value means the status read failed; the dashboard keeps
	// the rest of the app page usable and renders a degraded notice.
	GitHubConnection *GitHubConnectionView
	DeploymentChecks *DeploymentCheckPolicyView
	// EffectiveLimits is the customer-visible resource and request
	// envelope derived from the app plus its current plan.
	EffectiveLimits             api.AppEffectiveLimits
	ConfiguredResources         api.AppConfiguredResources
	Deployments                 []DeploymentItem
	ProductionRollout           *api.ActiveProductionRollout
	ProductionRolloutReadFailed bool
	ProductionRolloutHistory    *ProductionRolloutHistoryData
	ProductionRolloutHistoryURL string
	Crons                       []CronItem
	// Workflows is the bounded recent-run view for the app detail page.
	// It intentionally carries step status and operator-facing errors, but
	// never the workflow input/output payloads.
	Workflows []WorkflowRunItem
	// Previews (ADR-095 PR-C / issue #272) lists every preview app
	// whose preview_of_slug matches this app's slug. Empty when
	// this app is itself a preview (or a production app with no
	// previews); the template renders a single "no preview
	// environments yet" hint in the empty case. The panel is
	// suppressed entirely for a preview row (the parent already
	// surfaces its previews) so a preview-of-preview loop can't
	// occur.
	Previews []PreviewItem
	// PreviewEnvironment is present only for the root of a recorded GitHub
	// PR preview. Legacy, developer, and sibling previews omit the panel.
	PreviewEnvironment *PRPreviewEnvironmentView
	// Domains carries the app's legacy custom-domain bindings and their
	// durable certificate lifecycle (issue #1397 / F1).
	Domains []DomainItem
	// FiredFlash is the post-redirect banner surfaced after a
	// dashboard cron fire-now POST. Values:
	//   "ok"    — handler redirected with ?fired=1
	//   "error" — handler redirected with ?fired=error
	//   "disabled", "busy", "suspended", "plan" — a refusal with its reason
	// Empty string → no banner. The template's empty-state branch
	// suppresses the banner entirely so a fresh page load renders
	// the section without any success/error chrome.
	FiredFlash         string
	ScheduledWorkFlash string
	SchedulePolicyCSRF string
	// RollbackConfirmToken is the named CSRF token shared by the
	// deployment rollback forms on the app detail page.
	RollbackConfirmToken string
	// RollbackFlash is the post-redirect banner for the app rollback form.
	// Values are "ok", "error", or empty.
	RollbackFlash string
	// RecentInstances is the most recent N wake rows for this app
	// (parked → waking → running → …). Each carries its WakeID so
	// operators can paste the ID from a gateway response header
	// (`x-faas-wake-id`) and find which run it was. The list is
	// derived from ListInstancesForApp ordered DESC by started_at;
	// if the store returns no rows (cold-install, fully parked),
	// the section renders as empty and the template shows a hint.
	RecentInstances []RecentInstanceItem
	// Metrics is the per-app Prometheus snapshot (issue #273 / ADR-042).
	// nil = skip the section entirely (Prometheus not configured, or
	// the fetch failed non-fatally). When non-nil with RequestCount=0
	// the template renders an "no requests in this window" empty
	// state instead of a row of zeros. Source is the same
	// "prometheus" / "degraded: <err>" vocabulary the public status
	// page uses so the dashboard has one empty-state path.
	Metrics *AppMetricsView
	// SLOApp is the per-app SLO panel (issue #696 / ADR-082,
	// dashboard follow-up PR). nil = skip the section entirely
	// (the fetch failed non-fatally OR the window query-string was
	// invalid). When non-nil with the "degraded:" prefix on Source
	// the template renders the same empty-state badge the Metrics
	// card uses. The window is echoed via SLODuration so the
	// page's window-selector tab strip knows which tab is active.
	SLOApp *views.AppSLOView
	// CustomSLOs are the app's ADR-747 SLOs with their budget position;
	// nil skips the "Your SLOs" table.
	CustomSLOs []views.CustomSLOView
	// SyntheticChecks are the app's ADR-748 checks with recent results;
	// nil skips the "Synthetic checks" table.
	SyntheticChecks []views.SyntheticCheckView
	// SLODuration is the page-level helper that surfaces the
	// current SLO window ("1h" / "24h" / "7d") and the as-of
	// timestamp. The template uses the window to mark the
	// active tab in the window-selector nav; the timestamp is
	// pre-formatted at the handler edge so the template stays
	// a pure renderer.
	SLODuration views.SLOStamp
	// RequestAnalytics is the durable request_telemetry rollup shown below
	// the live Prometheus panels. nil means the plan does not include the
	// telemetry retention feature or the best-effort read failed.
	RequestAnalytics *RequestAnalyticsView
	// DiscoveredRoutes is the persistent, opt-in API route catalog. The
	// dashboard keeps the rest of the app page available if this read fails.
	DiscoveredRoutes DiscoveredRoutesView
	// RouteInsights is the route insights panel (ADR-20261020161310); nil
	// when the plan has no request telemetry, so no insights are evaluated.
	RouteInsights *RouteInsightsView
	// Alerts is the per-app (and account-wide) alert-rule snapshot
	// (issue #396 / ADR-045, PR 4). nil means the apid dashboard
	// query failed non-fatally (the page renders the "Alerts"
	// section as a warning); an empty slice renders the empty-state
	// line. RecentDeliveries per rule is capped at 5 by the handler.
	Alerts *AlertDetailData
	// Presets is the per-app alert-preset catalog rendered as a
	// grid between the Alerts panel and the recent-deliveries
	// sub-table (issue #1233 / ADR-123). Each row carries the
	// closed-set fields the form needs (DisplayName,
	// DefaultCooldownMinutes, etc.) plus the dashboard-side
	// Enabled boolean (= EnabledInCatalog && AccountPlanMeetsMinimum).
	// Disabled rows render as a greyed card with a "coming soon"
	// badge — the same affordance the enable endpoint returns
	// 400 alert_preset_disabled on. Below-minimum-plan rows
	// render with an "upgrade to <plan>" hint so a Hobby customer
	// sees what api_down would do without a clickable Enable.
	Presets []AlertPresetItem
}

// PreAuthProtectionData is the read-only per-app protection view. The policy
// and observation DTOs come from the same contracts as the public API; no
// source identity or login-target digest is included.
type PreAuthProtectionData struct {
	AppSlug          string
	Config           *api.PreAuthRateLimitConfig
	Configured       bool
	Observations     api.PreAuthObservationsResponse
	RangeOptions     []PreAuthRangeOption
	DecisionPolicies []api.PreAuthPolicyObservation
	TargetPolicies   []api.PreAuthPolicyObservation
	NoActivity       bool
}

type PreAuthRangeOption struct {
	Value    string
	Selected bool
}

// GitHubConnectionView is the safe customer-facing projection of a GitHub
// installation and app binding. It intentionally contains no installation
// credentials; the CSRF token is only the short-lived form envelope used by
// the dashboard's sync and disconnect actions.
type GitHubConnectionView struct {
	Available                    bool
	State                        string
	Health                       string
	Connected                    bool
	GitHubLogin                  string
	RepoFullName                 string
	ProductionBranch             string
	LastReconciledAt             string
	LastReconcileError           string
	LastReconcileRepositoryCount int
	LastReconcileDetachedCount   int
	Activity                     *GitHubActivityView
	CSRFToken                    string
	Flash                        string
}

// GitHubActivityView is the customer-facing projection of recent GitHub
// ingress and Check Run synchronization. Status labels and links are
// prepared by the handler so templates never reconstruct provider URLs.
type GitHubActivityView struct {
	WebhookDeliveries []GitHubWebhookActivityView
	CheckUpdates      []GitHubCheckActivityView
	CanRetry          bool
}

type GitHubWebhookActivityView struct {
	EventType   string
	Status      string
	StatusClass string
	CommitShort string
	CommitURL   string
	ReceivedAt  string
	Guidance    string
}

type GitHubCheckActivityView struct {
	DeploymentID  string
	DeploymentURL string
	Status        string
	StatusClass   string
	CommitShort   string
	UpdatedAt     string
	Guidance      string
}

// WorkflowRunItem is the dashboard projection of one durable workflow run.
// Timestamps are pre-formatted at the handler edge so the template remains
// a pure renderer and does not need date helpers.
type WorkflowRunItem struct {
	ID           string
	WorkflowName string
	Status       string
	CurrentStep  string
	CreatedAt    string
	StartedAt    string
	FinishedAt   string
	LastError    string
	Steps        []WorkflowStepItem
}

// WorkflowStepItem is the safe, compact projection of one workflow step.
// Input and output are deliberately omitted from the dashboard surface.
type WorkflowStepItem struct {
	Name    string
	Status  string
	Attempt int
	Error   string
}

// DeploymentDetailData is the dashboard-facing payload for
// /dashboard/apps/{slug}/deployments/{id} — the per-deploy grype
// scan drill-down page (issue #464 / ADR-055 / PR-A). The shape
// mixes the dashboard's existing DeploymentItem (the header line:
// id, kind, status, created_at) with an optional Scan pointer
// projected from state.Deployment by the handler. nil Scan means
// the deploy is mid-pipeline (status: live but the scan hasn't
// landed yet) — the template renders "scan pending" on the nil;
// non-nil Scan carries the full typed payload (severity counts,
// CVE list, error string on failed).
//
// We redefine the scan payload here (rather than importing
// pkg/api.ScanResult) so pkg/dashboard stays free of api-package
// imports — the same package-isolation rule that drove
// AppListItem vs pkg/api's app-shaped DTO. The handler
// (cmd/apid/handlers_dashboard.go::renderDeploymentDetail) is
// the only thing that materialises this struct from the wire
// types.
//
// Stages (ADR-117 v2 follow-on, A2): the closed-6-stage
// post-stream summary the customer sees via `gregale deploys show
// <id>`. nil Stages means the row was created before the
// jsonb column existed (migrations/00302) OR the jsonb is empty
// for an in-flight deploy — the template omits the section
// entirely. non-nil Stages carries a pre-rendered HTML block
// (handler-edge projection via pkg/dashboard/stages) so the
// template only inlines the result and needs zero FuncMap wiring.
//
// PreviewURL (issue #976 / ADR-122 / SAFE-RELEASES-C.3) is the
// read seam for the per-deployment preview URL
// `deploy-{N}-{slug}.gregale.dev`. Populated by the dashboard
// handler via the same Store call chain the apid
// getDeploymentURL handler uses; nil when the deployment is
// NOT preview-active (failed/superseded) so the template
// renders the "preview closed" chip in place of a copy
// button. Alive=false still carries a non-nil pointer with
// Host="" — the same shape api.DeploymentPreviewURL returns.
type DeploymentDetailData struct {
	ShowRebuild bool
	// OOMCaptureURL links an OOM-failed deployment to the heap capture taken
	// before the kill (ADR-1155); empty when none exists.
	OOMCaptureURL               string
	ProfileCheck                *api.ProfileDeploymentCheck
	CanaryProfileSignal         *api.CanaryProfileSignal
	CanaryProfileTraffic        *ProfileTrafficView
	CanaryProfileHistoryEnabled bool
	CanaryProfileHistory        []ProfileCanaryHistoryEntry
	CanaryProfileHistoryMoreURL string
	CanaryProfileHistoryError   string
	App                         AppListItem
	Deployment                  DeploymentItem
	// BuildPlan is the persisted zero-config profile selected for this
	// deployment. Keeping it separate from DeploymentItem lets list rows
	// stay compact while failed-deployment detail pages explain the
	// start/port/health assumptions behind a diagnosis.
	BuildPlan *BuildPlanView
	Scan      *ScanPayload
	Stages    *StagePayload
	// CanRollback is true for a superseded deployment that can be
	// selected as the rollback target. The handler binds the form to
	// the same app-scoped rollback endpoint used by the app detail
	// page; keeping the gate in the view model prevents a stale or
	// failed row from rendering a misleading action.
	CanRollback bool
	// RollbackConfirmToken is the named CSRF envelope consumed by
	// POST /dashboard/apps/{slug}/rollback. It is empty when
	// CanRollback is false.
	RollbackConfirmToken string
	// HostingReceipt is the durable post-readiness evidence emitted by
	// imaged. It is optional because older deployments and non-API
	// deployment paths may not have a receipt yet.
	HostingReceipt *HostingReceiptView
	// PreviewURL carries the resolved per-deployment preview
	// URL. nil when the deployment doesn't exist or belongs to
	// another account (handler already 404s in that case).
	// Non-nil with Alive=false on failed/superseded rows so
	// the template renders the closed-state copy.
	PreviewURL      *DeploymentPreviewURL
	PreviewResponse *PreviewResponseView
	// CanRetry drives the per-stage retry form
	// (deployment_detail.html:280). True when the deployment
	// row is in a failed terminal state AND the jsonb
	// stage_state carries a recoverable failed-stage name
	// (cmd/apid/dashboard_retry_deployment.go::failedStageFromJSON).
	// False otherwise — the form is hidden, not disabled, so
	// the page layout doesn't shift row-by-row.
	CanRetry bool
	// RetryFromStage is the from_stage query param + hidden
	// form input mirrored on the retry POST
	// (`/dashboard/apps/{slug}/deployments/{id}/retry?from=<stage>`).
	// Empty when CanRetry is false.
	RetryFromStage string
	// DeploymentRetryCSRF is the sealed
	// (action="retry_deployment", account_id) form token the
	// handler re-validates via
	// middleware.VerifyAuthenticated in
	// cmd/apid/dashboard_retry_deployment.go::dashboardRetryDeployment.
	// Empty when CanRetry is false.
	DeploymentRetryCSRF string
	// DeploymentAudit is the per-deployment audit timeline
	// (issue #976 / ADR-122 / SAFE-RELEASES-E.2 + production
	// leveling Stream A). Newest-first; capped at
	// listDeploymentAuditLimitDefault rows in the handler.
	// nil/empty → the template renders the empty-state block.
	// Each row carries a pre-rendered SeverityClass so the
	// template can pick a CSS palette without re-implementing
	// the kind→severity mapping.
	DeploymentAudit []DeploymentAuditRow
}

type PreviewResponseView struct {
	DeploymentCommitSHA        string
	SelectedPRHead             string
	Action                     string
	CSRF                       string
	Path                       string
	Unavailable                bool
	Previous                   *api.PreviewVerificationResponse
	StartRepairCommand         string
	FailureEvidence            *api.PreviewRequestEvidence
	FailureEvidenceUnavailable bool
	BrowserReproductionCommand string
	Result                     *api.DeploymentResponseCheckResult
	ShareAction                string
	ShareCSRF                  string
	SharePath                  string
	ShareURL                   string
	ShareExpiresAt             string
	ShareRevoked               bool
	CanShareBrowser            bool
	BrowserAction              string
	BrowserCSRF                string
	BrowserURL                 string
	BrowserExpiresAt           string
	BrowserRevoked             bool
	Feedback                   *api.PreviewFeedback
	FeedbackUnavailable        bool
	FeedbackAction             string
	FeedbackCSRF               string
	NewFeedbackID              string
	CanResolveFeedback         bool
}

// BuildPlanView is the dashboard-safe projection of api.BuildPlan. It
// intentionally contains only inferred, non-secret source metadata so the
// dashboard can show customers what zero-config chose without exposing
// environment values or build internals.
type BuildPlanView struct {
	Framework  string
	Runtime    string
	Version    string
	Entrypoint string
	Port       int
	HealthPath string
	Class      string
}

// HostingReceiptView is the dashboard-safe projection of the durable API
// hosting receipt. The raw receipt stays on the API/state boundary; this
// view keeps the template focused on the fields that answer "is it ready,
// what was checked, and what artifact went live?" without exposing storage
// internals such as the rootfs key.
type HostingReceiptView struct {
	AppURL                   string
	SourceKind               string
	SourceURL                string
	CommitSHA                string
	ImageDigest              string
	ProfileVersion           string
	Framework                string
	FrameworkVer             string
	Port                     int
	HealthPath               string
	SmokeStatus              string
	SmokePath                string
	SmokeStatusCode          int
	SmokeLatencyMS           int64
	SmokeVerifiedAt          string
	SmokeErrorCode           string
	SmokeError               string
	RouteCheckSetStatus      string
	RouteCheckDocumentSHA256 string
	RouteChecks              []HostingRouteCheckView
}

// HostingRouteCheckView is the safe deployment-page projection of one
// OpenAPI-selected candidate route check. It intentionally omits transport
// request IDs and other receipt fields the page does not need.
type HostingRouteCheckView struct {
	Method     string
	Path       string
	Status     string
	StatusCode int
	LatencyMS  int64
	VerifiedAt string
	ErrorCode  string
	Error      string
}

// DeploymentAuditRow is the dashboard-local projection of one
// pkg/state.DeploymentAudit row. The internal id (BIGINT) stays
// server-side — the dashboard keys the timeline by (at, kind,
// actor). SeverityClass maps the kind to a CSS palette name
// (info / warn / high) so the template can branch on a single
// string instead of re-implementing the kind→severity mapping.
//
// DataPretty is the verbatim jsonb payload pretty-printed (or
// the empty string when the row has no data) — same shape as
// audit_events.html's DataPretty.
type DeploymentAuditRow struct {
	At            time.Time
	Kind          string
	Actor         string
	SeverityClass string
	DataPretty    string
}

// DeploymentAuditSeverityClass maps a deployment_audit row's
// closed-set kind to the dashboard's CSS palette name. The
// mapping mirrors the wider audit events palette
// (.high / .warn / .info) so the deployment timeline block
// reuses the same color chips without a new palette. Exported
// because the handler's projection edge lives in
// cmd/apid/handlers_dashboard.go, outside this package.
//
// Mapping (issue #976 / ADR-122 / SAFE-RELEASES-E.2 closed set):
//
//	high → deploy.rolled_back (customer-affecting state flip)
//	warn → deploy.traffic_changed / deploy.health_probe_failed
//	info → everything else (deploy.created / source_ref / etc.)
func DeploymentAuditSeverityClass(kind string) string {
	switch kind {
	case "deploy.rolled_back":
		return "high"
	case "deploy.traffic_changed", "deploy.health_probe_failed":
		return "warn"
	default:
		return "info"
	}
}

// PrettyAuditData renders the verbatim jsonb payload of a
// deployment_audit row for the dashboard timeline block. Kept as
// an exported free function (not a method on DeploymentAuditRow)
// so the handler's projection edge stays the single source of
// truth for the data-pretty render — same pattern as
// audit_events.html's DataPretty field (cmd/apid/audit_receiver.go
// project side). Returns the empty string when the payload is
// nil/empty so the template renders the "—" muted placeholder.
//
// Pretty-printing uses encoding/json.Indent; the cost is bounded
// by listDeploymentAuditLimitDefault rows × jsonb size, which is
// trivial at the dashboard's 50-row cap.
func PrettyAuditData(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, raw, "", "  "); err != nil {
		// Unparseable jsonb — fall through to the verbatim
		// string so the operator sees something instead of
		// a missing column.
		return string(raw)
	}
	return buf.String()
}

// DeploymentPreviewURL is the dashboard-local mirror of
// pkg/api.DeploymentPreviewURL (issue #976 / ADR-122 /
// SAFE-RELEASES-C.3). Carries only the fields the template
// needs — Host, URL, Alive — so pkg/dashboard stays free of
// pkg/api imports. Host and URL are empty when Alive=false OR
// when the deployment-preview zone is disabled
// (wire.DeployWildcardSuffix == "").
type DeploymentPreviewURL struct {
	Host  string
	URL   string
	Alive bool
}

// StagePayload is the dashboard-local mirror of the closed-6-stage
// post-stream summary (ADR-117 §3, migration 00302). BodyHTML is
// the pre-rendered `<section class="stage-timeline">…</section>`
// block the template inlines via {{ .Data.Stages.BodyHTML }} —
// rendered at the handler edge (cmd/apid/handlers_dashboard.go::
// dashboardStagePayload) so the template stays a pure renderer
// and pkg/dashboard stays free of html/template FuncMap wiring.
//
// Status / TerminalAt are surfaced as plain fields so the
// template can branch on the deployment's terminal state (e.g.
// to render a "live" pill even when the section's footer doesn't
// include the timestamp). The customer-facing footer copy lives
// inside BodyHTML so the template can't drift from the CLI's
// text renderer.
//
// Failure (ADR-117 §Production-ready follow-on, C4) is a
// handler-edge whycopy projection for failed rows. When the
// deployment row's ErrorCode is in the CodeStage* set, the
// handler calls pkg/whycopy.Decorate against the typed
// api.Problem to lift title/hint/why/fix prose, then renders
// the cluster-A `.error-explanation` HTML block alongside the
// timeline. nil Failure omits the section in the template;
// non-nil Failure carries the pre-rendered, html/template-safe
// fragment. The seam lives at the handler edge so pkg/dashboard
// stays free of pkg/whycopy and pkg/api imports.
type StagePayload struct {
	BodyHTML           template.HTML
	Status             string
	TerminalAt         time.Time
	FailureExplanation *StageFailureExplanation
}

// StageFailureExplanation is the pre-rendered structured
// hint/why/fix block for one failed deployment row. Mirrors the
// cluster-A `.error-explanation` CSS convention
// (pkg/dashboard/templates/deployment_detail.html). All fields
// carry html-escaped strings so the template can inline them via
// {{ .Hint | safeHTML }} without a template.HTML cast (cluster A
// precedent at pkg/dashboard/views/render.go:274/311).
type StageFailureExplanation struct {
	Title string
	Hint  string
	Why   string
	Fix   string
}

// DomainDoctorView (ADR-120 Tier A2) is the dashboard-facing
// payload for the per-domain doctor drill-down at
// /dashboard/apps/{slug}/domains/{domain}/doctor. Mirrors the
// wire api.DomainDoctorReport shape (pkg/api/dto.go) so the
// dashboard renders the same 5 checks the CLI's `gregale
// domains doctor <domain>` prints. The handler is the
// per-domain data source — see
// cmd/apid/handlers_dashboard.go::renderDomainDoctor.
//
// Checks carries one row per Render-style probe (DNS record
// found / points to Gregale / TLS certificate / CAA permits /
// IPv6 conflict). Status is the closed enum {ok, fail, pending,
// na} from pkg/api/dto.go::DomainDoctorCheck — the dashboard
// uses the same vocabulary so the badge classes in
// domain_doctor.html match the CLI's glyph table without a
// mapping helper. Healthy is the "all checks OK" boolean the
// doctor returns; Stale flips on when the observation row is
// older than FAAS_DOMAIN_DOCTOR_TTL_SECONDS and the handler
// triggered a synchronous re-probe.
type DomainDoctorView struct {
	App        AppListItem
	Domain     string
	AppID      string
	Healthy    bool
	Stale      bool
	ObservedAt string
	Checks     []DashboardDoctorCheck
}

// DashboardDoctorCheck is one row of the DomainDoctorView.Cheks
// slice — the dashboard-local mirror of pkg/api.DomainDoctorCheck.
// The field set is the wire DTO verbatim (Name, Status, Detail,
// Observed, Remediation, CheckedAt) so a future wire-DTO
// regen can swap the type without rewriting the template.
type DashboardDoctorCheck struct {
	Name        string
	Status      string
	Detail      string
	Observed    string
	Remediation string
	CheckedAt   string
}

// ScanPayload is the dashboard-local mirror of the per-deploy
// grype scan payload. Status is the closed enum
// {complete, failed, skipped, pending} — the dashboard reads
// the same vocabulary pkg/api.ScanResult uses so the chips are
// uniform across the list view (app_detail.html) and the
// detail view (deployment_detail.html).
//
// Vulnerabilities is the dashboard's "top 10" view (handler-edge
// cap in cmd/apid/handlers_dashboard.go::dashboardScanPayload);
// TotalCount carries the pre-truncation count so the template
// can render the AC #3 "Showing N of M" copy + a "View full scan"
// link to GET /v1/deployments/{id}/scan. TotalCount == len(
// Vulnerabilities) when the underlying scan had ≤ dashboardScanTopN
// findings (the common case for small base images).
type ScanPayload struct {
	Status          string
	ScannedAt       string
	ScannerVersion  string
	ImageDigest     string
	SeverityCounts  SeverityBucket
	Vulnerabilities []VulnerabilityRow
	TotalCount      int
	Error           string
}

// SeverityBucket mirrors the CRITICAL|HIGH|MEDIUM|LOW|UNKNOWN
// buckets the dashboard reads off the deploy list chips too.
// Kept as a flat struct (not a map) so go's html/template can
// render `.Data.Scan.SeverityCounts.Critical` directly without
// a map lookup.
type SeverityBucket struct {
	Critical int
	High     int
	Medium   int
	Low      int
	Unknown  int
}

// VulnerabilityRow is one row in the deployment-detail CVE
// table. Trimmed from pkg/api.Vulnerability to the columns the
// dashboard renders (id, severity, package, version, fixed_in,
// paths). Paths is empty when the scan matched a package
// without per-file locations — the template renders "—" on the
// empty case (the existing dashboard convention for blank
// cells, see FormatAlertError for the truncation precedent).
type VulnerabilityRow struct {
	ID       string
	Severity string
	Package  string
	Version  string
	FixedIn  string
	Paths    []string
}

// AlertDetailData is the dashboard-facing payload for the alert-rules
// panel. The shape matches what pkg/dashboard/templates/app_alerts.html
// renders — one row per rule with up to 5 most-recent deliveries.
// FailureSource / Metric / Comparison / Threshold / WindowSpec are
// already strings in state.AlertRule (closed vocabularies) so the
// template renders them directly; no enum mapping needed on this
// surface (the API DTO side does the normalisation per PR 3).
type AlertDetailData struct {
	// Rules is the alert-rule list scoped to the current app +
	// account-wide. The handler filters state.Store.ListAlertRulesForAccount
	// down to rule.AppID == app.ID || rule.AppID == "" — the same
	// visibility filter the public API uses (handlers_alerts.go).
	Rules []AlertItem
	// Channels are the account's ADR-749 notification channels with their
	// last delivery outcome; empty hides the table.
	Channels []AlertChannelItem
}

// AlertChannelItem is one row of the dashboard's "Notification channels"
// table. Fields are pre-formatted at the handler edge.
type AlertChannelItem struct {
	Name, Kind, Target string
	LastResult         string // "delivered 3m ago", "failed 1h ago: …", "never used"
	LastClass          string // "ok" | "bad" | "dim"
}

// AlertItem is one row on the dashboard's "Alerts" panel. RecentDeliveries
// is rendered underneath the rule row so operators see the last 5
// dispatch attempts without leaving the page. Status on AlertDelivery
// is "delivered" / "failed" / "pending"; LastError is truncated at
// the handler edge so a 32 KiB SSRF-rejected URL doesn't blow the
// dashboard layout.
type AlertItem struct {
	Rule             state.AlertRule
	RecentDeliveries []state.AlertDelivery
	// LastFiredAtLabel is a pre-formatted relative timestamp
	// ("3m ago" / "just now" / "—") computed at the handler edge so
	// the template stays a pure renderer. Empty until LastFiredAt
	// goes non-zero.
	LastFiredAtLabel string
	// DeliversTo names the rule's destinations: "webhook" and/or its
	// notification channel names (ADR-749).
	DeliversTo string
}

// AlertPresetItem is one card on the dashboard's "Alert presets"
// grid (issue #1233 / ADR-123). The shape mirrors api.AlertPresetResponse
// with two dashboard-side booleans pre-computed by the handler:
// Enabled (the click-vs-coming-soon gate) and MeetsPlan (the
// below-minimum-plan gate). Both feed the same UX the API
// surfaces — the dashboard never asks for a value the server
// would 400/402 on. AppSlug is the calling app's slug so the
// form's POST URL is one template variable, not three.
type AlertPresetItem struct {
	Name                   string
	DisplayName            string
	Description            string
	Category               string
	Metric                 string
	Comparison             string
	Threshold              float64
	WindowSpec             string
	DefaultCooldownMinutes int
	MinimumPlan            string
	EnabledInCatalog       bool
	// Enabled is the dashboard-side AND of EnabledInCatalog and
	// the customer's plan >= preset.MinimumPlan. When false, the
	// card renders as "coming soon" (greyed) and the Enable button
	// is suppressed.
	Enabled bool
	// MeetsPlan is the per-row plan-tier check. When false, the
	// card renders with an "upgrade to <plan>" hint instead of the
	// Enable button — distinct from Enabled so the user knows
	// whether the preset is staged-for-future (Enabled=false,
	// MeetsPlan=true) or plan-gated (Enabled=true, MeetsPlan=false).
	MeetsPlan bool
	// AppSlug is the calling app's slug. The form's POST URL is
	// /apps/{AppSlug}/alert-presets/{Name}/enable (form-encoded,
	// NOT JSON — see the dashboard handler at cmd/apid/handlers_dashboard.go).
	AppSlug string
	// EnableConfirmToken is the per-card CSRF token minted by
	// middleware.IssueForAuthenticated against
	// (action="enable_alert_preset", acct.ID). The dashboard form
	// renders it as a hidden <input name="csrf_token"> so the
	// form-encoded POST handler at cmd/apid/dashboard_preset_enable.go:72
	// (middleware.VerifyAuthenticated) accepts the submission.
	// Empty on cards that don't render a form (coming-soon /
	// upgrade-required) — no token needed there.
	EnableConfirmToken string
	// TestAlertConfirmToken is the per-card CSRF envelope for the
	// "Send test alert" form (issue #1233 / ADR-123 PR-C commit 2).
	// Separate from EnableConfirmToken because the verifier seals
	// (action, account_id) and refuses cross-action replays — sharing
	// the envelope would let a replayed enable-click attempt a
	// dispatch. Empty on cards where the test button does not
	// render (card is not yet instantiated or is plan-gated).
	TestAlertConfirmToken string
	// Instantiated is true when the customer has already enabled
	// this preset for this app — i.e. an alert_rules row exists
	// whose name begins with the catalog's DisplayName + " (".
	// Populated by the handler edge in
	// cmd/apid/handlers_dashboard.go::fetchDashboardPresets using a
	// single ListAlertRulesForAccount scan (the per-account row
	// count is bounded by AlertRuleLimitPerAccount = 100 on Scale).
	// When true the card renders a "Send test alert" button (issue
	// #1233 / ADR-123 PR-C commit 2) instead of the enable form;
	// when false the enable form stays as-is.
	Instantiated bool
	// RuleID is the alert_rules.id of the instantiated rule, when
	// Instantiated=true. Empty otherwise. Wired into the test-button
	// form action as a hidden <input> so the sidebar-style 308
	// redirect on the dashboard side doesn't need to carry the id
	// in the URL.
	RuleID string
	// Explanation is the dashboard-side "What does this alert mean?"
	// panel (issue #1233 / ADR-123 PR-C commit 3). Populated by the
	// handler edge via presetwhy.Decorate(p.Name, 0) — observed=0
	// keeps the static prose, which is what the preset grid renders
	// (the Observed renderer takes over in the alert-detail panel).
	// nil when the preset name has no presetwhy catalog row — the
	// template uses `with` to skip the <details> panel cleanly.
	Explanation *presetwhy.Explanation
}

// alertDeliveryErrorLimit caps the LastError string we render on the
// dashboard so a rejected SSRF URL ("http://10.0.0.1:8080/...: egress
// denied: …") doesn't blow the panel column width.
const alertDeliveryErrorLimit = 200

// FormatAlertError trims LastError to alertDeliveryErrorLimit bytes.
// The handler applies this before handing to the template; the
// helper is exported because cmd/apid/handlers_dashboard.go is
// outside pkg/dashboard and needs to reach it. Kept as a thin
// formatter rather than a method on AlertDelivery so the truncation
// policy is testable in isolation (pkg/dashboard/dashboard_test.go).
func FormatAlertError(s string) string {
	if len(s) <= alertDeliveryErrorLimit {
		return s
	}
	return s[:alertDeliveryErrorLimit-1] + "…"
}

// RelativeTime labels a timestamp with a coarse "just now / Nm ago /
// Nh ago" string suitable for the dashboard's "Last fired" column.
// Negative diffs (clock skew) render as "just now" rather than
// "<future>". Exported for the same reason as FormatAlertError;
// cmd/apid/handlers_dashboard.go applies it on the data-loader side
// before the template renders.
func RelativeTime(t time.Time, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		m := int(d / time.Minute)
		return fmt.Sprintf("%dm ago", m)
	default:
		h := int(d / time.Hour)
		if h < 48 {
			return fmt.Sprintf("%dh ago", h)
		}
		return t.UTC().Format("2006-01-02")
	}
}

// AppMetricsView is the dashboard-facing snapshot of one app's
// metrics (issue #273 / ADR-042). Numbers are pre-formatted; the
// template renders them via plain {{printf "%g" .}}. P50/P95/P99 are
// the 2xx-class only — failures surface as ErrorRatePct. WakeP95MS is
// the FLEET p95; the dashboard template labels it as such.
type AppMetricsView struct {
	Range                 string // echoed window, e.g. "5m"
	Source                string // "prometheus" / "degraded: <reason>"
	RequestCount          int64
	LatencyP50MS          float64
	LatencyP95MS          float64
	LatencyP99MS          float64
	ErrorRatePct          float64
	ColdStartPct          float64
	WakeP95MS             float64
	CacheHitRatePct       float64
	CacheHitRateAvailable bool
	ErrorBudgetPct        float64
	ErrorBudgetAvailable  bool
	WakeP95Unavailable    bool // too few fleet wakes for a p95 (Hunt 12 H12-40)
}

// RequestAnalyticsView is the dashboard-facing projection of the customer
// request analytics API. It deliberately mirrors only aggregate fields;
// request IDs and trace data belong to the debugger surface.
type RequestAnalyticsView struct {
	Omitted               []string
	GroupBy               string
	Since                 string
	From                  string
	Until                 string
	WindowClamped         bool
	Requests              int64
	ErrorRequests         int64
	ErrorRatePct          float64
	ColdBoots             int64
	P50MS                 int
	P95MS                 int
	P99MS                 int
	Routes                []RequestAnalyticsRouteView
	Groups                []RequestAnalyticsGroupView
	GroupsLimit           int
	GroupsTruncated       bool
	RoutesLimit           int
	RoutesTruncated       bool
	DependenciesTruncated bool
	ComputeCost           *RequestAnalyticsComputeCostView
	DeploymentCosts       *RequestAnalyticsDeploymentCostBreakdownView
	AsOf                  string
	Bucket                string
	SelectedRoute         string
	SelectedMethod        string
	SelectedQuery         string
	TimeseriesURL         string
	LatencySparkline      views.LatencySparklineView
	LatencySparklineHTML  template.HTML
	ErrorSparkline        []appmetrics.SparklinePoint
	ErrorSparklineHTML    template.HTML
	ColdBootSparkline     []appmetrics.SparklinePoint
	ColdBootSparklineHTML template.HTML
	// TelemetryGaps lists why the window may be missing requests; empty
	// when every gateway delivered it or when it could not be judged.
	TelemetryGaps []string
}

type RequestAnalyticsComputeCostView struct {
	EstimatedEUR               string
	AllocatedEUR               string
	UnallocatedEUR             string
	OtherRoutesEUR             string
	OtherRoutesRequests        int64
	OtherRoutesRequestSharePct float64
	RateEUR                    string
	RequestCount               int64
}

type RequestAnalyticsDeploymentCostBreakdownView struct {
	EstimatedEUR   string
	AllocatedEUR   string
	UnallocatedEUR string
	OtherEUR       string
	OtherRequests  int64
	OtherSharePct  float64
	RequestCount   int64
	Deployments    []RequestAnalyticsDeploymentCostView
}

type RequestAnalyticsDeploymentCostView struct {
	DeploymentID             string
	Revision                 string
	Tag                      string
	CreatedAt                string
	Requests                 int64
	RequestSharePct          float64
	EstimatedEUR             string
	GuestCPUAvailable        bool
	GuestCPUAvgMS            int
	GuestCPUMeasuredRequests int64
	GuestCPUChangeAvailable  bool
	GuestCPUChangePct        float64
	GuestCPUComparedTo       string
	GuestCPURegression       bool
}

type RequestAnalyticsGroupView struct {
	Value         string
	Method        string
	Requests      int64
	ErrorRequests int64
	ErrorRatePct  float64
	ColdBoots     int64
	P50MS         int
	P95MS         int
	P99MS         int
}

type RequestAnalyticsRouteView struct {
	Route                       string
	Method                      string
	Requests                    int64
	ErrorRequests               int64
	ErrorRatePct                float64
	ColdBoots                   int64
	P50MS                       int
	P95MS                       int
	P99MS                       int
	ColdRequestP95MS            int
	ColdRequestP95Available     bool
	WakeBootP95MS               int
	WakeBootP95Available        bool
	GuestExecutionP50MS         int
	GuestExecutionP95MS         int
	GuestExecutionAvailable     bool
	GuestCPUAvgMS               int
	GuestCPUP95MS               int
	GuestPeakRSSMaxMB           int
	GuestResourceUsageAvailable bool
	DependencySamples           int64
	DependencyRequests          int64
	Dependencies                []api.RequestAnalyticsDependency
	DeploymentObservations      []RequestAnalyticsRouteDeploymentView
	OtherDeploymentRequests     int64
	OtherDeploymentComputeEUR   string
	EstimatedComputeCostEUR     string
	RequestSharePct             float64
	TrendURL                    string
	// DebugURL opens the read-only request explorer filtered to this route.
	DebugURL string
}

type RequestAnalyticsRouteDeploymentView struct {
	DeploymentID             string
	Revision                 string
	Tag                      string
	CreatedAt                string
	Requests                 int64
	RequestSharePct          float64
	EstimatedComputeEUR      string
	GuestCPUAvailable        bool
	GuestCPUAvgMS            int
	GuestCPUMeasuredRequests int64
	GuestCPUChangeAvailable  bool
	GuestCPUChangePct        float64
	GuestCPUComparedTo       string
	GuestCPURegression       bool
}

// DiscoveredRoutesView is the customer-facing projection of the durable API
// inventory. Available is false when the store read fails or the capability
// is unavailable; an available empty slice means no routes have been recorded.
type DiscoveredRoutesView struct {
	Available bool
	CapHit    bool
	Routes    []DiscoveredRouteItem
}

// DiscoveredRouteItem is one observed method and route template, with
// inventory timestamps formatted by the handler for the dashboard.
type DiscoveredRouteItem struct {
	Method       string
	Path         string
	FirstSeen    string
	LastSeen     string
	RequestCount int64
	Contract     string
	Policy       string
}

// RouteInsightsView is the app page's route insights panel
// (ADR-20261020161310): active insights with their one-click fixes, and the
// ones resolved in the last seven days.
type RouteInsightsView struct {
	// Available is false when the best-effort read failed.
	Available bool
	Active    []RouteInsightItem
	Resolved  []RouteInsightItem
	// CSRF is the named token the fix forms post.
	CSRF string
	// Flash reports the last fix: "fixed", "changed" or "error".
	Flash       string
	FlashDetail string
}

// RouteInsightItem is one insight; FixID and FixSummary are empty when the
// platform has no fix to apply.
type RouteInsightItem struct {
	ID              string
	KindLabel       string
	Method          string
	Route           string
	Message         string
	FirstDetectedAt string
	ResolvedAt      string
	FixedAt         string
	FixID           string
	FixSummary      string
}

// DebugPageData is the server-rendered production debugger surface for one
// app. The API/CLI remain the automation interface, while the dashboard adds
// a CSRF-protected replay action and a bounded status projection for the
// invocation it just queued.
type DebugPageData struct {
	ProfilingAvailable  bool
	AppSlug             string
	Plan                string
	PlanAllowed         bool
	Since               string
	WindowStart         string
	WindowEnd           string
	WindowClamped       bool
	Route               string
	DeploymentID        string
	Status              int
	ColdBoot            *bool
	ColdBootFilter      string
	ConsumerID          string
	MinLatencyMS        int
	Cursor              string
	NextCursor          string
	Complete            bool
	NextPageURL         string
	ErrorMessage        string
	ActionMessage       string
	ActionError         bool
	ReplayCSRF          string
	Regressions         []DebugRegressionView
	Deployments         []DebugDeploymentView
	Compare             *DebugCompareView
	Requests            []DebugRequestView
	Selected            *DebugRequestDetailView
	Replay              *DebugReplayView
	ReplayPoll          int
	ReplayPollActive    bool
	ReplayPollExhausted bool
	Coverage            *DebugCoverageView
	DependencyHistory   *DebugDependencyLatencyHistoryView
	CriticalPathHistory *DebugCriticalPathHistoryView
	Running             *DebugRunningView
	RunningError        string
	DebugStatus         *DebugStatusView
}

// DebugStatusView is the dashboard projection of GET
// /v1/apps/{slug}/debug/status (ADR-1447 amendment): one verdict for the
// window, the release explanation, and links to the requests behind them.
type DebugStatusView struct {
	Verdict        string
	VerdictLabel   string
	Headline       string
	Since          string
	Requests       int64
	ServerErrors   int64
	P95MS          int
	Regressions    int
	TracingEnabled bool
	Release        string
	Examples       []DebugStatusRequestView
	Failures       []DebugStatusRequestView
	// OOMKills lists the window's out-of-memory kills (ADR-121), newest
	// first; OOMKillsTotal counts all of them and OOMFix is the remedy.
	OOMKills      []string
	OOMKillsTotal int
	OOMFix        []string
	CLICommand    string
}

// DebugStatusRequestView links one request from the status card to its
// evidence on the same page.
type DebugStatusRequestView struct {
	ReceivedAt string
	Label      string
	URL        string
}

// DebugRunningView is the dashboard projection of the bounded scheduler
// explanation returned by GET /v1/apps/{slug}/debug/running. It intentionally
// keeps the evidence shape intact: the page reports observed causes and
// freshness, without inferring savings or inventing a more specific owner.
type DebugRunningView struct {
	Since             string
	WindowStart       string
	WindowEnd         string
	RetentionClamped  bool
	Current           []DebugRunningCauseView
	CurrentObservedAt string
	Config            DebugRunningConfigView
	History           []DebugRunningObservationView
	HistoryTruncated  bool
	HasObservation    bool
	CLICommand        string
}

// DebugRunningConfigView is the configuration context shown next to the
// observed causes. Values are retained even when no blocker was observed.
type DebugRunningConfigView struct {
	ConfiguredMinInstances int
	EffectiveMinInstances  int
	PrewarmMinInstances    int
	IdleTimeoutSeconds     int
}

// DebugRunningObservationView is one bounded scheduler observation in the
// dashboard history table.
type DebugRunningObservationView struct {
	ObservedAt             string
	RunningInstances       int
	ConfiguredMinInstances int
	EffectiveMinInstances  int
	PrewarmMinInstances    int
	IdleTimeoutSeconds     int
	Degraded               bool
	Causes                 []DebugRunningCauseView
}

// DebugRunningCauseView is a human-readable projection of one observed
// running-state cause. The code remains visible for CLI/API correlation.
type DebugRunningCauseView struct {
	Code                 string
	Label                string
	Summary              string
	InstanceCount        int
	OpenConnections      int64
	TailTasks            int
	Mode                 string
	WorkloadClass        string
	LastActivityAt       string
	IdleDeadline         string
	Request              *DebugRunningRequestView
	FlowTopology         []DebugRunningFlowView
	FlowTopologyDegraded bool
}

// DebugRunningFlowView is the dashboard-safe projection of one bounded,
// endpoint-only flow summary attached to an open-connection cause.
type DebugRunningFlowView struct {
	InstanceID string
	Protocol   string
	RemoteIP   string
	RemotePort uint16
	State      string
	Direction  string
	Count      int64
}

// DebugRunningRequestView is the dashboard-safe projection of the nearest
// retained request telemetry representative attached to a request-activity
// cause. RequestURL points back into the request evidence panel.
type DebugRunningRequestView struct {
	TelemetryID  string
	DeploymentID string
	Route        string
	Method       string
	TraceID      string
	ReceivedAt   string
	Count        int
	WakeID       string
	InstanceID   string
	MatchDeltaMS int64
	RequestURL   string
}

// DebugCoverageView is the template-safe projection of observed debugger
// signal coverage. It reports retained evidence availability, not an
// inferred percentage of all gateway requests.
type DebugCoverageView struct {
	Since               string
	WindowStart         string
	WindowEnd           string
	PlanRetentionDays   int
	TelemetryRows       int64
	RepresentedRequests int64
	ErrorRequests       int64
	TraceLinked         DebugCoverageSignalView
	SpanEvidence        DebugCoverageSignalView
	WakeEvidence        DebugCoverageSignalView
	GuestEvidence       DebugCoverageSignalView
	OldestTelemetryAt   string
	LatestTelemetryAt   string
	// RequestsNotRetained is the requests analytics counted that the
	// debugger did not keep; 0 when none or unknown (ADR-127 amendment
	// 2026-11-05).
	RequestsNotRetained int64
}

type DebugCoverageSignalView struct {
	Rows     int64
	Requests int64
	RatePct  float64
}

// DebugDeploymentView is a bounded deployment option for the dashboard
// compare panel. The list is derived from observed telemetry, so deployments
// without traffic are deliberately not presented as comparable.
type DebugDeploymentView struct {
	ID          string
	Label       string
	FirstSeenAt string
	LastSeenAt  string
	RowCount    int64
}

// DebugCompareView is the server-rendered projection of the public compare
// contract. It keeps the dashboard free of API response JSON and includes
// preformatted deltas so templates do not need arithmetic helpers.
type DebugCompareView struct {
	SourceID     string
	MirrorID     string
	Route        string
	Compared     bool
	Rows         []DebugCompareRouteView
	ErrorMessage string
}

type DebugCompareRouteView struct {
	Route       string
	SourceP50MS int
	SourceP95MS int
	SourceP99MS int
	SourceN     int64
	MirrorP50MS int
	MirrorP95MS int
	MirrorP99MS int
	MirrorN     int64
	DeltaP95MS  int
	Factor      string
}

// DebugReplayView is the template-safe status projection for a debugger
// replay invocation. Result fields are copied from the gateway's bounded
// comparison envelope; raw request payloads and customer headers are never
// rendered here.
type DebugReplayView struct {
	ID                 string
	State              string
	LastError          string
	CreatedAt          string
	CompletedAt        string
	HasResult          bool
	SourceDeploymentID string
	MirrorDeploymentID string
	SourceStatusCode   int
	MirrorStatusCode   int
	SourceLatencyMS    int
	MirrorLatencyMS    int
	StatusDiff         bool
	Crashed            bool
}

// DebugRegressionView carries the bounded regression observation plus a
// stable link to the affected request list. Keeping the URL pre-built avoids
// introducing template helper functions for query escaping.
type DebugRegressionView struct {
	DeploymentID    string
	Route           string
	State           string
	P95MS           int
	P95BaseMS       int
	AffectedCount   int
	Factor          string
	FirstDetectedAt string
	LastDetectedAt  string
	RequestsURL     string
	CompareURL      string
	// Kind is latency, errors or latency_and_errors; ErrorRatePct and
	// ErrorRateBasePct are the route's HTTP 5xx share after and before the
	// deployment, preformatted ("12.5").
	Kind             string
	HasErrors        bool
	HasLatency       bool
	ErrorRatePct     string
	ErrorRateBasePct string
	ErrorCount       int
}

// DebugRequestView is one row in the debugger request table.
type DebugRequestView struct {
	ID              string
	DeploymentID    string
	Route           string
	Method          string
	Status          int
	LatencyMS       int
	Count           int
	ColdBoot        bool
	TraceID         string
	WakeID          string
	InstanceID      string
	ReceivedAt      string
	GuestRuntime    string
	GuestDurationMS int
	GuestOutcome    string
	GuestErrorClass string
	ConsumerID      string
	DetailURL       string
}

// DebugRequestDetailView is the selected request drill-down. Spans and the
// explanation are already bounded/redacted by the API handler's shared
// projection, so the dashboard never renders raw customer attributes.
type DebugRequestDetailView struct {
	Request                    DebugRequestView
	Regression                 *DebugRegressionView
	Correlation                []DebugCorrelationStageView
	CorrelationComplete        bool
	CriticalPath               *DebugCriticalPathView
	DependencyLatency          []DebugDependencyLatencyView
	DependencyLatencyTruncated bool
	Timeline                   []DebugTimelineEventView
	Waterfall                  []DebugWaterfallSpanView
	WaterfallComplete          bool
	Spans                      []DebugSpanView
	SpansTruncated             bool
	Explanation                string
	EvidenceStatus             string
	Findings                   []DebugEvidenceFindingView
	Recommendations            []DebugEvidenceRecommendationView
	GeneratedAt                string
	// ProfileCaptureURL links the stack snapshot taken while the request was
	// in flight (ADR-1155 slow_request capture), when one exists.
	ProfileCaptureURL string
	// Logs are the request's own log lines, matched by trace ID.
	Logs          []DebugLogLineView
	LogsTruncated bool
}

// DebugLogLineView is one bounded log line attached to request evidence.
type DebugLogLineView struct {
	OccurredAt string
	Source     string
	Level      string
	Stream     string
	Message    string
}

// DebugCriticalPathView is the template-safe projection of the selected
// causal span path. Exclusive time is the uncovered portion of a span after
// overlapping direct children are removed.
type DebugCriticalPathView struct {
	DurationMS         int64
	Complete           bool
	SpanCount          int
	SlowestSpanID      string
	SlowestSpanName    string
	SlowestExclusiveMS int64
	Spans              []DebugCriticalPathSpanView
}

type DebugCriticalPathSpanView struct {
	SpanID         string
	ParentSpanID   string
	Name           string
	Kind           string
	DependencyType string
	DependencyKind string
	Status         string
	StartTime      string
	EndTime        string
	DurationMS     int64
	ExclusiveMS    int64
}

// DebugDependencyLatencyView is the template-safe projection of one
// bounded request dependency aggregate. Total duration is not additive
// critical-path time because child spans may overlap.
type DebugDependencyLatencyView struct {
	Type            string
	Kind            string
	Name            string
	Calls           int
	Errors          int
	TotalDurationMS int64
	MaxDurationMS   int64
}

// DebugDependencyLatencyHistoryView is the template-safe projection of the
// bounded historical dependency endpoint. It keeps the current-vs-baseline
// comparison visible without exposing raw span attributes or destinations.
type DebugDependencyLatencyHistoryView struct {
	Since               string
	WindowStart         string
	WindowEnd           string
	Complete            bool
	Truncated           bool
	TelemetryRows       int64
	RepresentedRequests int64
	SpanSamples         int64
	Dependencies        []DebugDependencyLatencyHistoryItemView
	Edges               []DebugDependencyImpactEdgeView
}

type DebugDependencyLatencyHistoryItemView struct {
	Type                   string
	Kind                   string
	Name                   string
	Calls                  int64
	ErrorCalls             int64
	ErrorRatePct           float64
	P50MS                  int64
	P95MS                  int64
	P99MS                  int64
	ExclusiveP50MS         int64
	ExclusiveP95MS         int64
	ExclusiveP99MS         int64
	BaselineP95MS          int64
	CurrentP95MS           int64
	P95DeltaMS             int64
	BaselineExclusiveP95MS int64
	CurrentExclusiveP95MS  int64
	ExclusiveP95DeltaMS    int64
	RegressionFactor       float64
	Regression             bool
	BaselineErrorRatePct   float64
	CurrentErrorRatePct    float64
	ErrorRateDeltaPct      float64
}

type DebugDependencyImpactEdgeView struct {
	From                   DebugCriticalPathSegmentView
	To                     DebugCriticalPathSegmentView
	Exemplars              []DebugDependencyImpactExemplarView
	Calls                  int64
	ErrorCalls             int64
	ErrorRatePct           float64
	P50MS                  int64
	P95MS                  int64
	P99MS                  int64
	ExclusiveP50MS         int64
	ExclusiveP95MS         int64
	ExclusiveP99MS         int64
	BaselineP95MS          int64
	CurrentP95MS           int64
	P95DeltaMS             int64
	BaselineExclusiveP95MS int64
	CurrentExclusiveP95MS  int64
	ExclusiveP95DeltaMS    int64
	RegressionFactor       float64
	Regression             bool
	BaselineErrorRatePct   float64
	CurrentErrorRatePct    float64
	ErrorRateDeltaPct      float64
}

type DebugDependencyImpactExemplarView struct {
	RequestID  string
	RequestURL string
	TraceID    string
	Window     string
	ReceivedAt string
	DurationMS int64
	HTTPStatus int
	Error      bool
	Count      int64
}

// DebugCriticalPathHistoryView is the template-safe projection of bounded
// historical critical-path aggregates. It intentionally keeps the path as
// redacted span identities rather than rendering raw trace attributes.
type DebugCriticalPathHistoryView struct {
	Since               string
	WindowStart         string
	WindowEnd           string
	Complete            bool
	Truncated           bool
	TelemetryRows       int64
	RepresentedRequests int64
	PathSamples         int64
	CriticalPaths       []DebugCriticalPathHistoryItemView
}

type DebugCriticalPathHistoryItemView struct {
	Signature                  string
	Segments                   []DebugCriticalPathSegmentView
	DominantSegment            *DebugCriticalPathSegmentView
	DominantSegmentExclusiveMS int64
	Exemplars                  []DebugCriticalPathExemplarView
	Calls                      int64
	ErrorCalls                 int64
	ErrorRatePct               float64
	P50MS                      int64
	P95MS                      int64
	P99MS                      int64
	BaselineCalls              int64
	CurrentCalls               int64
	BaselineP95MS              int64
	CurrentP95MS               int64
	P95DeltaMS                 int64
	RegressionFactor           float64
	Regression                 bool
	BaselineErrorRatePct       float64
	CurrentErrorRatePct        float64
	ErrorRateDeltaPct          float64
	RequestsURL                string
}

type DebugCriticalPathExemplarView struct {
	RequestID                  string
	TraceID                    string
	Window                     string
	ReceivedAt                 string
	DurationMS                 int64
	HTTPStatus                 int
	Error                      bool
	Count                      int64
	DominantSegment            *DebugCriticalPathSegmentView
	DominantSegmentExclusiveMS int64
	RequestURL                 string
}

type DebugCriticalPathSegmentView struct {
	Type string
	Kind string
	Name string
}

// DebugEvidenceFindingView is the template-safe projection of one
// evidence-backed synthesis finding.
type DebugEvidenceFindingView struct {
	Code       string
	Title      string
	Detail     string
	Confidence string
}

// DebugEvidenceRecommendationView is the template-safe projection of one
// bounded next action suggested by the debugger.
type DebugEvidenceRecommendationView struct {
	Action string
	Detail string
}

// DebugCorrelationStageView is the template-safe projection of one
// edge-to-billing request stage. Missing and partial statuses are rendered
// explicitly so the dashboard does not imply that an absent signal was fast.
type DebugCorrelationStageView struct {
	Phase         string
	Status        string
	StartedAt     string
	CompletedAt   string
	DurationMS    int64
	EvidenceCount int
	Reason        string
	Approximate   bool
}

// DebugTimelineEventView is the template-safe projection of a deterministic
// request timeline marker. Raw wake-event payloads are never rendered.
type DebugTimelineEventView struct {
	At          string
	Phase       string
	Kind        string
	Actor       string
	Summary     string
	DurationMS  int64
	Status      int
	Approximate bool
}

// DebugSpanView is the template-safe subset of an OTel span summary.
type DebugSpanView struct {
	Name        string
	Kind        string
	DurationMS  int64
	Status      string
	DBStatement string
	TraceID     string
	SpanID      string
}

// DebugWaterfallSpanView is the template-safe timing projection of one
// retained span. OffsetPct and WidthPct are precomputed so the template only
// emits bounded numeric style values; raw span attributes never reach it.
type DebugWaterfallSpanView struct {
	Name         string
	Kind         string
	Status       string
	DBStatement  string
	SpanID       string
	ParentSpanID string
	StartTime    string
	EndTime      string
	DurationMS   int64
	Depth        int
	OffsetPct    string
	WidthPct     string
}

// RecentInstanceItem is one row of the Recent Wakes table on the
// dashboard app-detail page.
//
// ADR-123: Trigger / QueuedCount / ConcurrencyAtAdmit surface
// the wake-boot telemetry from the jsonb `events.data` payload.
// Source: LEFT JOIN LATERAL against the first wake.boot_started
// event for the wake_id (gated by the existing events_wake_id_idx
// partial index from migration 00114). Empty/zero values are
// rendered as em-dash per the existing convention for absent
// fields — pre-ADR-123 fleet rows have no wake.boot_started yet.
//
// PR-A extends the row with AtCapacity (the bool stamped by
// pkg/sched.Engine.admitGate's wakeAdmit branch — closes the
// "2/2 at concurrency limit" reference line) and ReadyInMS
// (millisecond delta between boot_started.at and boot_completed.at
// — closes the "Ready in: 112 ms" reference line). Both surface
// naturally as columns in the dashboard table; em-dash on zero
// for pre-PR-A fleet rows.
type RecentInstanceItem struct {
	ID                 string // instance row PK (stable across wakes)
	WakeID             string // per-wake UUIDv7; distinct from ID
	State              string // wire vocabulary; the template badge maps parked → sleeping
	StartedAt          string // empty when not yet started
	LastRequestAt      string // empty when no traffic yet
	Trigger            string // ADR-123 — pkg/sched/triggers.go closed enum
	QueuedCount        int    // ADR-123 — ledger.Concurrency at admit
	ConcurrencyAtAdmit int    // ADR-123 — same reading; 0 = cold start
	AtCapacity         bool   // PR-A — true when admitted at the plan's per-app MaxConcurrency ceiling
	AtCapacityPresent  bool   // PR-A — true when the at_capacity key was present in jsonb (false = absent; em-dash)
	ReadyInMS          int    // PR-A — wall-clock boot_started → boot_completed delta in ms; 0 if still booting or rejected
}

// WakeTimelinePageData is the /dashboard/apps/{slug}/wake-timeline
// page payload (PR-A follow-on to ADR-123, per the spec §17 G17
// follow-on subsection). Renders one page per app with a 24h summary
// card (wake count + trigger histogram + at-capacity count/%) plus a
// "Recent wakes" body table — the same column set the app-detail
// recent-wakes table exposes, but with up to 50 rows instead of 10
// and a summary header pre-aggregated at the handler edge.
//
// The dashboard does NOT use html/template FuncMap
// (pkg/dashboard/dashboard.go:903 — templates parsed via
// template.New("").ParseFS). Following the stages pattern, every
// HTML block is pre-rendered at the handler edge:
//
//   - RenderTable is the views.RenderWakeTimelineTable output
//     (one static <table> chassis, all values escaped via
//     template.HTMLEscapeString before the chassis cast).
//   - TriggerHistogramHTML is the views.RenderTriggerHistogram
//     output, pre-sorted by trigger key so the rendered text is
//     stable across requests (snapshot diff = nil).
//
// AtCapacityPct is rounded to 0 decimals at the template edge
// ("{{printf \"%.0f\" .Data.AtCapacityPct}}") — the dashboard
// never needs a finer-grained number for an at-cap readout.
//
// WakeCountWithMeta is the denominator the at-cap% uses (vs
// WakeCount24h which includes pre-ADR-123 fleet rows that lack a
// boot_started event). When WakeCountWithMeta < WakeCount24h the
// template renders "of {N} known wakes" alongside the at-cap count
// so a customer sees the divergence explicitly (PR-A review cluster
// finding #5 — wakeCount24h and the histogram were previously
// inconsistent with no label).
type WakeTimelinePageData struct {
	App                  AppListItem
	WakeCount24h         int
	WakeCountWithMeta    int
	AtCapacityCount      int
	AtCapacityPct        float64
	TriggerHistogramHTML template.HTML // pre-rendered at the handler
	RenderTable          template.HTML // pre-rendered at the handler
}

// UsageAppData is the customer-facing monthly usage projection for one app.
// The handler resolves the app slug and computes display units so the
// template remains a pure renderer.
type UsageAppData struct {
	Slug        string
	Linkable    bool
	UsedGBHours float64
	SharePct    float64
	Requests    int64
	CPUHours    float64
	EgressGB    float64
	IngressGB   float64
	ColdBoots   int64
}

// UsageDailyPoint is one row in the account's trailing daily usage trend.
type UsageDailyPoint struct {
	Date          string
	GBHours       float64
	TopAppSlug    string
	TopAppGBHours float64
}

// UsageData is the /dashboard/usage page payload.
type UsageData struct {
	Month           string
	UsedGBHours     float64
	IncludedGBHours int64
	OverageGBHours  float64
	UsedPct         float64 // 0..100+
	Requests        int64
	// UsedEgressGB is the canonical Σ net_tx_bytes roll-up. The policy fields
	// are empty while billing is off and make shadow/live status visible before
	// a customer can receive an egress charge.
	UsedEgressGB          float64
	EgressBillingMode     string
	EgressBillingFrom     string
	IncludedEgressGB      float64
	EgressOverageGB       float64
	EgressPriceCentsPerGB int64
	UsedIngressGB         float64
	UsedCPUHours          float64
	ColdBoots             int64
	PerApp                []UsageAppData
	Daily                 []UsageDailyPoint
	DailySparklineHTML    template.HTML
}

// BillingData is the /dashboard/billing page payload (issue #253).
//
// HasPaidPlan gates the "Manage billing" + "Last invoice" sections so a
// Free-tier account never sees a billing portal link. Provider identifies
// the active billing integration for customer-facing copy. PortalURL is a
// provider-authenticated session when supported, otherwise the
// operator-configured FAAS_BILLING_PORTAL_URL template (already substituted
// with the account's ID by the handler).
//
// Current-month usage is informational only (mirrors /dashboard/usage);
// the billable floor is included GB-hours, not raw mb_seconds.
//
// LastInvoiceDate / LastInvoiceStatus / LastInvoiceTotalFormatted are
// sourced from the most recent row in state.Invoices (LIMIT 1). The
// fields are pre-formatted at the handler edge so the template is a
// pure renderer. Currency is the provider's three-letter code (USD /
// USD / etc.); empty when no invoice exists.
type BillingData struct {
	Plan     string
	RAMMB    int
	Included int64
	AppsCap  int
	AppLayer int
	IdleSec  int

	// MaxConcurrency is sourced from api.MustLimitsFor(acct.Plan);
	// distinct from the live HealthyCount on the Apps page so the
	// customer can see the per-app ceiling without leaving the
	// billing surface.
	MaxConcurrency int

	// Current-month usage (informational; not billed here).
	UsedGBHours           float64
	UsedPct               float64
	UsedEgressGB          float64
	EgressBillingMode     string
	EgressBillingFrom     string
	IncludedEgressGB      float64
	EgressOverageGB       float64
	EgressPriceCentsPerGB int64

	// Last invoice (empty fields for free or no-invoice accounts).
	LastInvoiceDate           string
	LastInvoiceStatus         string
	LastInvoiceTotalFormatted string
	LastInvoiceCurrency       string

	// Billing portal link; empty for free accounts or an unavailable provider
	// session. Provider is a closed set emitted by the apid provider resolver.
	HasPaidPlan bool
	Provider    string
	PortalURL   string

	// Issue #561 — spend cap pause-workload. *int64 so the template
	// can distinguish "no cap" (nil pointer) from "cap is 0 cents"
	// (no overage allowed) and "cap is N cents" (a positive monthly
	// ceiling). The handler reads accounts.overage_cap_cents via
	// state.Store.GetAccountOverageCapCents; the form on the
	// billing page POSTs back to /dashboard/raise-overage-cap (see
	// the apid dashboard handler).
	OverageCapCents      *int64
	OverageUsedCents     int64   // current-month overage; informational, used to compute the % bar
	OverageUsedThisMBCap float64 // ratio over cap (or 0 if no cap) for the inline progress meter

	// RaiseCapConfirmToken is the issue #561 CSRF envelope — minted
	// alongside DeleteConfirmToken / RestoreConfirmToken by
	// renderBilling via middleware.IssueForAuthenticated, so the
	// /dashboard/raise-overage-cap POST verifies the (action=
	// "raise_overage_cap", account_id) sealed envelope before any
	// state change. Same shape as the dashboard delete/restore
	// forms.
	RaiseCapConfirmToken string

	// CanCheckout is true when the active billing provider exposes a
	// hosted checkout and the account has no subscription yet — the
	// Free → paid path. The template then renders one
	// /dashboard/upgrade?plan=… link per UpgradeOptions entry; otherwise
	// it points at the CLI / portal. UpgradeNotice is the one-line
	// outcome banner after a POST /dashboard/upgrade redirect
	// (?upgrade=error|unavailable).
	CanCheckout    bool
	UpgradeOptions []UpgradeOption
	UpgradeNotice  string
	// ScheduledChange describes the subscription's scheduled cancellation
	// or downgrade; the template links to /dashboard/upgrade, which can
	// undo it (ADR-20261103131742 amendment 1).
	ScheduledChange string
}

// UpgradeOption is one paid plan the account can upgrade to. Money is
// formatted at the handler boundary (formatPlanPrice) so the template
// never touches integer millicents.
type UpgradeOption struct {
	Plan            string
	PriceFormatted  string
	IncludedGBHours int64
	RAMMB           int
	MaxConcurrency  int
	DeployedApps    int
}

// UpgradeData is the /dashboard/upgrade page payload — the one-form
// confirmation step in front of the provider's hosted checkout. The
// page exists because the dashboard CSRF cookie carries exactly one
// sealed token per response, so the checkout form gets its own page
// (mirrors the account delete confirmation) instead of sharing the
// billing page with the spend-cap form.
type UpgradeData struct {
	CurrentPlan              string
	SalespersonCodeAvailable bool
	ExistingReferralCode     string
	// Target is nil when ?plan= is missing or not an eligible upgrade;
	// the template then renders Options as a chooser.
	Target  *UpgradeOption
	Options []UpgradeOption
	// Available is true when POST /dashboard/upgrade can start a hosted
	// checkout for Target. Reason explains a false value.
	Available bool
	Reason    string
	// Notice is the outcome banner after a failed POST redirect.
	Notice string
	// Provider is the closed provider name; ProviderLabel the
	// customer-facing brand ("Polar").
	Provider      string
	ProviderLabel string
	// PortalURL is the fallback for accounts that already have a
	// subscription when the provider cannot change it through its API.
	PortalURL string
	// SubscriptionChange is true when the account already has a
	// subscription: the form upgrades it in place and the provider charges
	// the prorated difference now (ADR-20261103131742).
	SubscriptionChange bool
	// ScheduledChange describes the subscription's scheduled cancellation
	// or downgrade; the page then offers Keep subscription, which posts
	// CurrentPlan (ADR-20261103131742 amendment 1).
	ScheduledChange string
	// ConfirmToken is the (action="upgrade_plan", account_id) CSRF
	// envelope minted by renderUpgrade.
	ConfirmToken string
}

// PricingData is the /dashboard/pricing page payload (issue #259).
// Plans is the four-plan table authoritative from pkg/api/limits.go;
// Highlighted marks the row that matches the current account's plan
// so the dashboard can render a "Your plan" badge. PriceFormatted is
// the on-the-wire "$X.YY" / "Free" string — money stays integer
// millicents upstream and is divided into euros at template time only.
type PricingData struct {
	Plans []PricingPlanView
}

// PricingPlanView is one row on /dashboard/pricing. Every field is
// derived from api.Limits — never inline a quota here, the limit
// table is the single source of truth (CLAUDE.md Hard limits).
type PricingPlanView struct {
	Plan                    string
	PriceFormatted          string
	Highlighted             bool
	DeployedApps            int
	MaxConcurrency          int
	RAMMB                   int
	AppLayerMaxMB           int
	SourceTarballMaxMB      int
	IdleTimeoutS            int
	IncludedGBHours         int64
	RateLimitRPS            int
	RateLimitBurst          int
	EgressMbit              int
	SecretCountMax          int
	AsyncInvokeAllowed      bool
	MinInstancesAllowed     bool
	ScaleUpTargetRPSAllowed bool
	ScaleUpTargetCPUAllowed bool
	EgressAllowlistAllowed  bool
	EgressAllowlistMaxSize  int
}

// InvoicesData is the /dashboard/invoices page payload (issue #259).
// Items is one row per invoice; NextBefore is the RFC3339Nano cursor
// for the older page (empty when this is the end). Month is the
// currently-applied filter, echoed back so the template can
// pre-fill the form input.
type InvoicesData struct {
	Month      string
	Items      []InvoiceRow
	NextBefore string
}

// InvoiceRow is one dashboard row. TotalFormatted is pre-formatted at
// the handler edge (integer cents → "$X.YY" / "$0.00"; never float).
// PDFAvailable shows the marker (Y / -) but never exposes the provider
// PDF URL. HostedURL is intentionally absent: the column lives in
// invoices.hosted_url for PR-B audit only; PR A never puts it on the
// wire (see state.Invoice docstring).
type InvoiceRow struct {
	ID             string
	Number         string
	Provider       string
	Status         string
	Period         string // "2026-07"
	TotalFormatted string // "$X.YY" — pre-formatted at the handler edge
	Currency       string
	PDFAvailable   bool
}

// APIKeyItem is one row on the /dashboard/account page's keys tab.
//
// Scopes is the fine-grained permission set the apid IAM-1 (ADR-034
// rev2) vocabulary grants the key (e.g. ["admin"], ["apps:read",
// "deploy:write"], or the legacy single-element form). The dashboard
// template renders the slice as a comma-separated list. Defaults to
// empty for older accounts that pre-date the migration's CHECK
// constraint guarantee (the renderer treats nil as "—" — see
// account.html).
type APIKeyItem struct {
	ID         string
	Prefix     string
	Label      string
	Scopes     []string
	CreatedAt  string
	LastUsedAt string // empty until first use
	CanRevoke  bool
}

// AccountData is the /dashboard/account page payload.
type AccountData struct {
	ReferralsEnabled bool
	SalesEnabled     bool
	Keys             []APIKeyItem
	// KeyDeleteConfirmToken is shared by the account page's key-revoke
	// forms. Its sidecar uses a dedicated cookie name so it can coexist
	// with the account-delete and GitHub-connect CSRF tokens rendered on
	// the same page.
	KeyDeleteConfirmToken string
	// ShowDelete + DeleteConfirmToken drive the "Danger zone" partial
	// in templates/account.html. The token is a sealed envelope bound
	// to (action="delete", account_id) that the POST handler verifies
	// via pkg/middleware.VerifyAuthenticated. The matching faas_csrf
	// sidecar cookie is set by the renderer (handlers_dashboard.go)
	// so a cross-site POST cannot read it. ShowRestore +
	// RestoreUntil render the matching "Restore account" form when
	// the row is in deleted_pending — the deadline is the human-
	// readable restore_until the dashboard template surfaces.
	ShowDelete          bool
	DeleteConfirmToken  string
	ShowRestore         bool
	RestoreUntil        string
	RestoreConfirmToken string

	// ShowDeleteManagedPostgres offers the checkbox that makes the deletion
	// include the account's managed PostgreSQL databases
	// (ADR-20261024150500); only for accounts in
	// FAAS_ACCOUNT_DELETION_MANAGED_POSTGRES_ACCOUNTS until launch.
	ShowDeleteManagedPostgres bool
	// ConnectGithubConfirmToken (issue #961 / Mega-B PR-3) backs the
	// dashboard's "Connect GitHub" button. The form posts to
	// /dashboard/install/connect with this token + the matching named
	// faas_csrf_github_connect sidecar cookie. Same envelope shape as
	// the delete / restore tokens above — sealed by (action, account_id).
	ConnectGithubConfirmToken    string
	GitLabOAuthAvailable         bool
	GitLabUsername               string
	GitLabConnectConfirmToken    string
	GitLabDisconnectConfirmToken string
	// PlanConfirmToken backs the account-page plan form. Its sidecar uses
	// a dedicated cookie name because the account page renders several
	// independently action-bound forms at once.
	PlanConfirmToken string
	// VerifyResendConfirmToken backs the "send a new verification link"
	// form shown while the account's address is unverified.
	VerifyResendConfirmToken string
	// EmailChangeConfirmToken backs the change-sign-in-email form;
	// EmailChangeNeedsPassword asks for the current password when the
	// account has one and no second factor.
	EmailChangeConfirmToken  string
	EmailChangeNeedsPassword bool
	// DisplayName and DisplayNameConfirmToken back the profile name form.
	DisplayName             string
	DisplayNameConfirmToken string
	// Sessions lists signed-in browsers; SessionRevokeConfirmToken backs
	// their "Sign out" buttons.
	Sessions []AccountSessionRow
	// Activity is the newest security activity; MoreActivity says the
	// CLI or API has older rows (gregale account activity list).
	Activity                  []AccountActivityRow
	MoreActivity              bool
	SessionRevokeConfirmToken string
	// Providers lists linked Google/GitHub sign-ins; HasPassword and
	// ProviderUnlinkConfirmToken back their "Remove" buttons.
	Providers                  []AccountProviderRow
	HasPassword                bool
	MFAEnabled                 bool
	ProviderUnlinkConfirmToken string
	// LinkProviders are the enabled providers not yet linked. Linking
	// signs in with the provider from this signed-in browser and attaches
	// the identity to this account whatever its email; it is the only way
	// to link one the owner removed. ProviderLinkConfirmToken backs the
	// forms.
	LinkProviders            []AccountLinkOption
	ProviderLinkConfirmToken string
	// TrustedBrowsers are the browsers that skip the authenticator check
	// at sign-in; TrustedBrowserForgetToken backs the Forget forms.
	TrustedBrowsers           []AccountTrustedBrowserRow
	TrustedBrowserForgetToken string
	// FlashSurface holds "scheduled for deletion" / "restored" banners
	// the dashboard reads from ?deleted=1 / ?restored=1 in the URL.
	// Kept here (not Page.Flash) so the danger-zone partial stays a
	// self-contained block the layout file can render unconditionally.
	FlashSurface string
	// ActionRequiredSurface (issue #695 / ADR-080) holds the
	// one-time per-account banner that surfaces after the
	// apps-auth-default flip. Populated by the apid
	// dashboard handler when the account has at least one
	// pre-flip app (auth_default_flipped_at IS NOT NULL AND
	// the customer hasn't PATCHed every pre-flip app back
	// to the public open path). Empty string = no banner; no
	// dismissal cookie — count-zero is the natural off-switch.
	// Renders on account.html beneath the FlashSurface block.
	ActionRequiredSurface string
	// SLOAccount is the per-account SLO panel (issue #696 /
	// ADR-082, dashboard follow-up PR). nil = skip the
	// section entirely (the fetch failed non-fatally OR the
	// window query-string was invalid). When non-nil with the
	// "degraded:" prefix on Source the template renders the
	// same empty-state badge the per-app SLO card uses.
	SLOAccount *views.AccountSLOView
	// SLODuration mirrors the per-app page's helper. The
	// template uses Window to mark the active tab in the
	// window-selector nav; AsOf is the pre-formatted
	// timestamp.
	SLODuration views.SLOStamp
}

// AccountSessionRow is one signed-in browser on the account page.
type AccountSessionRow struct {
	ID        string
	IssuedAt  string
	IssuedIP  string
	IssuedUA  string
	LastSeen  string
	IsCurrent bool
}

// AccountTrustedBrowserRow is one remembered browser on the account page.
type AccountTrustedBrowserRow struct {
	ID         string
	Browser    string
	IP         string
	Remembered string
	LastUsed   string
	Expires    string
}

// AccountActivityRow is one security event on the account page.
type AccountActivityRow struct {
	At      string
	Summary string
	IP      string
	Detail  string
}

// AccountLinkOption is one "Link" button on the account page.
type AccountLinkOption struct {
	Provider string // "google"
	Name     string // "Google"
}

// AccountProviderRow is one linked Google or GitHub sign-in.
type AccountProviderRow struct {
	Provider string
	Email    string
	LinkedAt string
}

// ManagedPostgresData is the customer-facing database overview payload.
// It contains lifecycle and binding metadata only; provider credentials and
// connection URLs are intentionally not part of the dashboard projection.
type ManagedPostgresData struct {
	Available    bool
	Error        string
	Databases    []ManagedPostgresDatabaseItem
	Recovery     *ManagedPostgresRecoveryInbox
	Organization *ManagedPostgresOrganization
	// Overage is the compute overage form (ADR-20261025094915); nil hides it,
	// as for Free plans and accounts without the postgres-overage capability.
	Overage *ManagedPostgresOverageItem
}

type ManagedPostgresOrganization struct {
	Name string
	Slug string
}

// ManagedPostgresRecoveryInbox is the recorded recovery report and the brief
// selected from that same authorized report.
type ManagedPostgresRecoveryInbox struct {
	Report             api.ManagedPostgresRecoveryReport
	Path               string
	Bindings           map[string]ManagedPostgresRecoveryBindings
	Selected           *api.ManagedPostgresRecoveryItem
	AppRehearsals      []api.PostgresAppRehearsal
	FollowUp           string
	BackupFollowUp     string
	HasPortableBackups bool
	Unavailable        bool
	BriefUnavailable   bool
}

// ManagedPostgresRecoveryBindings describes app locations for a reported database.
type ManagedPostgresRecoveryBindings struct {
	Locations   []ManagedPostgresRecoveryLocation
	Unavailable bool
}

type ManagedPostgresRecoveryLocation struct {
	App   string
	Scope string
}

// ManagedPostgresOverageItem backs the compute overage form on
// /dashboard/postgres.
type ManagedPostgresOverageItem struct {
	Enabled        bool
	AllowanceLabel string
	CeilingLabel   string
	ConfirmToken   string
	Flash          string
}

// ManagedPostgresDatabaseItem is one database row on /dashboard/postgres.
type ManagedPostgresDatabaseItem struct {
	ID                   string
	Name                 string
	Region               string
	PostgresMajor        int
	ServiceClass         string
	Availability         string
	ScaleToZero          bool
	StorageLimitBytes    int64
	StorageLimitLabel    string
	StorageWarning       string
	StorageAlerts        []api.ManagedPostgresStorageAlert
	RestoreWindowSeconds int64
	State                string
	LastErrorCode        string
	CreatedAt            string
	UpdatedAt            string
	Bindings             []ManagedPostgresBindingItem
	BindingsError        string
	// RestorableUntil is when a scheduled delete becomes final
	// (ADR-20261029174950); empty when no delete is scheduled.
	RestorableUntil string
	// RestoreFrom is the earliest point a restore can target now; empty
	// while the database cannot be restored from.
	RestoreFrom string
	// RestoreSlotUntil is set while a restored copy is past the plan's
	// database limit (ADR-20261031123259).
	RestoreSlotUntil string
	// PlanExcess is database_limit or service_class while the plan no
	// longer includes the database and it is suspended (ADR-20261102125208).
	PlanExcess string
	// Labels are the database's labels (ADR-20261031100025); nil while the
	// account does not have resource labels.
	Labels map[string]string
}

// ManagedPostgresBindingItem is the safe metadata shown for an app binding.
// The secret value remains in the app-secret subsystem and is never rendered.
type ManagedPostgresBindingItem struct {
	ID                   string
	AppID                string
	Scope                string
	EnvironmentKey       string
	Access               string
	CredentialGeneration int64
	State                string
	LastErrorCode        string
}

// AuthCapabilitiesView is the dashboard-facing slice of
// auth.SignInConfig (issue #419 / ADR-046). The handler populates
// these bools from the boot-resolved s.oauthConfig so the login
// template can conditionally render each OAuth button. Source is
// auth.SignInProvider.Enabled() — never re-read os.Getenv from a
// template or a handler.
type AuthCapabilitiesView struct {
	GoogleEnabled bool
	GitHubEnabled bool
	// TermsPublished shows the "by continuing you agree" notice linking
	// /terms and /privacy (pkg/legal). Continuing with Google or GitHub
	// creates an account, which records the Terms version it accepted.
	TermsPublished bool
}

// AdminData carries operator-only repair health and durable TLS cutover state.
type AdminData struct {
	RepairHealth        *api.DataRepairHealth
	RepairHealthError   string
	TLSCutover          TLSCutoverState
	TLSCutoverStateFile string
	TLSCutoverPresent   bool
}

// Render writes the page to w. It parses the templates on first use
// and caches the parsed tree in a sync.Once — the hot path is a
// single Execute call.
//
// nonce is the per-request CSP nonce minted by httpsec.Nonce
// (cmd/apid/server.go). Render stamps it onto page.Nonce so every
// <script> and <style> tag inside the layout and body template can
// emit `nonce="…"` via {{.Nonce}}. Empty nonce is allowed (unit
// tests pass "") and the templates render the tags without a nonce
// attribute — production always supplies a value via
// httpsec.NonceFromContext.
//
// Body is the per-page template name ("index", "apps_list", …). It
// MUST be present under templates/ or Render writes a 500 problem.
func Render(w http.ResponseWriter, log *slog.Logger, nonce string, page Page) error {
	page.Nonce = nonce
	if page.Body == "" {
		page.Body = "index"
	}
	t, err := parseTemplates()
	if err != nil {
		log.Error("dashboard template parse failed", "err", err)
		return err
	}
	tplName := page.Body + ".html"
	if t.Lookup(tplName) == nil {
		log.Error("dashboard template missing", "name", page.Body)
		return fmt.Errorf("dashboard: template %q not found", page.Body)
	}
	var buf bytes.Buffer
	// Execute the page template directly with the Page struct. Each
	// page template defines the full <html>…</html> wrapper (not a
	// shared layout) — slices stay small enough that the duplication
	// is cheaper than a layout-include dance.
	if err := t.ExecuteTemplate(&buf, tplName, page); err != nil {
		log.Error("dashboard template execute failed", "err", err, "page", page.Body)
		return err
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, err = buf.WriteTo(w)
	return err
}

var (
	tmplOnce sync.Once
	tmplTree *template.Template
	tmplErr  error
)

func parseTemplates() (*template.Template, error) {
	tmplOnce.Do(func() {
		// Parse the layout + every page so {{template "name"}} lookups
		// resolve inside the layout. Failure is fatal for the daemon.
		tmplTree, tmplErr = template.New("").ParseFS(tmplFS, "templates/*.html")
	})
	return tmplTree, tmplErr
}

// AuditEventsData is the dashboard-facing payload for
// /dashboard/audit-events — the customer-facing drill-down on the
// stateless-advisory audit log. Wave 0 PR-C / ADR-047. The rows
// come from GET /v1/audit-events?kind_prefix=stateless.advisory
// (handled by cmd/apid/handlers_dashboard.go::renderAuditEvents);
// the dashboard re-renders them in a tabular view with a
// "scroll for more" hint and a link back to the per-app detail.
//
// Filter reflects the URL query: empty AppID/KindPrefix render the
// account-wide unified history (the same rows the HTTP API returns
// without a filter). AppID is the dashboard's primary entry point
// — the app_detail.html "Stateless advisories" link passes
// ?kind_prefix=stateless.advisory&app_id={uuid}.
type AuditEventsData struct {
	KindPrefix string
	AppID      string
	AppSlug    string
	Events     []AuditEventRow
	// IncludeAnonymous is echoed back so the template can render a
	// checkbox pre-toggled to the operator's previous choice.
	IncludeAnonymous bool
}

// SafeReleasesData is the dashboard-facing payload for
// /dashboard/safe-releases — the operator's "everything
// in-flight" surface (issue #976 / ADR-122 / SAFE-RELEASES-OBS
// PR-C). Three sections, each backed by a single Store call so the
// page renders in bounded time even on a busy fleet:
//
//	InFlight   — every deployment currently in 'pending' or
//	             'rolling_out' (state.Store.SafedeployListPendingRollouts).
//	RecentAudit — the latest deployment_audit rows for each
//	             in-flight deployment, filtered to the 5 audit kinds
//	             PR-A widened (deploy.rollout_started,
//	             deploy.rollout_completed, deploy.rollout_aborted,
//	             deploy.canary_step_advanced,
//	             deploy.alert_rule_fired). N+1 query — one
//	             ListDeploymentAudit per in-flight deployment —
//	             acceptable because in-flight count is bounded by
//	             safedeploy_in_flight_rollouts (PR-B's
//	             canary_fleet_in_flight_high alert tripwires at 50).
//	ActiveAlerts — every alert_rule whose metric is one of the 4
//	             PR-B safe-releases kinds and which is currently
//	             enabled. Operator uses this to see "who's
//	             subscribed to my canary_stuck_step alert right now".
type SafeReleasesData struct {
	InFlight     []DeploymentItem
	RecentAudit  []SafeReleasesAuditRow
	ActiveAlerts []SafeReleasesAlertRow
}

// SafeReleasesAuditRow is one row of the recent-audit table.
// DeploymentID + AppSlug are surfaced so the template can deep-link
// back to /dashboard/apps/{slug}/deployments/{id}. TimeLabel is the
// same pre-formatted relative-timestamp shape as AuditEventRow.
type SafeReleasesAuditRow struct {
	DeploymentID string
	AppSlug      string
	Kind         string
	TimeLabel    string
	Actor        string
}

// SafeReleasesAlertRow is one row of the active-alerts table.
// Name + Metric come straight from alert_rules; the plan-gate lives
// on the alert_presets catalog row (alert_rules only carries rows
// that already passed the gate) so MinPlan is empty here.
// Enabled reflects the per-rule toggle (separate from the catalog
// enabled_in_catalog flag).
type SafeReleasesAlertRow struct {
	Name    string
	Metric  string
	Enabled bool
}

// AlertRuleDetailData (SAFE-RELEASES-OBS PR-D, issue #976 / ADR-122)
// is the dashboard-facing payload for /dashboard/alerts/{rule_id}.
// The handler at cmd/apid/handlers_dashboard.go::renderAlertRuleDetail
// populates three slices via three Store calls: AlertRuleByID,
// ListDeploymentAuditByAlertRule (the new partial-index-backed
// query), and ListAlertDeliveriesForRule. The template
// pkg/dashboard/templates/alert_rule_detail.html renders each.
//
// Why no MinPlan: AlertRule doesn't carry a plan tier — the plan
// gate lives on alert_presets (only operator-tier accounts can
// instantiate rules from those presets). A rule instantiated
// against any plan renders identically across plans.
//
// AuditRows and Deliveries are bounded slices (cap=100 / cap=50
// from the handler). Empty when no rows have been stamped yet —
// the template renders a "no audit rows yet" empty state.
type AlertRuleDetailData struct {
	Page       Page
	Rule       state.AlertRule
	AuditRows  []state.DeploymentAudit
	Deliveries []state.AlertDelivery
}

// AuditEventRow is one row of the audit table. TimeLabel is a
// pre-formatted relative timestamp ("3m ago" / "just now" / "—")
// computed at the handler edge so the template stays a pure renderer.
//
// Severity is populated only for stateless.advisory rows (Move 1
// PR-A) — the apid receiver writes a "severity" key into the
// audit row's data map and the dashboard handler hoists it here.
// Closed vocabulary: "high" | "warn" | "info" | "" (empty for
// non-stateless kinds, which the template renders as a muted
// dash so the column stays present but unobtrusive).
//
// Mega-PR B: the same value is also exposed at the top level of
// api.AuditEventResponse (json:"severity",omitempty) — the
// /v1/audit-events JSON wire shape carries Severity alongside
// the data JSONB. Pre-PR-427 rows render with no Severity at all
// (the omitempty tag is the backwards-compat contract).
type AuditEventRow struct {
	ID         string
	TimeLabel  string
	Actor      string
	Kind       string
	Subject    string
	DataPretty string
	Severity   string
}

// StatelessDenylistEntry is one row of the customer-facing contract
// page (/dashboard/stateless). Name is the lower-cased base image
// substring that imaged rejects (e.g. "postgres"). Hint is the
// managed-service suggestion embedded in the RFC 7807 Detail field.
//
// Mirrored in the dashboard package (not imported from pkg/imaged)
// so a future read-only rendering surface (the docs site, the SDKs)
// can reuse the same shape without dragging in the imaged
// dependency. Keep these two lists in lockstep with
// pkg/imaged/base.go's StatefulBaseImageDenylist.
type StatelessDenylistEntry struct {
	Name string
	Hint string
}

// StatelessClosedPath is one path the guest-init stateless advisory
// watches. Severity is "high" for /data, /db, and the well-known
// stateful daemon data dirs the customer is most likely to trip
// (postgres, mysql); "warn" for the rest. Mirrors
// guest/init/stateless_advisory_linux.go's statelessRuntimePaths.
//
// The dashboard classifies by prefix so a future watch-dir addition
// (e.g. /var/lib/etcd) lands in lockstep with guest-init without
// re-touching this list.
type StatelessClosedPath struct {
	Path     string
	Severity string // "high" | "warn"
}

// StatelessDenylist is the static copy rendered on the /dashboard/stateless
// landing page. Source of truth remains pkg/imaged/base.go — this
// slice exists so the dashboard template renders the contract
// without re-importing imaged's StatefulBaseImageDenylist (which
// would couple the dashboard to the build pipeline).
var StatelessDenylist = []StatelessDenylistEntry{
	{Name: "postgres", Hint: "use Gregale managed PostgreSQL on the Hobby plan and up (gregale add postgres --app <slug>), or Neon (https://neon.tech) or Supabase Postgres"},
	{Name: "redis", Hint: "use Upstash Redis (https://upstash.com)"},
	{Name: "mysql", Hint: "use PlanetScale (https://planetscale.com)"},
	{Name: "mariadb", Hint: "use PlanetScale (https://planetscale.com)"},
	{Name: "mongo", Hint: "use MongoDB Atlas (https://mongodb.com/atlas)"},
	{Name: "cockroach", Hint: "use CockroachDB Cloud (https://cockroachlabs.cloud)"},
	{Name: "cassandra", Hint: "use Astra DB (https://astra.datastax.com)"},
	{Name: "clickhouse", Hint: "use ClickHouse Cloud (https://clickhouse.cloud)"},
}

// StatelessClosedPaths mirrors guest/init/stateless_advisory_linux.go's
// statelessRuntimePaths. "high" severity for the top-level dirs + the
// best-known stateful daemon data dirs; "warn" for the rest. Adding
// a path means a new entry in BOTH this slice AND the guest-init
// source — see ADR-047 for the rationale.
var StatelessClosedPaths = []StatelessClosedPath{
	{Path: "/data", Severity: "high"},
	{Path: "/db", Severity: "high"},
	{Path: "/var/lib/postgresql", Severity: "high"},
	{Path: "/var/lib/mysql", Severity: "high"},
	{Path: "/var/lib/mongodb", Severity: "warn"},
	{Path: "/var/lib/mongo", Severity: "warn"},
	{Path: "/var/lib/redis", Severity: "warn"},
	{Path: "/var/lib/cockroach", Severity: "warn"},
	{Path: "/var/lib/cassandra", Severity: "warn"},
	{Path: "/var/lib/clickhouse", Severity: "warn"},
}

// StatelessData is the /dashboard/stateless landing page payload.
// RecentAdvisories is the last 50 stateless.advisory rows scoped to
// the account (same shape as AuditEventRow but capped + sorted by
// recency). RecentAdvisoriesEmpty is true when there are zero rows
// so the template can render the empty-state copy without inspecting
// the slice. StatelessDenylist + ClosedPaths are the package-level
// constants re-exported as struct fields so the template can reach
// them without a separate {{$pkg.Var}} lookup.
type StatelessData struct {
	RecentAdvisories      []AuditEventRow
	RecentAdvisoriesEmpty bool
	RecentAdvisoriesTotal int
	StatelessDenylist     []StatelessDenylistEntry
	ClosedPaths           []StatelessClosedPath
}

// OrgListItem is one row on /dashboard/orgs — every org the
// signed-in account is a member of (mirrors GET /v1/orgs/me via
// state.Store.ListOrgsForAccount). Role is the caller's role on
// the org; SeatCount is the live member count surfaced via
// CountActiveOrgMembers so the customer can size the "upgrade"
// nudge without leaving the page. Personal orgs surface with a
// muted "(personal)" tag and skip the seat count (ADR-061 §C —
// personal orgs have a deterministic 1-of-1 membership set).
//
// PR-8 scope: read-only. The "New organization" form (which
// would issue a personal→shared promote + slug rename) lands in
// PR-9 alongside the per-seat billing cut-over (plan §"Out of
// scope"); PR-8 ships the table so the customer can navigate to
// an existing org first.
type OrgListItem struct {
	Slug     string
	Name     string
	Plan     string
	Role     string
	Personal bool
	// OwnsResources is set when the organization pays for its apps
	// (ADR-202610171903); only then has it a usage report of its own.
	OwnsResources bool
	SeatUsed      int
	SeatLimit     int // 0 when the org plan returns "personal org only"
}

// OrgListData is the /dashboard/orgs payload. Orgs already
// filtered to "active + caller has a non-removed membership" by
// the handler; the template is a pure renderer.
type OrgListData struct {
	Orgs []OrgListItem
}

// OrgMemberItem is one row on the org detail page's "Members"
// table. Joined with state.Account so the dashboard renders
// account.Email (never the bare account ID, which would be
// unreadable). The join is best-effort: when AccountByID returns
// ErrNotFound (race vs DeleteAccount cascade), the row renders
// Email="(deleted account)" + Role preserved — the audit table
// still ties to AccountID via the underlying state row, so the
// compliance pivot stays intact even when the membership row
// outlives the account row.
type OrgMemberItem struct {
	AccountID string
	Email     string
	Role      string
	JoinedAt  string
}

// OrgInvitationItem is one row on the org detail page's
// "Pending invitations" table (ADR-035 §"Kind taxonomy" — also
// covers consumed/revoked/expired rows; the Status column
// disambiguates). TokenPrefix is the 8-char hash prefix (same
// "copy token_id for support ticket" affordance already on
// revoke audit rows; never the full hash, never the plaintext).
// Status vocabulary matches api.OrgInvitationStatus so the
// table mirrors the public /v1/orgs/{slug}/invitations surface
// without a translate layer.
//
// PR-8 ships the read-only table; the "Revoke" column header is
// rendered but the form is left blank — wiring the form needs
// /dashboard CSRF + a dashboard→apid reverse-call that PR-8
// doesn't introduce (the api-Org-061 §"Dashboard reverse-call"
// seam is held for a follow-up PR). The customer's two
// workarounds until then: (a) `faas orgs invitations revoke`
// CLI, (b) re-issue a new invite after revoking the old one
// via the public API.
type OrgInvitationItem struct {
	ID          string
	Email       string
	Role        string
	Status      string
	CreatedAt   string
	ExpiresAt   string
	TokenPrefix string
}

// OrgAppItem is the intentionally limited app summary shown on an org page.
// It contains no creator identity or application configuration.
type OrgAppItem struct {
	Slug      string
	Type      string
	Runtime   string
	Status    string
	CreatedAt string
}

// OrgUsageData is /dashboard/orgs/{slug}/usage: the month's attributed
// usage cost by project, and by member for owners, admins and billing
// members (ADR-20261203075738).
type OrgUsageData struct {
	OrgSlug    string
	OrgName    string
	Month      string
	KnownUsage string
	// Sections are by project, then (when ShowMembers) by creator and by
	// deployer.
	Sections []OrgUsageSection
	// ShowMembers is set for roles that may see members' usage.
	ShowMembers bool
	// BilledToMembers is set for an organization that does not own its
	// resources: its apps bill to the members who created them.
	BilledToMembers bool
	Error           string
}

// OrgUsageSection is one grouping of the usage page.
type OrgUsageSection struct {
	Title string
	Rows  []OrgUsageRow
}

// OrgUsageRow is one project, member or other bucket of the usage page.
type OrgUsageRow struct {
	Name    string
	Kind    string
	NetCost string
	Share   string
}

// OrgDetailData is the /dashboard/orgs/{slug} payload. The page
// fetches apps, members, invitations, and activity via the store directly
// (apid is the dashboard's data layer — no reverse-call needed because the
// dashboard and apid share the process per ADR-011 §"Surface partition").
// The seat chip lives on the embedded OrgListItem
// (PR-8 review — duplicating SeatUsed/SeatLimit at the top level
// created two sources of truth for the same value).
//
// Error is a non-empty string when one of the org roster lookups
// failed non-fatally (the page still renders whatever rows came
// back, with the error surfaced above the table as a banner).
// ActivityError is separate so an unavailable timeline does not
// hide otherwise-useful org membership and invitation data.
// AppsError is separate so an unavailable inventory does not hide the other
// organization detail sections.
// The full nil-out path is for the truly catastrophic case where
// the org row itself is missing — the handler short-circuits to
// 404 then.
type OrgDetailData struct {
	Org                OrgListItem
	Apps               []OrgAppItem
	AppsError          string
	Members            []OrgMemberItem
	Invitations        []OrgInvitationItem
	Activity           []OrgActivityItem
	ActivityKindPrefix string
	ActivityActorType  string
	ActivityNextURL    string
	ActivityError      string
	CallersRole        string
	// MultipleOwners shows Add as owner next to members
	// (org_multiple_owners, ADR-20261201201442).
	MultipleOwners bool
	// RemovableOwners shows Remove as owner next to owners; it needs
	// MultipleOwners and a second owner, since the last owner stays.
	RemovableOwners  bool
	Error            string
	PostgresRecovery bool
	// GitHub is the company's own GitHub installations (ADR-20261110200000).
	GitHub *OrgGitHubSection
}

// OrgGitHubSection is the organization page's GitHub panel.
type OrgGitHubSection struct {
	Installations   []OrgGitHubInstallItem
	CanManage       bool   // owner or admin: connect and disconnect
	Unavailable     string // why the organization cannot own an installation
	Error           string
	ConnectToken    string
	DisconnectToken string
}

// OrgGitHubInstallItem is one installation the company owns.
type OrgGitHubInstallItem struct {
	ID          int64
	ConnectedBy string
	ConnectedAt string
}

// OrgActivityItem is one safe, display-ready row in the organization
// activity timeline. The raw metadata payload intentionally stays out
// of dashboard templates.
type OrgActivityItem struct {
	OccurredAt string
	Kind       string
	Summary    string
}

// EdgeRuleSuggestionView is one suggested recipe (ADR-20261020105000): the observation
// behind it, the parameters it is added with (Hidden), the required inputs
// the user still has to give (Inputs), and the plan gate if any (Blocked).
type EdgeRuleSuggestionView struct {
	Recipe  string
	Title   string
	Reason  string
	Hidden  []EdgeRuleSuggestionField
	Inputs  []EdgeRuleRecipeParamView
	Blocked string
	// Alternative is a softer recipe for the same observation, such as a
	// challenge instead of a rate limit (ADR-831 amendment 7).
	Alternative *EdgeRuleSuggestionView
}

// EdgeWAFPromotionView offers to switch one WAF rule whose review is clean
// to block (ADR-20261020105000 amendment 2). LowersParanoia: block runs at
// paranoia level 1.
type EdgeWAFPromotionView struct {
	RuleID         string
	Name           string
	Mode           string
	Reason         string
	LowersParanoia bool
}

// EdgeRuleSuggestionField is one pre-filled recipe parameter.
type EdgeRuleSuggestionField struct {
	Name  string
	Value string
}
