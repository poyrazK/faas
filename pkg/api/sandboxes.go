package api

// Sandbox sessions (ADR-20261027090013 §3): the control-plane API. A session
// is a live microVM an agent harness running elsewhere uses as its computer;
// its data-plane routes take the session token returned here.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SandboxCLIAppGrantsKey controls admission and use of sandbox app grants.
const SandboxCLIAppGrantsKey = "sandbox_cli_app_grants_enabled"

// SandboxIdentityKey is the operator's switch for sandbox OIDC identities:
// creating sessions with one, and minting their tokens (ADR-20261223213000).
const SandboxIdentityKey = "sandbox_identity_enabled"

// Sandbox session kinds and network modes (ADR-20261027090013 §1, §6).
const (
	SandboxKindEphemeral     = "ephemeral"
	SandboxKindPersistent    = "persistent"
	SandboxNetworkNone       = "none"
	SandboxNetworkRegistries = "registries"
	SandboxNetworkWeb        = "web"
)

// SandboxRegistryDomains is what a session in registries mode can resolve
// and reach (ADR-20261027090013 §6): package registries, git hosts and OS
// package mirrors, each with its subdomains, on TCP 443 only. Every other
// name is refused by the session's resolver, and an address it did not
// answer for one of these names is unreachable.
var SandboxRegistryDomains = []string{
	// npm and Yarn.
	"npmjs.org", "npmjs.com", "yarnpkg.com",
	// PyPI.
	"pypi.org", "pythonhosted.org",
	// crates.io.
	"crates.io",
	// Go modules.
	"proxy.golang.org", "sum.golang.org",
	// GitHub: clones, archives, raw files and release assets.
	"github.com", "githubusercontent.com",
	// OS package mirrors over HTTPS (§10).
	"alpinelinux.org", "deb.debian.org", "security.debian.org", "archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com",
	// Container registries for Docker sessions (ADR-20261207161113 §5),
	// with the hosts their blob downloads redirect to. Docker Hub:
	// registry-1/auth/index on docker.io and its Cloudflare CDN on
	// docker.com. Its S3 bucket is in SandboxRegistryExactHosts.
	"docker.io", "docker.com",
	// GitHub (blobs on pkg-containers.githubusercontent.com, above), Quay
	// (cdnNN.quay.io), Google (gcr.io, *.pkg.dev, mirror.gcr.io; blobs on
	// the same hosts), Microsoft (blobs on *.data.mcr.microsoft.com) and
	// AWS public (its CloudFront distribution is an exact host).
	"ghcr.io", "quay.io", "gcr.io", "pkg.dev", "mcr.microsoft.com", "public.ecr.aws",
}

// SandboxRegistryExactHosts are registries-mode names matched exactly, never
// with subdomains: hosts under a shared cloud domain where anyone can name a
// subdomain. Any S3 bucket called "<x>.docker-images-prod" is served at
// <x>.docker-images-prod.s3.dualstack.us-east-1.amazonaws.com, so a suffix
// match would open a customer-owned bucket to a session.
var SandboxRegistryExactHosts = []string{
	// Docker Hub's blob bucket for US clients.
	"docker-images-prod.s3.dualstack.us-east-1.amazonaws.com",
	// AWS public ECR's blob CloudFront distribution.
	"d2glxqk2uabbnd.cloudfront.net",
}

// SandboxRegistryHost reports whether a registries-mode session may resolve
// name: one of SandboxRegistryDomains or a subdomain of one, or exactly one
// of SandboxRegistryExactHosts.
func SandboxRegistryHost(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if name == "" {
		return false
	}
	for _, d := range SandboxRegistryDomains {
		if name == d || strings.HasSuffix(name, "."+d) {
			return true
		}
	}
	return slices.Contains(SandboxRegistryExactHosts, name)
}

// sandboxWebReservedTLDs are the last labels a web-mode session may not
// resolve: special-use and private names (RFC 6761, RFC 6762, RFC 8375,
// RFC 9476 and common private conventions), and Gregale's own internal
// namespaces (`<name>.internal`, `<service>.svc.gregale`).
var sandboxWebReservedTLDs = map[string]bool{
	"localhost": true, "local": true, "internal": true, "arpa": true, "test": true, "invalid": true,
	"example": true, "onion": true, "alt": true, "home": true, "lan": true, "corp": true,
	"intranet": true, "private": true, "localdomain": true, "gregale": true,
}

// SandboxWebHost reports whether a web-mode session may resolve name
// (ADR-20261112121456 §2): a public name of at least two labels, not an
// address literal, whose last label is not reserved or internal.
func SandboxWebHost(name string) bool {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if name == "" || len(name) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.HasPrefix(l, "-") || strings.HasSuffix(l, "-") {
			return false
		}
		for _, r := range l {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
				return false
			}
		}
	}
	tld := labels[len(labels)-1]
	if sandboxWebReservedTLDs[tld] || strings.Trim(tld, "0123456789") == "" {
		return false
	}
	return true
}

// ValidSandboxBrowseURL reports whether a gregale_browse URL may be fetched
// (ADR-20261116182615 §4): http or https, no credentials, a public host
// (SandboxWebHost), on the ports web mode reaches, at most 2048 bytes.
func ValidSandboxBrowseURL(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Port() {
	case "", "80", "443":
	default:
		return false
	}
	return SandboxWebHost(u.Hostname())
}

// ValidSandboxLoopbackURL reports whether raw is an http URL on the
// session's own loopback: the pages a session in none or registries mode
// may drive (ADR-20261128180713 §3).
func ValidSandboxLoopbackURL(raw string) bool {
	if raw == "" || len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Opaque != "" {
		return false
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		return false
	}
	// The browser's own CDP, live view and guest-init's ports are not pages.
	// The port is compared as a number, and only in its canonical form:
	// Chromium reads :09222 as 9222.
	if u.Port() == "" {
		return true
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || strconv.Itoa(port) != u.Port() || port <= 0 || port >= 65536 {
		return false
	}
	switch port {
	case SandboxBrowserCDPPort, sandboxBrowserChromiumCDPPort, SandboxBrowserLivePort:
		return false
	}
	return !slices.Contains(SandboxReservedPorts, port)
}

// ValidSandboxActionURL reports whether a browser action may load raw in a
// session of network mode: a public host in web mode, the session's own
// loopback otherwise (ADR-20261128180713 §3).
func ValidSandboxActionURL(raw, mode string) bool {
	if mode == SandboxNetworkWeb {
		return ValidSandboxBrowseURL(raw)
	}
	return ValidSandboxLoopbackURL(raw)
}

// ValidSandboxUploadPath reports whether p is a file an upload action may
// hand a page: a clean absolute path under /workspace, with no "..".
func ValidSandboxUploadPath(p string) bool {
	if len(p) > 1024 || !strings.HasPrefix(p, "/workspace/") || strings.ContainsAny(p, "\x00\r\n") {
		return false
	}
	return path.Clean(p) == p && !strings.Contains(p, "/../") && !strings.HasSuffix(p, "/..")
}

// Sandbox problem codes.
const (
	CodeSandboxNotFound = "sandbox_not_found"
	// CodeSandboxEnded: the session closed, expired or failed.
	CodeSandboxEnded = "sandbox_ended"
	// CodeSandboxNotPausable: a pause of a session that is not a running
	// persistent one, or a resume of one that is not paused
	// (ADR-20261122132055 §1).
	CodeSandboxNotPausable = "sandbox_not_pausable"
	// CodeSandboxNotForkable: a fork of a session that is not running or
	// paused with a capture, or is a task or closing (ADR-20261122132055 §3).
	CodeSandboxNotForkable = "sandbox_not_forkable"
	// CodeSandboxUnsupported: the request asks for something sessions do
	// not offer yet; the detail names it.
	CodeSandboxUnsupported = "sandbox_unsupported"
	// These create refusals clear when the grant switch or immutable image becomes ready.
	CodeSandboxCLIAppGrantsDisabled = "sandbox_cli_app_grants_disabled"
	CodeSandboxBootImageUnavailable = "sandbox_boot_image_unavailable"
	// CodeSandboxNotReady: the session's VM is not booted yet, or the token
	// was read before it was; read the session again and retry.
	CodeSandboxNotReady = "sandbox_not_ready"

	// Refusals from the session's VM (ADR-20261027090013 §4).
	// CodeSandboxEntryNotFound: no such workspace path or background
	// command.
	CodeSandboxEntryNotFound     = "sandbox_entry_not_found"
	CodeSandboxPathExists        = "sandbox_path_exists"
	CodeSandboxFileConflict      = "sandbox_file_conflict"
	CodeSandboxOutsideWorkspace  = "sandbox_path_outside_workspace"
	CodeSandboxPermissionDenied  = "sandbox_permission_denied"
	CodeSandboxNotADirectory     = "sandbox_not_a_directory"
	CodeSandboxIsADirectory      = "sandbox_is_a_directory"
	CodeSandboxDirectoryNotEmpty = "sandbox_directory_not_empty"
	CodeSandboxTooLarge          = "sandbox_too_large"
	// CodeSandboxBusy: the session runs as many operations or keeps as many
	// background commands as it can.
	CodeSandboxBusy               = "sandbox_busy"
	CodeSandboxCommandStartFailed = "sandbox_command_start_failed"
	// CodeSandboxCommandConflict means a retained command already used the
	// supplied idempotency key for different start parameters.
	CodeSandboxCommandConflict = "sandbox_command_conflict"
	// CodeSandboxCommandEnded: input for a background command that has
	// exited, or whose input was already ended.
	CodeSandboxCommandEnded = "sandbox_command_ended"
	// CodeSandboxInputStalled: a background command stopped reading its
	// input; part of it may have been written, so it is not safe to resend.
	CodeSandboxInputStalled = "sandbox_input_stalled"
	// CodeSandboxSyncConflict: a workspace sync met paths that both sides
	// changed since they last agreed (ADR-20261218140941); the problem's
	// sync_conflicts lists them and nothing was changed.
	CodeSandboxSyncConflict = "sandbox_sync_conflict"
	// CodeSandboxSyncBulkDelete: a workspace sync would delete more of one
	// side's files than it does unasked, so the CLI stopped it before
	// changing anything; --allow-deletes makes the deletes.
	CodeSandboxSyncBulkDelete = "sandbox_sync_bulk_delete"
	// CodeSandboxSyncMissingChunks: a chunked sync named chunks the sandbox
	// does not hold (dropped from its store, or a file they were in
	// changed); send them again and retry.
	CodeSandboxSyncMissingChunks = "sandbox_sync_missing_chunks"

	// Persisted workspaces (ADR-20261027090013 step 7).
	// CodeSandboxSnapshotNotFound: no such snapshot, or one not ready,
	// expired or being deleted.
	CodeSandboxSnapshotNotFound = "sandbox_snapshot_not_found"
	// CodeSandboxArtifactInspectionTooLarge directs readers to download an
	// archive whose verification would exceed the MCP request budget.
	CodeSandboxArtifactInspectionTooLarge = "sandbox_job_artifact_inspection_too_large"
	// CodeSandboxWorkspaceUnavailable: a session's persisted workspace could
	// not be unpacked when it booted, or a persist could not be recorded.
	CodeSandboxWorkspaceUnavailable = "sandbox_workspace_unavailable"
	CodeSandboxWorkspaceCaptureBusy = "sandbox_workspace_capture_busy"
	// CodeSandboxEgressProxyUnavailable: the node could not send a session
	// through its customer egress proxy (ADR-20261202083459 §3); the session
	// ends rather than waiting for a node that can.
	CodeSandboxEgressProxyUnavailable = "egress_proxy_unavailable"
	// CodeSandboxCredentialBrokerUnsupported: the node or the guest could
	// not broker a session's credentials (ADR-20261208174206 §6); the
	// session never runs with a value inside.
	CodeSandboxCredentialBrokerUnsupported = "credential_broker_unsupported"
	// CodeSandboxDockerUnavailable: a session that asked for Docker could
	// not start its daemon (ADR-20261207161113 §1), for example an image
	// without a Docker Engine; the session ends with the guest's reason.
	CodeSandboxDockerUnavailable = "sandbox_docker_unavailable"
	// CodeSandboxNetworkUpdateUnsupported: a running session's node
	// predates live network updates (ADR-20261210094342 §2); nothing
	// changed.
	CodeSandboxNetworkUpdateUnsupported = "sandbox_network_update_unsupported"
	// CodeSandboxNetworkUpdatePending: the change is recorded but the VM
	// did not apply it within SandboxNetworkUpdateWaitSec; it still applies,
	// or the session closes (ADR-20261210094342 §2).
	CodeSandboxNetworkUpdatePending = "sandbox_network_update_pending"

	// Exposed ports (ADR-20261027090013 §11).
	// CodeSandboxPreviewDomainNotFound: the account has no such preview domain.
	CodeSandboxPreviewDomainNotFound = "sandbox_preview_domain_not_found"
	// CodeSandboxPreviewDomainConflict: this or another account has the domain.
	CodeSandboxPreviewDomainConflict = "sandbox_preview_domain_conflict"
	// CodeSandboxPreviewHostnameTaken: another live port has the chosen name.
	CodeSandboxPreviewHostnameTaken = "sandbox_preview_hostname_taken"
	// CodeSandboxPortClosed: nothing listens on the exposed guest port.
	CodeSandboxPortClosed = "sandbox_port_closed"
	// CodeSandboxPreviewTimeout: the server behind the port accepted the
	// request and sent no response headers within the preview's wait.
	CodeSandboxPreviewTimeout = "sandbox_preview_timeout"
	// CodeSandboxPreviewsOff: this installation has no preview domain.
	CodeSandboxPreviewsOff = "sandbox_previews_off"

	// SandboxTokenHeader carries a fresh session token on a data-plane
	// answer whose call resumed the session or found it moved
	// (ADR-20261122132055 §1): use it for the session's next calls.
	SandboxTokenHeader = "X-Gregale-Sandbox-Token"
	// SandboxTokenExpiresHeader is that token's expiry, RFC 3339.
	SandboxTokenExpiresHeader = "X-Gregale-Sandbox-Token-Expires-At"

	// Templates (ADR-20261027090013 step 10, part three).
	// CodeSandboxTemplateNotFound: the account has no template of that name.
	CodeSandboxTemplateNotFound = "sandbox_template_not_found"
	// CodeSandboxTemplateNotReady: the template has no finished build yet.
	CodeSandboxTemplateNotReady = "sandbox_template_not_ready"
	// CodeSandboxTemplateBuildUnavailable: a pinned build is no longer retained.
	CodeSandboxTemplateBuildUnavailable = "sandbox_template_build_unavailable"
)

// SandboxTemplateRequest creates a template, or replaces an existing one's
// start and ready commands (PUT /v1/sandbox-templates/{name}). Its image is
// built by deploying a Dockerfile directory to the template's build app.
type SandboxTemplateRequest struct {
	// StartCmd runs in the background when a session from the template
	// boots (e2b.toml start_cmd); ReadyCmd is polled until it exits 0
	// (ready_cmd), for at most ReadyTimeoutS (default 60), before the
	// session is ready.
	StartCmd      string `json:"start_cmd,omitempty"`
	ReadyCmd      string `json:"ready_cmd,omitempty"`
	ReadyTimeoutS int    `json:"ready_timeout_s,omitempty"`
}

// SandboxTemplate is a template and its build state.
type SandboxTemplate struct {
	Name string `json:"name"`
	// App is the slug of the platform-managed app that builds the
	// template; deploy the Dockerfile directory to it.
	App           string    `json:"app"`
	StartCmd      string    `json:"start_cmd,omitempty"`
	ReadyCmd      string    `json:"ready_cmd,omitempty"`
	ReadyTimeoutS int       `json:"ready_timeout_s"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	// Ready is true once a build finished; sessions boot the newest
	// finished build.
	Ready bool `json:"ready"`
	// Build is the newest build, if any.
	Build   *SandboxTemplateBuild `json:"build,omitempty"`
	BuiltAt *time.Time            `json:"built_at,omitempty"`
}

// SandboxTemplateBuild is one build of a template: a deployment of its app.
type SandboxTemplateBuild struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// SandboxTemplateList is GET /v1/sandbox-templates.
type SandboxTemplateList struct {
	Items []SandboxTemplate `json:"items"`
}

// ErrSandboxTemplateNotFound is a template the account does not have.
func ErrSandboxTemplateNotFound(name string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxTemplateNotFound, "Sandbox template not found",
		fmt.Sprintf("no sandbox template named %q", name))
}

// ErrSandboxTemplateNotReady is a session from a template with no finished
// build.
func ErrSandboxTemplateNotReady(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxTemplateNotReady, "Sandbox template not built",
		fmt.Sprintf("sandbox template %q has no finished build; build it with gregale sandbox template publish", name))
}

// ErrSandboxTemplateBuildUnavailable is a job whose pinned build is gone.
func ErrSandboxTemplateBuildUnavailable(name, buildID string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxTemplateBuildUnavailable, "Sandbox template build unavailable",
		fmt.Sprintf("build %s of sandbox template %q is no longer available. Start a new job to use the latest build", buildID, name))
}

// ValidSandboxTemplateName reports a template name: 1-63 lowercase letters,
// digits and inner hyphens.
func ValidSandboxTemplateName(name string) bool {
	if len(name) < 1 || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// CreateSandboxRequest creates a sandbox session from a harness preset.
// Omitted fields take the defaults: the preset's RAM within the plan's
// AgentRunRAMMBMax, kind ephemeral, network registries, an idle timeout of
// SandboxIdleExpirySec and a lifetime of the plan's SandboxMaxLifetimeSec.
type CreateSandboxRequest struct {
	Preset string `json:"preset"`
	// Name names the session among the account's open ones: 1-63 lowercase
	// letters, digits and inner hyphens. It is free again once the session is
	// closed or ends (ADR-20261224200000 §1).
	Name string `json:"name,omitempty"`
	// GetOrCreate returns the open session of Name when there is one, as it
	// is: the request's other fields shape only a new session.
	GetOrCreate bool   `json:"get_or_create,omitempty"`
	Kind        string `json:"kind,omitempty"`
	RAMMB       int    `json:"ram_mb,omitempty"`
	Tenant      string `json:"tenant,omitempty"`
	// CLIApp grants the session read-only CLI access to one personal app.
	CLIApp string `json:"cli_app,omitempty"`
	// Identity names the OIDC identity processes in the session can mint
	// tokens for (ADR-20261223213000): 3-40 lowercase letters, digits and
	// hyphens. It needs the sandboxes:identity scope and an ephemeral
	// session, as does every later call that enters the session.
	Identity     string          `json:"identity,omitempty"`
	Network      *SandboxNetwork `json:"network,omitempty"`
	IdleTimeoutS int             `json:"idle_timeout_s,omitempty"`
	LifetimeS    int             `json:"lifetime_s,omitempty"`
	// PausedRetentionS is how long a persistent session stays paused before
	// it is deleted; left out, the plan's SandboxPausedRetentionDays
	// (ADR-20261227171500).
	PausedRetentionS int64             `json:"paused_retention_s,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	// SnapshotID starts the session from a persisted workspace.
	SnapshotID string `json:"snapshot_id,omitempty"`
	// Ports exposes guest ports from the start, as POST
	// /v1/sandboxes/{id}/ports does (visibility private by default). They
	// need preview hosts (FAAS_SANDBOX_PREVIEW_DOMAIN).
	Ports []ExposeSandboxPortRequest `json:"ports,omitempty"`
	// Image boots the session from a customer OCI image in place of a
	// preset; the session is queued until the image is cached (the
	// image-run cache, ImageRunCachedImages).
	Image string `json:"image,omitempty"`
	// Checkpoint starts the session from a ready checkpoint, by id or name
	// (ADR-20261209094558 §1.1): it restores the checkpoint's memory and
	// disk, and takes its source's shape, so the request names no preset,
	// image, template, size, network or snapshot of its own.
	Checkpoint string `json:"checkpoint,omitempty"`
	// Volumes attaches named volumes (ADR-20261209094558 §2.3): one
	// read-write, or a stored version read-only. At most
	// SandboxVolumeAttachMax.
	Volumes []SandboxVolumeAttach `json:"volumes,omitempty"`
	// Template boots the session from a sandbox template's newest finished
	// build in place of a preset or image.
	Template string `json:"template,omitempty"`
	// Browser boots a preset session with the sandbox browser running and
	// its DevTools protocol exposed privately on SandboxBrowserCDPPort
	// (ADR-20261116182615 §1). It needs SandboxBrowserRAMMBMin.
	Browser bool `json:"browser,omitempty"`
	// Resolution is a desktop session's screen, WIDTHxHEIGHT, from
	// SandboxDesktopWidthMin x SandboxDesktopHeightMin to
	// SandboxDesktopWidthMax x SandboxDesktopHeightMax; empty is
	// SandboxDesktopDefaultResolution. Only preset desktop takes it
	// (ADR-20261124075005 §1).
	Resolution string `json:"resolution,omitempty"`
	// BrowserProfile starts the browser with a saved browser profile
	// (ADR-20261128180713 §2): created on first use, saved back on close
	// when its mode is read_write (the default). It needs Browser.
	BrowserProfile *SandboxBrowserProfileRef `json:"browser_profile,omitempty"`
	// DesktopProfile starts a preset desktop session on a saved desktop
	// profile, its user's home (ADR-20261124075005 amendment 10): created
	// on first use, saved back on close and on hand-back when its mode is
	// read_write (the default). It needs preset desktop.
	DesktopProfile *SandboxBrowserProfileRef `json:"desktop_profile,omitempty"`
	// Record records the browser session (ADR-20261201081510), or the
	// desktop of a preset desktop session (ADR-20261124075005 amendment 7):
	// its frames, paused while a person holds control, and a timeline of
	// its actions, kept for the plan's SandboxBrowserRecordingRetentionDays.
	// It needs Browser or preset desktop.
	Record bool `json:"record,omitempty"`
	// MaxActions caps the actions the session runs below the plan's
	// SandboxBrowserActionsMax (ADR-20261203195815 §4); 0 is the plan's.
	// It needs Browser or preset desktop.
	MaxActions int `json:"max_actions,omitempty"`
	// Locale (a BCP 47 tag such as de-DE), Timezone (an IANA zone such as
	// Europe/Berlin) and Geolocation set what a browser or desktop
	// session's pages and apps see (ADR-20261204171327 §1). Unset, a
	// session leaving through an egress proxy that names its country takes
	// that country's locale and timezone; otherwise en-US and UTC.
	// Geolocation is for browser sessions only.
	Locale      string              `json:"locale,omitempty"`
	Timezone    string              `json:"timezone,omitempty"`
	Geolocation *SandboxGeolocation `json:"geolocation,omitempty"`
	// Device (a SandboxDevicePresets name such as iphone-15) or Viewport
	// (an explicit size) and UserAgent set the device a browser session's
	// pages render as (ADR-20261205144118 §1). Device and Viewport are
	// exclusive; UserAgent overrides the preset's, and {chrome} in it is the
	// session's Chromium version. Browser sessions only.
	Device    string           `json:"device,omitempty"`
	Viewport  *SandboxViewport `json:"viewport,omitempty"`
	UserAgent string           `json:"user_agent,omitempty"`
	// CaptureBodies keeps response and request bodies in the browser
	// session's network capture (ADR-20261206083500 §3).
	CaptureBodies bool `json:"capture_bodies,omitempty"`
	// AllowPaymentFrames lets the browser session's agents type into
	// payment providers' frames (ADR-20261128180713 §4); without it they
	// read them, and type and select there are refused.
	AllowPaymentFrames bool `json:"allow_payment_frames,omitempty"`
	// SignedRequests has the browser session sign its requests as Gregale's
	// browser (Web Bot Auth, ADR-20261226130000), so a site can tell it from
	// one that only claims to be.
	SignedRequests bool `json:"signed_requests,omitempty"`
	// Dialogs is how the browser session answers its pages' JavaScript
	// dialogs (ADR-20261206152828 §2): one of SandboxBrowserDialogPolicies,
	// "" for auto.
	Dialogs string `json:"dialogs,omitempty"`
	// RequestRules and BlockResourceTypes control the browser session's
	// requests from its first page (ADR-20261214102716 §1, §3): rules
	// matched in order, then one block rule for the resource types.
	// Browser sessions only.
	RequestRules       []SandboxBrowserRequestRule `json:"request_rules,omitempty"`
	BlockResourceTypes []string                    `json:"block_resource_types,omitempty"`
	// Pull and RegistryAuth go with Image, as on image runs: "always"
	// re-pulls a cached image so a moved tag resolves again, and
	// RegistryAuth is stored sealed on the image's runner job for its
	// registry host.
	Pull         string                `json:"pull,omitempty"`
	RegistryAuth *ImageRunRegistryAuth `json:"registry_auth,omitempty"`
	// VCPU and VolumeGB size a persistent session (ADR-20261122132055 §4,
	// §5): its vCPUs within SandboxPersistentVCPUMax and its workspace
	// volume within SandboxVolumeMaxGB (SandboxVolumeDefaultGB when 0).
	VCPU     int `json:"vcpu,omitempty"`
	VolumeGB int `json:"volume_gb,omitempty"`
	// Credentials are brokered (ADR-20261208174206 §1): the guest sees only
	// each one's placeholder, which the agent egress gateway's proxy swaps
	// for the value on requests to its hosts. They need network web or
	// registries.
	Credentials []SandboxCredential `json:"credentials,omitempty"`
	// Docker starts a Docker Engine in the session before it is ready
	// (ADR-20261207161113 §1): images and containers live on the
	// session's own disk, and the session needs SandboxDockerRAMMBMin.
	Docker bool `json:"docker,omitempty"`
	// Private lets the session call the account's internal apps by name and
	// join a group of sessions that reach each other (ADR-20261223130000 §1).
	Private *SandboxPrivate `json:"private,omitempty"`
	// MCP lets the session call tools of the account's own MCP servers at
	// SandboxMCPURL, without their credentials (ADR-20261231093237).
	MCP *SandboxMCP `json:"mcp,omitempty"`
	// Briefing tells the preset's coding agent about its sandbox through the
	// agent's own system instruction file (ADR-20270101160500 §3). Left out,
	// a session of an agent preset gets it; false turns it off.
	Briefing *bool `json:"briefing,omitempty"`
	// SelfService is what a process in the session may do to the session
	// itself: checkpoint, extend and ports (ADR-20270101160500 §5). Left out,
	// nothing.
	SelfService []string `json:"self_service,omitempty"`
	// RegistryCredentials brokers a project's stored private-registry
	// credentials to the session's Docker Engine (ADR-20261207161113 §12):
	// docker pull authenticates with placeholders the egress proxy swaps.
	// Needs Docker.
	RegistryCredentials *SandboxRegistryCredentials `json:"registry_credentials,omitempty"`
}

// SandboxImageSource is a seller image to cache for a session: the image,
// its pull policy and its registry credential (CreateSandboxRequest).
type SandboxImageSource struct {
	Image        string
	Pull         string
	RegistryAuth *ImageRunRegistryAuth
	// PublicOnly refuses an image the account cached with a registry
	// credential: an agent named it, and supplies none.
	PublicOnly bool
}

// SandboxPresetTemplate is the preset recorded for a session booted from a
// sandbox template.
const SandboxPresetTemplate = "template"

// SandboxPresetCodeInterpreter boots the platform's code-interpreter image,
// whose sessions run code in Jupyter kernels (ADR-20261027090013 step 14).
// apid turns it into an image session, so sessions record preset image.
const SandboxPresetCodeInterpreter = "code-interpreter"

// SandboxPresetUbuntu boots the platform's Ubuntu (glibc) sandbox computer
// (ADR-20261128180407). apid turns it into an image session, so sessions
// record preset image.
const SandboxPresetUbuntu = "ubuntu"

// SandboxPresetDesktop boots the platform's desktop image: Xfce on a virtual
// screen, driven with gregale-desktop and watched over noVNC
// (ADR-20261124075005). Sessions record preset desktop and their
// desktop_resolution, and boot the shared desktop base as drive0
// (amendment 2), not an image.
const SandboxPresetDesktop = "desktop"

// SandboxDesktopViewPort serves a desktop's interactive noVNC view and
// SandboxDesktopViewOnlyPort its view-only one; both are exposed privately
// with the session (ADR-20261124075005 §5).
const (
	SandboxDesktopViewPort     = 6080
	SandboxDesktopViewOnlyPort = 6081
	sandboxDesktopVNCPort      = 5900
	sandboxDesktopVNCViewPort  = 5901
)

// SandboxDesktopControlPorts returns the guest ports serving or backing the
// desktop's interactive and view-only displays.
func SandboxDesktopControlPorts() []int32 {
	return []int32{SandboxDesktopViewPort, SandboxDesktopViewOnlyPort, sandboxDesktopVNCPort, sandboxDesktopVNCViewPort}
}

// IsSandboxDesktopControlPort reports whether port is a built-in desktop display port.
func IsSandboxDesktopControlPort(port int) bool {
	switch port {
	case SandboxDesktopViewPort, SandboxDesktopViewOnlyPort, sandboxDesktopVNCPort, sandboxDesktopVNCViewPort:
		return true
	default:
		return false
	}
}

// SandboxTemplateRefPrefix starts the image reference a template session
// records: template:<name>.
const SandboxTemplateRefPrefix = "template:"

// SandboxPresetImage is the preset recorded for a session booted from a
// seller image.
const SandboxPresetImage = "image"

// SandboxBrowserCDPPort is the guest port gregale-browser serves the
// browser's DevTools protocol on (ADR-20261112133503).
const (
	SandboxBrowserCDPPort         = 9222
	sandboxBrowserChromiumCDPPort = SandboxBrowserCDPPort - 1
)

// SandboxBrowserControlPorts returns the relay and Chromium's backing DevTools port.
func SandboxBrowserControlPorts() []int32 {
	return []int32{SandboxBrowserCDPPort, sandboxBrowserChromiumCDPPort}
}

// IsSandboxBrowserControlPort reports whether port belongs to the built-in DevTools service.
func IsSandboxBrowserControlPort(port int) bool {
	return port == SandboxBrowserCDPPort || port == sandboxBrowserChromiumCDPPort
}

// SandboxBrowserLivePort is the guest port gregale-browser serves the live
// view on (ADR-20261128180713 §1).
const SandboxBrowserLivePort = 9223

// Browser action kinds (ADR-20261117065818 §1, ADR-20261128180713 §3,
// ADR-20261202083459 §4, ADR-20261206083500 §4, ADR-20261206194509 §2,
// ADR-20261208072512 §2, ADR-20261210083758 §1, ADR-20261211201414 §3–§4,
// ADR-20261202083459 amendments 1–2),
// as gregale-browser act takes them.
var SandboxBrowserActionKinds = []string{"navigate", "click", "type", "press", "scroll", "back", "snapshot",
	"select", "hover", "wait", "upload", "tab_open", "tab_switch", "tab_close", SandboxBrowserActionMCP,
	SandboxBrowserActionNetwork, SandboxBrowserActionConsole, SandboxBrowserActionNetworkBody, SandboxBrowserActionHAR,
	SandboxBrowserActionStorageStateImport, SandboxBrowserActionStorageStateExport, SandboxBrowserActionPDF,
	SandboxBrowserActionExtract, SandboxBrowserActionDrag, SandboxBrowserActionCheck, SandboxBrowserActionRequestHelp,
	SandboxBrowserActionTypeSecret}

// SandboxDesktopActionKinds are a desktop session's action kinds
// (ADR-20261124075005 amendment 4): gregale_desktop's actions, each a
// gregale-desktop command that vmmd runs under act with a screenshot after
// it. desktop_screenshot runs no command. desktop_tree and desktop_element
// read the accessibility tree and act on one of its elements (amendment 9).
// desktop_steps runs several of the step kinds in order (amendment 23).
// desktop_find_text reads where text is on the screen (amendment 25).
// desktop_choose_file chooses a file in the open file dialog (amendment 26).
// desktop_request_help asks a person for help and desktop_type_secret types
// one of the session's typed credentials (amendment 27).
// desktop_help_status reads how the last help request ended; only agentd
// sends it, for a computer-use run that waits (ADR-20261215080439 §5).
var SandboxDesktopActionKinds = []string{"desktop_screenshot", "desktop_click", "desktop_move", "desktop_drag", "desktop_mouse_down",
	"desktop_mouse_up", "desktop_scroll", "desktop_type", "desktop_key", "desktop_launch", "desktop_open", "desktop_windows",
	"desktop_tree", "desktop_element", SandboxDesktopActionSteps, SandboxDesktopActionFindText, SandboxDesktopActionChooseFile,
	SandboxDesktopActionRequestHelp, SandboxDesktopActionTypeSecret, SandboxDesktopActionHelpStatus}

// SandboxDesktopActionRequestHelp is the desktop kind that asks a person
// for help in the live view (ADR-20261124075005 amendment 27 §1). Its text
// is one of SandboxDesktopHelpReasons.
const SandboxDesktopActionRequestHelp = "desktop_request_help"

// SandboxDesktopActionTypeSecret is the desktop kind that types one of the
// session's typed credentials into the focused field (amendment 27 §2). Its
// text is the credential's name; the value never enters the action.
const SandboxDesktopActionTypeSecret = "desktop_type_secret"

// SandboxDesktopHelpReasons are why an agent asks a person for help
// (amendment 27 §1). A reason is one of these words, never the model's own
// text: it reaches a person's email and channels.
var SandboxDesktopHelpReasons = []string{"sign_in", "verification_code", "captcha", "confirmation", "other"}

// SandboxDesktopHelpReasonText is how a notification names a help reason.
func SandboxDesktopHelpReasonText(reason string) string {
	switch reason {
	case "sign_in":
		return "a sign-in"
	case "verification_code":
		return "a verification code"
	case "captcha":
		return "a CAPTCHA"
	case "confirmation":
		return "a confirmation only a person should give"
	case SandboxHelpReasonPayment:
		return "entering payment details"
	}
	return "something it cannot do itself"
}

// SandboxDesktopActionChooseFile is the desktop kind that chooses a file in
// the open file dialog (ADR-20261124075005 amendment 26): the guest types
// its target, a path (~ the home folder), into the dialog's location field
// and confirms it, refusing a path that is not there.
const SandboxDesktopActionChooseFile = "desktop_choose_file"

// SandboxDesktopActionFindText is the desktop kind that answers where a text
// is on the screen, read by OCR (ADR-20261124075005 amendment 25). A
// desktop_click with text and no point clicks the one place that text is.
const SandboxDesktopActionFindText = "desktop_find_text"

// SandboxDesktopReadsText reports whether a desktop action reads the
// screen's text (amendment 25): a find_text, or a click with text and no
// point. It runs within SandboxDesktopTextTimeoutSec.
func SandboxDesktopReadsText(kind, text string, point bool) bool {
	return kind == SandboxDesktopActionFindText || kind == "desktop_click" && text != "" && !point
}

// SandboxDesktopActionSteps is the desktop kind that runs a list of steps,
// each one of SandboxDesktopStepKinds (ADR-20261124075005 amendment 23).
const SandboxDesktopActionSteps = "desktop_steps"

// SandboxDesktopStepKinds are the kinds a desktop_steps step takes: the
// actions that change the screen; a screenshot, the window list, a tree and
// steps itself are not steps.
var SandboxDesktopStepKinds = []string{"desktop_click", "desktop_move", "desktop_drag", "desktop_mouse_down", "desktop_mouse_up",
	"desktop_scroll", "desktop_type", "desktop_key", "desktop_launch", "desktop_open", "desktop_element", SandboxDesktopActionChooseFile}

// SandboxDesktopStepWait is the desktop_steps step that pauses, for its
// wait_ms (ADR-20261215080439 amendment 5). Only agentd records it, for a
// computer-use run's wait members; it is no action of its own and not one
// of the kinds an agent's steps take (SandboxDesktopStepKinds).
const SandboxDesktopStepWait = "desktop_wait"

// SandboxDesktopTreeScopes are what a desktop tree reads (ADR-20261124075005
// amendment 9): the focused program's active window, or every program's
// showing windows.
var SandboxDesktopTreeScopes = []string{"window", "all"}

// sandboxDesktopElementAction is an element action gregale-desktop element
// takes: click, mouse_click, focus, set_text or an accessibility action
// named in the tree, such as press or expand_or_contract.
var sandboxDesktopElementAction = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9 _-]{0,31}$`)

// ValidSandboxDesktopElementAction reports whether action is an element
// action name (ADR-20261124075005 amendment 9 §4).
func ValidSandboxDesktopElementAction(action string) bool {
	return sandboxDesktopElementAction.MatchString(action)
}

// SandboxDesktopButtons are the mouse buttons a desktop action presses.
var SandboxDesktopButtons = []string{"left", "middle", "right"}

// SandboxBrowserWaitFor are the conditions a wait action takes.
var SandboxBrowserWaitFor = []string{"text", "ref_gone", "url_contains", "load", "ms",
	SandboxBrowserWaitSelector, SandboxBrowserWaitNetworkIdle}

// SandboxBrowserKeys are the keys a press action takes.
var SandboxBrowserKeys = []string{"Enter", "Tab", "Escape", "Backspace", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight",
	"PageUp", "PageDown", "Home", "End"}

// SandboxImageDefaultRAMMB is a seller-image session's RAM when ram_mb is
// omitted, within the plan's AgentRunRAMMBMax.
const SandboxImageDefaultRAMMB = 1024

// SandboxNetwork is a session's egress (ADR-20261027090013 §6).
type SandboxNetwork struct {
	Mode string `json:"mode"`
	// Policy names the account's network policy a web-mode session uses
	// (ADR-20261230143000). Allow and Deny can narrow it, and an edit of the
	// policy reaches the session while it runs. In a network update an omitted
	// policy is kept, and SandboxNetworkPolicyNone takes the session off it.
	Policy string `json:"policy,omitempty"`
	// Allow and Deny narrow a web-mode session's domains
	// (ADR-20261117091026 §2): rules added to the account's default
	// policy, never widening it.
	Allow []string `json:"allow,omitempty"`
	Deny  []string `json:"deny,omitempty"`
	// Enforcement is SandboxEnforcementReport for a session whose own Allow
	// and Deny are only reported (ADR-20261228185458 §6): the account's policy
	// alone is enforced, and the traffic log marks what the rules would have
	// refused. Empty enforces them. In an answer Allow and Deny are the
	// enforced policy, and Reported the rules only reported.
	Enforcement string               `json:"enforcement,omitempty"`
	Reported    *SandboxEgressPolicy `json:"reported,omitempty"`
	// EgressProxy names one of the account's egress proxies a web-mode
	// session leaves through (ADR-20261202083459 §1).
	EgressProxy string `json:"egress_proxy,omitempty"`
	// StaticEgress asks for a static source address (ADR-20261220090000
	// §1): SandboxStaticEgressShared (the published pool) or
	// SandboxStaticEgressDedicated (the account's own). The session then runs
	// only on the nodes holding that address. Empty leaves from any node.
	StaticEgress string `json:"static_egress,omitempty"`
}

// How a session's own egress rules apply (ADR-20261228185458 §6).
const (
	SandboxEnforcementEnforce = "enforce"
	SandboxEnforcementReport  = "report"
)

// The static egress a session may ask for (ADR-20261220090000 §1).
const (
	SandboxStaticEgressSharedMode    = "shared"
	SandboxStaticEgressDedicatedMode = "dedicated"
)

// SandboxEgressAddresses is GET /v1/sandbox-egress-addresses
// (ADR-20261220090000 §2): the addresses sandbox sessions with static egress
// leave from, for a customer's allowlist. Shared is the published pool;
// Dedicated is the account's own.
type SandboxEgressAddresses struct {
	Shared []string `json:"shared"`
	// Shared6 is the pool's IPv6 addresses (§4): a pool node with IPv6 gives
	// its sessions IPv6 too, and that traffic leaves from these.
	Shared6   []string `json:"shared6,omitempty"`
	Dedicated []string `json:"dedicated"`
}

// SandboxEgressProxy is a registered customer egress proxy
// (ADR-20261202083459 §1). Its URL, with any credentials, is sealed and
// never returned; Host, Port and Scheme are shown for recognition.
type SandboxEgressProxy struct {
	Name          string    `json:"name"`
	Scheme        string    `json:"scheme"`
	Host          string    `json:"host"`
	Port          int       `json:"port"`
	AUPAcceptedAt time.Time `json:"aup_accepted_at"`
	CreatedAt     time.Time `json:"created_at"`
	// Country is the ISO 3166-1 country the proxy exits in, if named
	// (ADR-20261204171327 §2).
	Country string `json:"country,omitempty"`
}

// CreateSandboxEgressProxyRequest is POST /v1/sandbox-egress-proxies.
// AcceptAUP must be true: the account takes responsibility for traffic
// through its proxy under the AUP addendum.
type CreateSandboxEgressProxyRequest struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	AcceptAUP bool   `json:"accept_aup"`
	// Country is the ISO 3166-1 country the proxy exits in (one of
	// CountryDefaults): sessions through it default to its locale and
	// timezone (ADR-20261204171327 §2).
	Country string `json:"country,omitempty"`
}

// SandboxBrowserChallengeChannels is PUT
// /v1/sandbox-browser-challenge-channels: the account's notification
// channels, by name, that get its sandbox browsers' CAPTCHA alerts
// (ADR-20261202083459 §3). An empty list unbinds all.
type SandboxBrowserChallengeChannels struct {
	Channels []string `json:"channels"`
}

// SandboxBrowserChallengeChannel is a bound channel.
type SandboxBrowserChallengeChannel struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// SandboxBrowserChallengeChannelsView answers GET and PUT
// /v1/sandbox-browser-challenge-channels.
type SandboxBrowserChallengeChannelsView struct {
	Channels []SandboxBrowserChallengeChannel `json:"channels"`
}

// SandboxEgressProxyNamespace binds a proxy's sealed URL to the proxy, so
// vmmd opens it only for a session that names that proxy.
func SandboxEgressProxyNamespace(proxyID string) string { return "sandbox_egress_proxy:" + proxyID }

// ValidSandboxEgressProxyName is a proxy name: lowercase letters, digits
// and dashes, at most 63, starting with a letter or digit.
func ValidSandboxEgressProxyName(name string) bool {
	if name == "" || len(name) > 63 || name[0] == '-' {
		return false
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// SandboxEgressPolicy is a web-mode domain policy (ADR-20261117091026 §1):
// a name is granted when no deny rule matches it and either allow is empty
// or an allow rule matches it. A rule matches its name and every name below.
type SandboxEgressPolicy struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// SandboxPreviewPolicy is the account's default IP allowlist of sandbox
// ports (ADR-20261224140700 §2): a client must be on it, besides a port's own
// list, to reach any port of any session. Empty is no restriction.
type SandboxPreviewPolicy struct {
	AllowedIPs []string `json:"allowed_ips"`
}

// States of a SandboxPreviewDomain.
const (
	// SandboxPreviewDomainPending: a DNS record is missing or wrong.
	SandboxPreviewDomainPending = "pending"
	// SandboxPreviewDomainIssuing: the records are right and the first
	// certificate is being ordered.
	SandboxPreviewDomainIssuing = "issuing"
	// SandboxPreviewDomainActive: previews answer on the domain.
	SandboxPreviewDomainActive = "active"
	// SandboxPreviewDomainFailed: the last order failed and no certificate
	// is valid; certificate_error says why and next_attempt_at when it is
	// tried again.
	SandboxPreviewDomainFailed = "failed"
)

// CreateSandboxPreviewDomainRequest registers a customer's domain for sandbox
// previews (ADR-20261225220552).
type CreateSandboxPreviewDomainRequest struct {
	Domain string `json:"domain"`
}

// SandboxPreviewDNSRecord is one DNS record the customer publishes. OK is
// whether the last check found it.
type SandboxPreviewDNSRecord struct {
	Type    string `json:"type"`
	Name    string `json:"name"`
	Value   string `json:"value"`
	Purpose string `json:"purpose"`
	OK      bool   `json:"ok"`
}

// SandboxPreviewDomain is a customer's domain whose names
// <port>-<sandbox id>.<domain> serve the account's sandbox previews. Warning
// says what sandboxes on the domain can read, when the domain shares cookies
// with a parent site.
type SandboxPreviewDomain struct {
	Domain               string                    `json:"domain"`
	State                string                    `json:"state"`
	Records              []SandboxPreviewDNSRecord `json:"records"`
	Verified             bool                      `json:"verified"`
	CertificateExpiresAt *time.Time                `json:"certificate_expires_at,omitempty"`
	CertificateError     string                    `json:"certificate_error,omitempty"`
	NextAttemptAt        *time.Time                `json:"next_attempt_at,omitempty"`
	CheckedAt            *time.Time                `json:"checked_at,omitempty"`
	CreatedAt            time.Time                 `json:"created_at"`
	Warning              string                    `json:"warning,omitempty"`
}

// SandboxPreviewDomainList answers GET /v1/sandbox-preview-domains.
type SandboxPreviewDomainList struct {
	Items []SandboxPreviewDomain `json:"items"`
}

// SandboxPreviewChallengeName is the name in the platform's challenge zone that
// a preview domain's _acme-challenge record points at. The domain's id is
// random, so no other account can name it.
func SandboxPreviewChallengeName(domainID, zone string) string { return domainID + "." + zone }

// SplitSandboxPreviewHost splits a host into its preview label and the domain
// under it; ok is false unless the first label has the form
// <port>-<sandbox id>.
func SplitSandboxPreviewHost(host string) (port int, sandboxID, domain string, ok bool) {
	_, domain, found := strings.Cut(host, ".")
	if !found {
		return 0, "", "", false
	}
	port, sandboxID, ok = ParseSandboxPreviewHost(host, domain)
	return port, sandboxID, domain, ok
}

// ParseSandboxPreviewHostname checks a chosen name (ADR-20261225220552 §6) and
// returns it in lower case. It must not look like a sandbox's own address.
func ParseSandboxPreviewHostname(raw string) (string, error) {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
	label, domain, ok := strings.Cut(host, ".")
	if !ok || !sandboxPreviewLabel.MatchString(label) {
		return "", errors.New("must be one label of a-z, 0-9 and - under your preview domain, such as demo.preview.example.com")
	}
	if domain, err := NormalizeSandboxPreviewDomain(domain); err != nil || domain == "" {
		return "", errors.New("must end in one of your preview domains")
	}
	if _, _, _, ok := SplitSandboxPreviewHost(host); ok {
		return "", errors.New("must not have the form <port>-<sandbox id>, which every sandbox already answers on")
	}
	return host, nil
}

var sandboxPreviewLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// SandboxEgress is a session's egress record (ADR-20261117091026 §4): the
// policy it was admitted under and the domains it was granted or refused.
type SandboxEgress struct {
	SandboxID string `json:"sandbox_id"`
	Mode      string `json:"mode"`
	// Policy names the network policy the session uses (ADR-20261230143000).
	Policy string `json:"policy,omitempty"`
	SandboxEgressPolicy
	// Revision is the session's network policy revision, which each PATCH
	// /v1/sandboxes/{id}/network bumps; AppliedRevision is the one its VM
	// runs (ADR-20261210094342 §6).
	Revision        int64 `json:"revision"`
	AppliedRevision int64 `json:"applied_revision"`
	// IPv6 says the running VM has IPv6 egress (ADR-20261213134629); false
	// when it is not running or its node gives it IPv4 only.
	IPv6 bool `json:"ipv6"`
	// Reported are the rules the session only reports.
	Reported *SandboxEgressPolicy  `json:"reported,omitempty"`
	Domains  []SandboxEgressDomain `json:"domains"`
}

// SandboxEgressDomain is one entry of a session's domain log. A grant names
// the registrable domain and has no Refused; a refusal says why: "policy"
// (the session's policy), "budget" (the plan's distinct-domain limit) or
// "platform" (a name Gregale never resolves for sessions, such as an
// address or an internal name). A policy or platform refusal names the name
// asked for.
type SandboxEgressDomain struct {
	Domain    string    `json:"domain"`
	Refused   string    `json:"refused,omitempty"`
	FirstSeen time.Time `json:"first_seen"`
}

// ValidSandboxEgressRule reports whether rule is a domain rule: a public
// name SandboxWebHost allows, lowercase, without a trailing dot.
func ValidSandboxEgressRule(rule string) bool {
	return rule != "" && rule == strings.ToLower(rule) && !strings.HasSuffix(rule, ".") && SandboxWebHost(rule)
}

// SandboxEgressRuleMatches reports whether rule matches name: name is rule
// or a name below it.
func SandboxEgressRuleMatches(rule, name string) bool {
	name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	return name == rule || strings.HasSuffix(name, "."+rule)
}

// SandboxEgressAllows reports whether a policy of allow and deny rules
// grants name on the web ports (ADR-20261117091026 §1). Deny wins; an empty
// allow allows every name the platform does. Rules with a port or a range
// never match here; see SandboxEgressNamePorts.
func SandboxEgressAllows(allow, deny []string, name string) bool {
	for _, rule := range deny {
		if SandboxEgressRuleMatches(rule, name) {
			return false
		}
	}
	if len(allow) == 0 {
		return true
	}
	for _, rule := range allow {
		if SandboxEgressRuleMatches(rule, name) {
			return true
		}
	}
	return false
}

// SandboxEgressRuleCovered reports whether rule falls under one of allow:
// every name rule matches, some allow rule matches too, on the same port;
// a range lies inside an allow range with the same port
// (ADR-20261211105334 §2).
func SandboxEgressRuleCovered(rule string, allow []string) bool {
	r, err := ParseSandboxEgressRule(rule)
	for _, s := range allow {
		if err != nil {
			if SandboxEgressRuleMatches(s, rule) {
				return true
			}
			continue
		}
		if a, aerr := ParseSandboxEgressRule(s); aerr == nil && sandboxEgressRuleCoveredBy(r, a) {
			return true
		}
	}
	return false
}

// UpdateSandboxRequest changes a live session's idle timeout, or its
// lifetime counted from its creation, within the plan's limits, or a
// persistent session's volume size or paused retention.
type UpdateSandboxRequest struct {
	IdleTimeoutS *int `json:"idle_timeout_s,omitempty"`
	LifetimeS    *int `json:"lifetime_s,omitempty"`
	// VolumeGB grows a paused persistent session's workspace volume
	// (ADR-20261122132055 §4); it never shrinks, and the session sees the
	// new size when it resumes.
	VolumeGB *int `json:"volume_gb,omitempty"`
	// PausedRetentionS is how long a persistent session stays paused before
	// it is deleted, SandboxPausedRetentionMinSec to
	// SandboxPausedRetentionMaxSec; 0 goes back to the plan's. A paused
	// session's clock starts again from this call (ADR-20261227171500).
	PausedRetentionS *int64 `json:"paused_retention_s,omitempty"`
}

// SandboxStorageHour is one metered hour of an account's paused sessions
// (ADR-20261122132055 §8).
type SandboxStorageHour struct {
	Hour           time.Time `json:"hour"`
	PausedSessions int       `json:"paused_sessions"`
	CaptureBytes   int64     `json:"capture_bytes"`
	VolumeBytes    int64     `json:"volume_bytes"`
	// BrowserProfileBytes: saved browser profiles (ADR-20261128180713 §2).
	BrowserProfileBytes int64 `json:"browser_profile_bytes,omitempty"`
	// BrowserRecordingBytes: stored browser recordings
	// (ADR-20261201081510 §4).
	BrowserRecordingBytes int64 `json:"browser_recording_bytes,omitempty"`
}

// SandboxStorageUsage is GET /v1/sandbox-storage: the metered hours of a
// window and their total in GB-hours (GiB stored for an hour). Storage above
// free_gb is billed at millicents_per_gib_month once billable is true
// (ADR-20261122132055 §8 amendment 2).
// SandboxSDK is GET /v1/sandbox-sdk: the sandbox SDK package files this
// control plane serves while the packages are on no public registry
// (ADR-20261027090013 §12, amendment 2026-12-17).
type SandboxSDK struct {
	// Version is every package's version, npm form (0.1.0-beta.1); the
	// wheels carry its PEP 440 form.
	Version string           `json:"version"`
	Files   []SandboxSDKFile `json:"files"`
}

// SandboxSDKFile is one package file: GET /v1/sandbox-sdk/{name}.
type SandboxSDKFile struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"` // npm | python
	SizeBytes int64  `json:"size_bytes"`
	SHA256    string `json:"sha256"`
}

type SandboxStorageUsage struct {
	From     time.Time            `json:"from"`
	To       time.Time            `json:"to"`
	Hours    []SandboxStorageHour `json:"hours"`
	GBHours  float64              `json:"gb_hours"`
	FreeGB   int64                `json:"free_gb"`
	Billable bool                 `json:"billable"`
	// MillicentsPerGiBMonth is the price above free_gb while billable.
	MillicentsPerGiBMonth int64 `json:"millicents_per_gib_month,omitempty"`
}

// SandboxUsage is GET /v1/sandboxes/{id}/usage (ADR-20261214155209 §1): the
// session VM's measured use so far, cumulative across pauses and resumes,
// and its charge (amendment 1). Seconds and GB-hours lag the VM by at most
// SandboxUsageReportSec; a session with no record yet reads as zeros.
type SandboxUsage struct {
	SandboxID       string  `json:"sandbox_id"`
	MeasuredSeconds float64 `json:"measured_seconds"`
	RunningSeconds  float64 `json:"running_seconds"`
	// PausedSeconds counts frozen time too; FrozenSeconds is its frozen part.
	PausedSeconds float64 `json:"paused_seconds"`
	FrozenSeconds float64 `json:"frozen_seconds"`
	// GBHours is the billable measured memory: GiB of private memory held
	// for an hour, paused and frozen time excluded.
	GBHours      float64            `json:"gb_hours"`
	PeakMemoryMB int64              `json:"peak_memory_mb"`
	Final        bool               `json:"final"`
	UpdatedAt    *time.Time         `json:"updated_at,omitempty"`
	Charge       SandboxUsageCharge `json:"charge"`
	// Estimate is the session's GB-hours priced at the overage rate.
	//
	// Deprecated: read Charge. Kept for one release (ADR-20261214155209
	// amendment 1).
	Estimate SandboxUsageEstimate `json:"estimate"`
}

// SandboxUsageReport is GET /v1/sandbox-usage (ADR-20261223210000 §3): the
// account's billed sandbox running time in [From, To), in total and, with
// GroupBy, by that label's value, most use first. GroupsOmitted counts the
// values past SandboxUsageGroupsMax, which the totals include.
type SandboxUsageReport struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	GroupBy string    `json:"group_by,omitempty"`
	SandboxUsageTotal
	RateMillicentsPerGBHour int64               `json:"rate_millicents_per_gb_hour"`
	Groups                  []SandboxUsageGroup `json:"groups"`
	GroupsOmitted           int64               `json:"groups_omitted,omitempty"`
}

// SandboxUsageTotal sums sessions' billed running time. ValueMillicents is
// it at the overage rate, before the plan's included GB-hours, which the
// whole account shares: it compares groups and is not an invoice amount.
type SandboxUsageTotal struct {
	GBHours         float64 `json:"gb_hours"`
	Sessions        int64   `json:"sessions"`
	ValueMillicents int64   `json:"value_millicents"`
}

// SandboxUsageGroup is the use of the sessions sharing one label value.
// Unlabelled marks the sessions without the label, whose Value is empty.
type SandboxUsageGroup struct {
	Value      string `json:"value"`
	Unlabelled bool   `json:"unlabelled,omitempty"`
	SandboxUsageTotal
}

// SandboxUsageCharge is what the session's running time costs this month
// (ADR-20261214155209 amendment 1). Basis is included while the account's
// monthly allowance covers it (AmountMillicents 0) and overage once part of
// it is past the allowance; AmountMillicents is that part at
// RateMillicentsPerGBHour. The session is priced as the month's newest use.
// Billed is true only while sandbox billing is live; in off and shadow the
// charge is what it would be.
type SandboxUsageCharge struct {
	AmountMillicents        int64  `json:"amount_millicents"`
	RateMillicentsPerGBHour int64  `json:"rate_millicents_per_gb_hour"`
	Basis                   string `json:"basis"`
	Billed                  bool   `json:"billed"`
}

// Sandbox usage charge bases.
const (
	SandboxUsageChargeIncluded = "included"
	SandboxUsageChargeOverage  = "overage"
)

// SandboxUsageEstimate prices a session's GB-hours. Basis names the price
// used; Billed is false.
//
// Deprecated: see SandboxUsageCharge.
type SandboxUsageEstimate struct {
	AmountMillicents        int64  `json:"amount_millicents"`
	RateMillicentsPerGBHour int64  `json:"rate_millicents_per_gb_hour"`
	Basis                   string `json:"basis"`
	Billed                  bool   `json:"billed"`
}

// SandboxStats is GET /v1/sandboxes/{id}/stats on the data plane
// (ADR-20261214155209 §2): a running session VM's samples of the last
// SandboxStatsHistory intervals, oldest first, and Current, the newest. State
// is running or frozen. Disk is the guest's last answer, read every
// SandboxStatsDiskSec while the VM is awake; nil until it answers.
type SandboxStats struct {
	SandboxID       string               `json:"sandbox_id"`
	State           string               `json:"state"`
	VCPUs           int                  `json:"vcpus"`
	MemoryLimitMB   int64                `json:"memory_limit_mb"`
	IntervalSeconds int                  `json:"interval_seconds"`
	Current         *SandboxStatsSample  `json:"current,omitempty"`
	History         []SandboxStatsSample `json:"history"`
	Disk            *SandboxDiskUsage    `json:"disk,omitempty"`
}

// SandboxStatsSample is one interval: CPUPercent is the CPU time the VM used
// as a share of its vCPUs (100 = all busy), MemoryBytes its private memory
// at the interval's end, RxBytes and TxBytes what the session received and
// sent during it.
type SandboxStatsSample struct {
	At          time.Time `json:"at"`
	CPUPercent  float64   `json:"cpu_percent"`
	MemoryBytes int64     `json:"memory_bytes"`
	RxBytes     int64     `json:"rx_bytes"`
	TxBytes     int64     `json:"tx_bytes"`
}

// SandboxDiskUsage is how full the filesystem holding /workspace was At.
type SandboxDiskUsage struct {
	UsedBytes  int64     `json:"used_bytes"`
	TotalBytes int64     `json:"total_bytes"`
	At         time.Time `json:"at"`
}

// Sandbox stats states.
const (
	SandboxStatsRunning = "running"
	SandboxStatsFrozen  = "frozen"
)

// SandboxUsageEstimateBasisOverage is the estimate priced at
// OverageMillicentsPerGBHour.
const SandboxUsageEstimateBasisOverage = "overage_rate"

// sandboxMBMillisPerGBHour is MiB·ms in one GiB-hour.
const sandboxMBMillisPerGBHour = 1024 * 3_600_000

// SandboxUsageGBHours converts billable MiB·ms to GiB-hours.
func SandboxUsageGBHours(billableMBMillis int64) float64 {
	return float64(billableMBMillis) / sandboxMBMillisPerGBHour
}

// SandboxUsageEstimateMillicents prices billable MiB·ms at rate millicents
// per GiB-hour, rounded down: the sum an agent key's budget is charged for
// the session (ADR-20261209153953 §3).
func SandboxUsageEstimateMillicents(billableMBMillis, rate int64) int64 {
	if billableMBMillis <= 0 || rate <= 0 {
		return 0
	}
	hi, lo := bits.Mul64(uint64(billableMBMillis), uint64(rate))
	if hi >= sandboxMBMillisPerGBHour {
		return math.MaxInt64
	}
	q, _ := bits.Div64(hi, lo, sandboxMBMillisPerGBHour)
	if q > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(q)
}

// ForkSandboxRequest forks a running or paused session
// (ADR-20261122132055 §3): Count new sessions (1 when 0, at most the plan's
// SandboxForkMax) start from its memory and volume as they are now. Kind is
// the forks' kind, ephemeral when empty; Labels are theirs, the source's
// when nil.
type ForkSandboxRequest struct {
	// Name names the sessions among the account's open ones: Name itself for
	// one, Name-1, Name-2 and so on for several. One taken name refuses the
	// request (ADR-20261224200000 amendment 2).
	Name   string            `json:"name,omitempty"`
	Count  int               `json:"count,omitempty"`
	Kind   string            `json:"kind,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// CreateSandboxesRequest starts Count sessions alike in one call
// (ADR-20261027090013 item 16): every field but Count is a create's, and
// Count is 1-SandboxBatchCreateMax. The batch is admitted whole or not at
// all. A Name is the sessions' as ForkSandboxRequest's is; GetOrCreate is
// refused.
type CreateSandboxesRequest struct {
	CreateSandboxRequest
	Count int `json:"count"`
}

// CreateSandboxesResponse lists the queued sessions, each with its session
// token, in creation order.
type CreateSandboxesResponse struct {
	Sandboxes []Sandbox `json:"sandboxes"`
}

// ForkSandboxResponse lists the queued forks, each with its session token.
type ForkSandboxResponse struct {
	Forks []Sandbox `json:"forks"`
}

// Sandbox is one session. Token is a fresh session token for the data plane,
// returned on create and on every read of a live session; it is never
// stored, and the session's end revokes it.
type Sandbox struct {
	ID string `json:"id"`
	// Name is the session's name, if it has one.
	Name string `json:"name,omitempty"`
	// Reused is set when a get_or_create answered with a session that was
	// already open.
	Reused       bool           `json:"reused,omitempty"`
	State        string         `json:"state"`
	Kind         string         `json:"kind"`
	Preset       string         `json:"preset"`
	RAMMB        int            `json:"ram_mb"`
	Network      SandboxNetwork `json:"network"`
	Tenant       string         `json:"tenant,omitempty"`
	IdleTimeoutS int            `json:"idle_timeout_s"`
	ExpiresAt    time.Time      `json:"expires_at"`
	// PausedRetentionS is a persistent session's own paused retention;
	// absent, its plan's applies. A paused session's expires_at is when it
	// is deleted.
	PausedRetentionS int64             `json:"paused_retention_s,omitempty"`
	Labels           map[string]string `json:"labels"`
	Outcome          *SandboxOutcome   `json:"outcome,omitempty"`
	// EndedInError is whether the session broke, once it has ended
	// (ADR-20261223210000 §2): false for a close, an expiry or a limit,
	// whatever the outcome code; absent until it ends.
	EndedInError     *bool      `json:"ended_in_error,omitempty"`
	CloseRequestedAt *time.Time `json:"close_requested_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	ClosedAt         *time.Time `json:"closed_at,omitempty"`
	Token            string     `json:"token,omitempty"`
	TokenExpiresAt   *time.Time `json:"token_expires_at,omitempty"`
	// Identity is the OIDC identity the session can mint tokens for.
	Identity string `json:"identity,omitempty"`
	// SnapshotID is the persisted workspace the session started from.
	SnapshotID string `json:"snapshot_id,omitempty"`
	// Image is the normalized seller image the session boots, if any.
	Image string `json:"image,omitempty"`
	// Template is the sandbox template the session boots, if any.
	Template string `json:"template,omitempty"`
	// Browser is a session created with the sandbox browser running.
	Browser bool `json:"browser,omitempty"`
	// Resolution is a desktop session's screen, WIDTHxHEIGHT
	// (ADR-20261124075005 §1).
	Resolution string `json:"resolution,omitempty"`
	// Persistent sessions (ADR-20261122132055): the shape and volume, the
	// pending pause or resume, when the session paused, where its capture
	// is kept (node, then remote once uploaded), whether its last resume
	// cold-booted, and the session it was forked from.
	VCPU              int        `json:"vcpu,omitempty"`
	VolumeGB          int        `json:"volume_gb,omitempty"`
	PauseRequestedAt  *time.Time `json:"pause_requested_at,omitempty"`
	ResumeRequestedAt *time.Time `json:"resume_requested_at,omitempty"`
	PausedAt          *time.Time `json:"paused_at,omitempty"`
	Durability        string     `json:"durability,omitempty"`
	// PauseMode is what a paused session kept: "full" or "filesystem"
	// (ADR-20261224185300). A filesystem pause whose guest could not sync
	// keeps the memory too and says full.
	PauseMode   string `json:"pause_mode,omitempty"`
	ResumedCold bool   `json:"resumed_cold,omitempty"`
	ForkedFrom  string `json:"forked_from,omitempty"`
	// CheckpointID is the checkpoint the session started from
	// (ADR-20261209094558 §1.4).
	CheckpointID string `json:"checkpoint_id,omitempty"`
	// Volumes are the named volumes the session attached at create
	// (ADR-20261209094558 §2.3), on GET /v1/sandboxes/{id} only.
	Volumes []SandboxVolumeAttachment `json:"volumes,omitempty"`
	// CreatedByKeyID is the API key that created the session; absent for a
	// sign-in (ADR-20261209153953 §1).
	CreatedByKeyID string `json:"created_by_key_id,omitempty"`
	// StoredBytes is what the session keeps stored: its pause capture and
	// its workspace volume's newest backup (ADR-20261122132055 §8).
	StoredBytes int64 `json:"stored_bytes,omitempty"`
	// Locale, Timezone and Geolocation are what the session was admitted
	// with, a proxy country's defaults included (ADR-20261204171327 §1).
	Locale      string              `json:"locale,omitempty"`
	Timezone    string              `json:"timezone,omitempty"`
	Geolocation *SandboxGeolocation `json:"geolocation,omitempty"`
	// Device, Viewport and UserAgent are the device the browser session
	// renders as, a preset already resolved (ADR-20261205144118 §1).
	Device    string           `json:"device,omitempty"`
	Viewport  *SandboxViewport `json:"viewport,omitempty"`
	UserAgent string           `json:"user_agent,omitempty"`
	// CaptureBodies says the browser session keeps bodies in its network
	// capture (ADR-20261206083500 §3).
	CaptureBodies bool `json:"capture_bodies,omitempty"`
	// AllowPaymentFrames says the browser session's agents may type into
	// payment providers' frames (ADR-20261128180713 §4).
	AllowPaymentFrames bool `json:"allow_payment_frames,omitempty"`
	// SignedRequests says the browser session signs its requests
	// (ADR-20261226130000).
	SignedRequests bool `json:"signed_requests,omitempty"`
	// Dialogs is the browser session's dialog policy (ADR-20261206152828
	// §2); "" is auto.
	Dialogs string `json:"dialogs,omitempty"`
	// RequestRules and BlockResourceTypes are the browser session's stored
	// request rules (ADR-20261214102716 §3), live updates included.
	RequestRules       []SandboxBrowserRequestRule `json:"request_rules,omitempty"`
	BlockResourceTypes []string                    `json:"block_resource_types,omitempty"`
	// Credentials are the session's brokered credentials, never their
	// values (ADR-20261208174206 §1).
	Credentials []SandboxCredentialView `json:"credentials,omitempty"`
	// Docker says the session runs a Docker Engine (ADR-20261207161113 §1).
	Docker bool `json:"docker,omitempty"`
	// Private is what the session may reach privately (ADR-20261223130000
	// §1). Lists leave it out.
	Private *SandboxPrivate `json:"private,omitempty"`
	// MCP is what the session may call at its URL, for a session created
	// with mcp (ADR-20261231093237). Lists leave it out.
	MCP *SandboxMCP `json:"mcp,omitempty"`
	// Briefing says the session's coding agent is told about its sandbox, and
	// SelfService is what the session may do to itself (ADR-20270101160500).
	// Lists leave them out.
	Briefing    bool     `json:"briefing,omitempty"`
	SelfService []string `json:"self_service,omitempty"`
	// Record says the browser session is recorded (ADR-20261201081510 §2),
	// and MaxActions is its own action cap (ADR-20261203195815 §4), absent
	// for the plan's.
	Record     bool `json:"record,omitempty"`
	MaxActions int  `json:"max_actions,omitempty"`
}

// SandboxSnapshot is a persisted workspace (ADR-20261027090013 step 7): a
// tar.gz of a session's workspace in Gregale's artifact store, kept until
// ExpiresAt (SandboxSnapshotRetentionDays) and counted against
// SandboxSnapshotBytesPerAccount. A session created with its ID starts with
// the archive unpacked into /workspace.
type SandboxSnapshot struct {
	ID        string     `json:"id"`
	SandboxID string     `json:"sandbox_id,omitempty"`
	State     string     `json:"state"`
	Bytes     int64      `json:"bytes,omitempty"`
	SHA256    string     `json:"sha256,omitempty"`
	ExpiresAt time.Time  `json:"expires_at"`
	CreatedAt time.Time  `json:"created_at"`
	ReadyAt   *time.Time `json:"ready_at,omitempty"`
}

// SandboxSnapshotList is a page of persisted workspaces, newest first.
type SandboxSnapshotList struct {
	Items      []SandboxSnapshot `json:"items"`
	NextBefore string            `json:"next_before,omitempty"`
}

// PersistSandboxWorkspaceRequest is the body of workspace:persist. Path is
// the directory to archive, relative to /workspace; empty is all of it.
type PersistSandboxWorkspaceRequest struct {
	Path string `json:"path,omitempty"`
}

// PersistSandboxWorkspaceResponse answers workspace:persist.
type PersistSandboxWorkspaceResponse struct {
	SnapshotID string `json:"snapshot_id"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	Entries    int64  `json:"entries"`
	// EntriesUnknown marks receipts recovered from snapshot metadata.
	EntriesUnknown bool      `json:"entries_unknown,omitempty"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// HydrateSandboxWorkspaceResponse answers workspace:hydrate: the unpacked
// bytes and entries.
type HydrateSandboxWorkspaceResponse struct {
	Bytes   int64 `json:"bytes"`
	Entries int64 `json:"entries"`
}

// SandboxManifestRequest is POST /v1/sandboxes/{id}/files:manifest
// (ADR-20261218140941): the directory to list, empty for the workspace, and
// .gitignore-style patterns relative to it naming what to skip.
type SandboxManifestRequest struct {
	Path   string   `json:"path,omitempty"`
	Ignore []string `json:"ignore,omitempty"`
	// Dirs also lists the directories that hold nothing synced (amendment
	// 12), as lines of type "dir": size 1 marks one that holds only what the
	// patterns skip. A session too old to list them leaves End.Dirs unset.
	Dirs bool `json:"dirs,omitempty"`
}

// SandboxManifestLine is one line of a files:manifest answer
// (application/x-ndjson): an entry, or the last line, End.
type SandboxManifestLine struct {
	Path string `json:"path,omitempty"`
	Type string `json:"type,omitempty"`
	Mode uint32 `json:"mode,omitempty"`
	Size int64  `json:"size,omitempty"`
	Hash string `json:"hash,omitempty"`
	// End closes a complete manifest; an answer without it was cut short.
	End *SandboxManifestEnd `json:"end,omitempty"`
}

// SandboxManifestEnd counts a manifest's entries and their bytes.
type SandboxManifestEnd struct {
	Entries int   `json:"entries"`
	Bytes   int64 `json:"bytes"`
	// Dirs says directories are listed, and that files:sync takes "mkdir"
	// and "rmdir" ops.
	Dirs bool `json:"dirs,omitempty"`
}

// SandboxSyncResult answers POST /v1/sandboxes/{id}/files:sync.
type SandboxSyncResult struct {
	Applied bool  `json:"applied"`
	Written int   `json:"written"`
	Deleted int   `json:"deleted"`
	Bytes   int64 `json:"bytes"`
}

// SandboxSyncConflict is one path a workspace sync refused: what the push
// sent (local), what the sandbox holds (remote) and what the push expected
// there (base), each a version such as "f:<sha256>" or "-" for absent.
type SandboxSyncConflict struct {
	Path   string `json:"path"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	Base   string `json:"base"`
}

// SandboxOutcome says how a session ended, Code one of SandboxEndReasons. On a paused session it says why
// its last resume did not start (code docker_unavailable: Docker did not
// start, ADR-20261207161113 §1; private_unavailable: private access did not,
// ADR-20261223130000 §2); it clears when the session resumes.
type SandboxOutcome struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// SandboxList is one page of sessions, newest first. A list filtered by a
// label selector may return fewer items than its limit; NextBefore still
// continues it.
type SandboxList struct {
	Items      []Sandbox `json:"items"`
	NextBefore string    `json:"next_before,omitempty"`
}

// ErrSandboxRegistryCredentialNotFound refuses a Docker session's registry
// its project stores no credential for (ADR-20261207161113 §12).
func ErrSandboxRegistryCredentialNotFound(registry string) *Problem {
	return NewProblem(http.StatusBadRequest, CodeRegistryCredentialNotFound, "Registry credential not found",
		fmt.Sprintf("the project stores no credential for registry %s; add one with gregale registry set --project <slug> --registry https://%s", registry, registry)).
		WithDocs(SandboxCredentialsDocsURL)
}

// ErrSandboxUnsupported refuses a request field sessions do not offer yet.
func ErrSandboxUnsupported(field, detail string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeSandboxUnsupported, "Not supported for sandbox sessions",
		fmt.Sprintf("%s: %s", field, detail)).WithDocs(docsBase + "/plans")
}

// IsSandboxDataPath reports a sandbox session's data-plane path
// (ADR-20261027090013 §3): its commands, files, terminal input, environment
// (step 13), code interpreter (step 14) and workspace archives. Those calls run in the session's VM, so the compute gateway serves
// them; the session itself and its ports are apid's.
func IsSandboxDataPath(p string) bool {
	rest, ok := strings.CutPrefix(p, "/v1/sandboxes/")
	if !ok {
		return false
	}
	id, tail, found := strings.Cut(rest, "/")
	if !found || id == "" {
		return false
	}
	resource, _, _ := strings.Cut(tail, "/")
	resource, _, _ = strings.Cut(resource, ":")
	switch resource {
	case "exec", "services", "stack", "events", "files", "stdin", "env", "code", "workspace", "tcp", "stats":
		return true
	}
	return false
}

// SandboxTCPSubprotocol is the WebSocket subprotocol of a session's TCP
// tunnel, GET /v1/sandboxes/{id}/tcp/{port} on the data plane
// (ADR-20261027090013 item 17), authorized by the session token. Each
// binary message carries bytes of the TCP stream, in order, each way. An
// empty binary message from the client half-closes its side (the guest port
// reads EOF); the server closes the WebSocket once the guest port closes,
// with SandboxTCPClosePortClosed when nothing listens there.
const SandboxTCPSubprotocol = "gregale.sandbox-tcp.v1"

// SandboxTCPClosePortClosed is the WebSocket close code of a tunnel to a
// guest port nothing listens on.
const SandboxTCPClosePortClosed = 4404

// File links (ADR-20261027090013 amendment "file links"): a short-lived
// signed URL that reads or writes one workspace path without the session
// token, for a browser, a CI job or an end user.

// SandboxFileLinkTokenParam is the query parameter a file link carries its
// token in.
const SandboxFileLinkTokenParam = "gregale_file_token"

// A file link's direction.
const (
	SandboxFileLinkRead  = "read"
	SandboxFileLinkWrite = "write"
)

// CreateSandboxFileLinkRequest asks for a link to one workspace path. Op is
// read (the default) or write; ExpiresInSec defaults to
// SandboxFileLinkDefaultSec and is at most SandboxFileLinkMaxSec.
type CreateSandboxFileLinkRequest struct {
	Path         string `json:"path"`
	Op           string `json:"op,omitempty"`
	ExpiresInSec int    `json:"expires_in_s,omitempty"`
}

// SandboxFileLink is a file link. URL is relative to the API's origin: GET
// it for a read link; PUT the bytes, or POST them raw or as a
// multipart/form-data file, for a write link.
type SandboxFileLink struct {
	Path      string    `json:"path"`
	Op        string    `json:"op"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Exposed ports and previews (ADR-20261027090013 §11).

// Port visibilities. A private port answers only requests carrying its
// preview token; a public one (SandboxPublicPreview) answers anyone.
const (
	SandboxPortPrivate = "private"
	SandboxPortPublic  = "public"
)

// ExposeSandboxPortRequest exposes a guest port at its preview URL, or
// changes an exposed port's visibility. TCP also gives the port a public TCP
// port on the edge, within SandboxTCPPublicPortsMax (ADR-20261027090013
// item 17). Left out, a TCP port the port holds is kept; false gives it up.
// tcp: true is taken only by the ports route, not at create. AllowedIPs
// limits who reaches the port, over its preview and its TCP port, to these
// addresses and CIDR ranges (ADR-20261224140700); a private port still needs
// its token. Left out, the port keeps the list it has; empty clears it.
type ExposeSandboxPortRequest struct {
	Port       int       `json:"port"`
	Visibility string    `json:"visibility,omitempty"`
	TCP        *bool     `json:"tcp,omitempty"`
	AllowedIPs *[]string `json:"allowed_ips,omitempty"`
	// Hostname also serves the port at a name you choose, one label under one
	// of the account's verified preview domains, such as
	// demo.preview.example.com (ADR-20261225220552 §6). Left out, the port
	// keeps its name; "" releases it. The ports route takes it, create does not.
	Hostname *string `json:"hostname,omitempty"`
}

// WantsTCP reports whether the request asks for a public TCP port.
func (r ExposeSandboxPortRequest) WantsTCP() bool { return r.TCP != nil && *r.TCP }

// SandboxPort is one exposed port. URL is its preview URL. A port's view
// right after exposing it, or when read alone, carries a preview token for
// a private port: send it as a bearer token, or open the URL with
// ?gregale_preview_token=<token> once in a browser.
type SandboxPort struct {
	Port                  int        `json:"port"`
	Visibility            string     `json:"visibility"`
	URL                   string     `json:"url"`
	CreatedAt             time.Time  `json:"created_at"`
	PreviewToken          string     `json:"preview_token,omitempty"`
	PreviewTokenExpiresAt *time.Time `json:"preview_token_expires_at,omitempty"`
	// TCPPublicPort and TCPAddress (host:port) are the port's public TCP
	// port, when it has one: open to anyone, without a preview token. A
	// paused session refuses its connections until it resumes.
	TCPPublicPort int    `json:"tcp_public_port,omitempty"`
	TCPAddress    string `json:"tcp_address,omitempty"`
	// AllowedIPs are the only client addresses the port answers; empty is
	// no restriction.
	AllowedIPs []string `json:"allowed_ips,omitempty"`
	// Hostname is the port's chosen name on one of the account's preview
	// domains.
	Hostname string `json:"hostname,omitempty"`
	// CustomURLs are the port's addresses on the account's own preview
	// domains, besides URL; the chosen name comes first.
	CustomURLs []string `json:"custom_urls,omitempty"`
}

// CreateSandboxPreviewTokenRequest mints a private port's preview token for
// one of the account's own users (ADR-20261223210000 §1). UserData is a JSON
// object of at most SandboxPreviewUserDataMaxBytes; the port's app reads it
// from the Gregale-Preview-User-Data header, which only the gateway sets.
// TTLSeconds is at most SandboxPreviewTokenTTLSec, its default.
type CreateSandboxPreviewTokenRequest struct {
	UserData   json.RawMessage `json:"user_data,omitempty"`
	TTLSeconds int             `json:"ttl_seconds,omitempty"`
}

// SandboxPreviewToken is a minted preview token. OpenURL is the port's
// preview URL carrying the token, to open once in a browser.
type SandboxPreviewToken struct {
	Port      int       `json:"port"`
	URL       string    `json:"url"`
	Token     string    `json:"token"`
	OpenURL   string    `json:"open_url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SandboxPortList is a session's exposed ports, by port.
type SandboxPortList struct {
	Items []SandboxPort `json:"items"`
}

// SandboxPreviewTokenParam is the query parameter a browser opens a private
// preview with once; the gateway swaps it for a host-only cookie.
const SandboxPreviewTokenParam = "gregale_preview_token"

// SandboxPreviewHost is a port's preview host: <port>-<sandbox id>.<domain>.
func SandboxPreviewHost(port int, sandboxID, domain string) string {
	return strconv.Itoa(port) + "-" + sandboxID + "." + domain
}

// ParseSandboxPreviewHost reads a preview host under domain. It accepts
// only the form SandboxPreviewHost writes, in lower case, without a port.
func ParseSandboxPreviewHost(host, domain string) (port int, sandboxID string, ok bool) {
	if domain == "" {
		return 0, "", false
	}
	label, found := strings.CutSuffix(host, "."+domain)
	if !found || strings.Contains(label, ".") {
		return 0, "", false
	}
	p, id, found := strings.Cut(label, "-")
	if !found || len(p) == 0 || len(p) > 5 || p[0] == '0' || len(id) != 36 {
		return 0, "", false
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return 0, "", false
	}
	for i, c := range id {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return 0, "", false
			}
		case (c < '0' || c > '9') && (c < 'a' || c > 'f'):
			return 0, "", false
		}
	}
	return n, id, true
}

// NormalizeSandboxPreviewDomain checks a preview domain (apid writes
// preview URLs with it, gatewayd-internal serves them) and returns it in
// lower case without a trailing dot. "" stays "" (previews off).
func NormalizeSandboxPreviewDomain(raw string) (string, error) {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(raw)), ".")
	if d == "" {
		return "", nil
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 || len(d) > 200 {
		return "", fmt.Errorf("sandbox preview domain %q: want a DNS name with at least two labels", raw)
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", fmt.Errorf("sandbox preview domain %q: invalid label %q", raw, l)
		}
		for _, c := range l {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", fmt.Errorf("sandbox preview domain %q: invalid label %q", raw, l)
			}
		}
	}
	return d, nil
}

// ErrSandboxPublicPreviewGated refuses a public port on a plan without
// SandboxPublicPreview.
func ErrSandboxPublicPreviewGated(p Plan) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanFeatureGated, "Plan doesn't include public previews",
		fmt.Sprintf("the %s plan exposes sandbox ports privately only, behind a preview token; upgrade to Pro or higher for public previews.", p)).
		WithDocs(docsBase + "/plans")
}

// ErrSandboxLiveGated answers a live view on a plan without one
// (SandboxLiveViewersMax).
func ErrSandboxLiveGated(p Plan) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanFeatureGated, "Plan doesn't include the browser live view",
		fmt.Sprintf("the %s plan has no browser live view; upgrade to Hobby or higher to watch and take over browser sessions.", p)).
		WithDocs(docsBase + "/plans")
}

// ErrSandboxPreviewsOff answers port routes on an installation without a
// preview domain.
func ErrSandboxPreviewsOff() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxPreviewsOff, "Sandbox previews are off",
		"this installation has no sandbox preview domain, so ports cannot be exposed")
}

// SandboxActionResult is one gregale_browser action, as GET
// /v1/sandboxes/{id}/actions/{seq} returns it (ADR-20261117065818 §2): its
// kind and arguments, its state and, once it ended, the page snapshot as
// result or why it failed as output.
type SandboxActionResult struct {
	SandboxID string `json:"sandbox_id"`
	Seq       int    `json:"seq"`
	Kind      string `json:"kind"`
	URL       string `json:"url,omitempty"`
	Ref       int    `json:"ref,omitempty"`
	Key       string `json:"key,omitempty"`
	Direction string `json:"direction,omitempty"`
	// Values, WaitFor, WaitMS, Paths and Tab are the fields of
	// ADR-20261128180713 §3's kinds. Typed text is never shown.
	Values  []string `json:"values,omitempty"`
	WaitFor string   `json:"wait_for,omitempty"`
	WaitMS  int64    `json:"wait_ms,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Tab     int      `json:"tab,omitempty"`
	// Tool is an mcp action's Playwright MCP tool; its arguments are not
	// shown, as typed text is not.
	Tool     string          `json:"tool,omitempty"`
	State    string          `json:"state"`
	ExitCode *int            `json:"exit_code,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	// Output is the command's standard output. For an action that failed
	// (exit_code not 0) it is why: the reason it could not run or timed out
	// (exit_code -1), or, when the command printed nothing on standard
	// output, the error it printed on standard error (ADR-20261124075005
	// amendment 24).
	Output string `json:"output,omitempty"`
	// ScreenshotURL serves the action's kept screenshot.
	ScreenshotURL string `json:"screenshot_url,omitempty"`
	// PDFURL serves a pdf action's kept PDF (ADR-20261208072512 §3).
	PDFURL string `json:"pdf_url,omitempty"`
	// Button and the form fields are a browser action's
	// (ADR-20261211201414): its selector, click's button and count, drag's
	// target and check's state.
	Button string `json:"button,omitempty"`
	SandboxBrowserForm
}

// SandboxActionRequest is POST /v1/sandboxes/{id}/actions
// (ADR-20261128180713 §3): one browser action on a browser session, with
// the fields its kind takes.
type SandboxActionRequest struct {
	Kind       string   `json:"kind"`
	URL        string   `json:"url,omitempty"`
	Ref        int      `json:"ref,omitempty"`
	Text       *string  `json:"text,omitempty"`
	Submit     bool     `json:"submit,omitempty"`
	Key        string   `json:"key,omitempty"`
	Direction  string   `json:"direction,omitempty"`
	Values     []string `json:"values,omitempty"`
	WaitFor    string   `json:"wait_for,omitempty"`
	WaitMS     int64    `json:"wait_ms,omitempty"`
	Paths      []string `json:"paths,omitempty"`
	Tab        int      `json:"tab,omitempty"`
	MaxChars   int      `json:"max_chars,omitempty"`
	Screenshot bool     `json:"screenshot,omitempty"`
	// FullPage makes the screenshot the whole page, not the viewport
	// (ADR-20261208072512 §1).
	FullPage bool `json:"full_page,omitempty"`
	// Tool and Arguments are an mcp action's Playwright MCP call
	// (ADR-20261202083459 §4): one of SandboxBrowserMCPTools and its JSON
	// object of arguments.
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	// The capture read kinds' fields (ADR-20261206083500 §4): network's
	// limit, after, url_contains and errors_only, console's limit, after
	// and level, network_body's entry, and har's path.
	SandboxBrowserCapture
	// Dialog answers the tab's open JavaScript dialog, or the first one the
	// action opens (ADR-20261206152828 §3).
	Dialog *SandboxBrowserDialogAnswer `json:"dialog,omitempty"`
	// StorageState is a storage_state_import's or storage_state_export's
	// workspace file (ADR-20261206194509 §2).
	StorageState *SandboxBrowserStorageState `json:"storage_state,omitempty"`
	// PDF is a pdf action's file and print options (ADR-20261208072512 §2).
	PDF *SandboxBrowserPDF `json:"pdf,omitempty"`
	// Reason is a desktop_request_help action's reason, one of
	// SandboxDesktopHelpReasons, or a browser's request_help's, one of
	// SandboxBrowserHelpReasons, and Name a desktop_type_secret or
	// type_secret action's typed credential (ADR-20261124075005 amendment
	// 27, ADR-20261202083459 amendment 2). The desktop_ kinds are
	// the only actions the API takes on a desktop session.
	Reason string `json:"reason,omitempty"`
	Name   string `json:"name,omitempty"`
	// Extract is an extract action's integration, model, schema,
	// instruction and selector (ADR-20261210083758 §1).
	Extract *SandboxBrowserExtract `json:"extract,omitempty"`
	// Button is a click's mouse button (ADR-20261211201414 §2): left (the
	// default), middle or right.
	Button string `json:"button,omitempty"`
	// The form and page action fields (ADR-20261211201414): a CSS selector
	// beside ref, click's click count, drag's target and check's state.
	SandboxBrowserForm
}

// SandboxBrowserProfileRef names a browser profile and how a session holds
// it: read_write (one live session at a time) or read_only.
type SandboxBrowserProfileRef struct {
	Name string `json:"name"`
	Mode string `json:"mode,omitempty"`
	// Org is the slug of the organization that owns the profile
	// (ADR-20261203195815 §2); empty is the caller's own.
	Org string `json:"org,omitempty"`
}

// Browser profile modes.
const (
	SandboxBrowserProfileReadWrite = "read_write"
	SandboxBrowserProfileReadOnly  = "read_only"
)

// SandboxBrowserProfile is one saved browser profile. InUseBy is the live
// session writing it.
type SandboxBrowserProfile struct {
	Name       string    `json:"name"`
	Bytes      int64     `json:"bytes"`
	Generation int       `json:"generation"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	InUseBy    string    `json:"in_use_by,omitempty"`
	// ExpiresAt is when the profile is deleted if no session uses it before
	// then; absent while a live session holds it. Its owner is emailed
	// SandboxBrowserProfileExpiryNoticeDays ahead.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// CreateBrowserProfileRequest creates an organization's empty browser
// profile (ADR-20261203195815 §3).
type CreateBrowserProfileRequest struct {
	Name string `json:"name"`
}

// SandboxBrowserProfileList is an account's browser profiles, by name.
type SandboxBrowserProfileList struct {
	Items []SandboxBrowserProfile `json:"items"`
}

// SandboxDesktopProfileList is an account's desktop profiles, by name
// (ADR-20261124075005 amendment 10); each item has a browser profile's
// fields.
type SandboxDesktopProfileList struct {
	Items []SandboxBrowserProfile `json:"items"`
}

// SandboxBrowserRecording is a browser session's recording: state is
// recording while the session runs and finished once it ended; truncated
// says it reached its size and kept only its timeline after that.
// ExpiresAt is set once it finished.
type SandboxBrowserRecording struct {
	SandboxID  string                           `json:"sandbox_id"`
	State      string                           `json:"state"`
	Truncated  bool                             `json:"truncated"`
	Bytes      int64                            `json:"bytes"`
	Frames     int                              `json:"frames"`
	DurationMS int64                            `json:"duration_ms"`
	StartedAt  time.Time                        `json:"started_at"`
	EndedAt    *time.Time                       `json:"ended_at,omitempty"`
	ExpiresAt  *time.Time                       `json:"expires_at,omitempty"`
	PlayerURL  string                           `json:"player_url"`
	Segments   []SandboxBrowserRecordingSegment `json:"segments,omitempty"`
}

// SandboxBrowserRecordingSegment is one stored segment of a recording: the
// milliseconds it covers since the recording started. URL serves it as a
// tar.gz of its JPEG frames (named by millisecond) and events.jsonl.
type SandboxBrowserRecordingSegment struct {
	N       int    `json:"n"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Frames  int    `json:"frames"`
	Bytes   int64  `json:"bytes"`
	URL     string `json:"url"`
}

// SandboxBrowserRecordingList is an account's recordings, newest first;
// Next pages back to older ones.
type SandboxBrowserRecordingList struct {
	Items []SandboxBrowserRecording `json:"items"`
	Next  string                    `json:"next,omitempty"`
}

// SandboxBrowserRecordingEvent is one timeline event: T is milliseconds
// since the recording started, Type what happened (started, navigate,
// tabs, action, action_end, paused, resumed, truncated), Fields its own
// fields, and Action the browser action an action or action_end event is.
type SandboxBrowserRecordingEvent struct {
	T      int64                               `json:"t"`
	Type   string                              `json:"type"`
	Fields map[string]any                      `json:"fields,omitempty"`
	Action *SandboxBrowserRecordingEventAction `json:"action,omitempty"`
}

// SandboxBrowserRecordingEventAction is the browser action an event is.
type SandboxBrowserRecordingEventAction struct {
	Seq       int    `json:"seq"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	ResultURL string `json:"result_url"`
}

// SandboxBrowserRecordingTimeline is a recording's events in order.
type SandboxBrowserRecordingTimeline struct {
	Events []SandboxBrowserRecordingEvent `json:"events"`
}

// SaveSandboxBrowserProfileResponse answers browser-profile:save: the
// saved profile's archive, which is now the profile's current one.
type SaveSandboxBrowserProfileResponse struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// SandboxLiveRequest opens a browser session's live view
// (ADR-20261128180713 §1): control lets the person take over the browser;
// without it they only watch. AllowedIPs limits the addresses that may open
// the session's live view links, as on an exposed port
// (ADR-20261224140700).
type SandboxLiveRequest struct {
	Control    bool      `json:"control,omitempty"`
	AllowedIPs *[]string `json:"allowed_ips,omitempty"`
}

// SandboxLive is a live view link: URL opens it in a browser once, with
// its preview token, until ExpiresAt. Mode is view or control.
type SandboxLive struct {
	URL       string    `json:"url"`
	Mode      string    `json:"mode"`
	ExpiresAt time.Time `json:"expires_at"`
}

// SandboxActionAccepted answers POST /v1/sandboxes/{id}/actions: the
// action's seq, its state and where to read its end.
type SandboxActionAccepted struct {
	SandboxID string `json:"sandbox_id"`
	Seq       int    `json:"seq"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	ResultURL string `json:"result_url"`
	// Existing is set when the Idempotency-Key already recorded it.
	Existing bool `json:"existing,omitempty"`
}

// SandboxActionSummary is one action of GET /v1/sandboxes/{id}/actions.
type SandboxActionSummary struct {
	Seq           int        `json:"seq"`
	Kind          string     `json:"kind"`
	URL           string     `json:"url,omitempty"`
	Ref           int        `json:"ref,omitempty"`
	Tab           int        `json:"tab,omitempty"`
	Tool          string     `json:"tool,omitempty"`
	State         string     `json:"state"`
	ExitCode      *int       `json:"exit_code,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	HasScreenshot bool       `json:"has_screenshot,omitempty"`
	// HasPDF: a pdf action kept its PDF (ADR-20261208072512 §3).
	HasPDF bool `json:"has_pdf,omitempty"`
}

// SandboxActionList is GET /v1/sandboxes/{id}/actions: newest first;
// NextBefore pages on.
type SandboxActionList struct {
	Actions    []SandboxActionSummary `json:"actions"`
	NextBefore int                    `json:"next_before,omitempty"`
}

// CodeSandboxNotBrowser: a browser action on a session created without
// browser: true. CodeSandboxAgentBrowser: an HTTP API action on a session
// gregale_browser opened, which belongs to its agent thread
// (ADR-20261128180713 §3).
const (
	CodeSandboxNotBrowser   = "sandbox_not_browser"
	CodeSandboxAgentBrowser = "sandbox_agent_browser"
	// CodeBrowserProfileInUse: another live session writes the profile, or
	// a delete found it held. CodeBrowserProfileNotFound: no such profile.
	// CodeBrowserProfileUnavailable: the session's node could not load or
	// save the profile.
	CodeBrowserProfileInUse       = "browser_profile_in_use"
	CodeBrowserProfileNotFound    = "browser_profile_not_found"
	CodeBrowserProfileUnavailable = "browser_profile_unavailable"
	// ADR-20261203195815 §1: an organization's profiles need it to own its
	// resources, and a create takes a free name.
	CodeBrowserProfileOwnershipRequired = "browser_profile_ownership_required"
	CodeBrowserProfileExists            = "browser_profile_exists"
	// The desktop profile codes, as the browser ones (ADR-20261124075005
	// amendment 10).
	CodeDesktopProfileInUse       = "desktop_profile_in_use"
	CodeDesktopProfileNotFound    = "desktop_profile_not_found"
	CodeDesktopProfileUnavailable = "desktop_profile_unavailable"
	CodeBrowserRecordingNotFound  = "browser_recording_not_found"
	// CodeSandboxEgressProxyNotFound: no proxy of that name.
	// CodeSandboxEgressProxyExists: a proxy of that name is registered.
	// CodeSandboxEgressProxyInUse: a session not yet ended uses the proxy.
	CodeSandboxEgressProxyNotFound = "sandbox_egress_proxy_not_found"
	CodeSandboxEgressProxyExists   = "sandbox_egress_proxy_exists"
	CodeSandboxEgressProxyInUse    = "sandbox_egress_proxy_in_use"
	// CodeSandboxNetworkPolicyNotFound: no named network policy of that name.
	// CodeSandboxNetworkPolicyInUse: a session not yet ended uses the policy.
	CodeSandboxNetworkPolicyNotFound = "sandbox_network_policy_not_found"
	CodeSandboxNetworkPolicyInUse    = "sandbox_network_policy_in_use"
	// CodeSandboxTelemetryNotFound: no telemetry destination of that name.
	// CodeSandboxTelemetryExists: one of that name exists.
	CodeSandboxTelemetryNotFound = "sandbox_telemetry_not_found"
	CodeSandboxTelemetryExists   = "sandbox_telemetry_exists"
)

// SandboxTaskResult is GET /v1/sandboxes/{id}/task (ADR-20261116182615 §3):
// a task session's arguments and, once it ended, its result. Result is the
// command's JSON output when it exited 0; Output is its output otherwise.
type SandboxTaskResult struct {
	SandboxID string          `json:"sandbox_id"`
	Kind      string          `json:"kind"`
	URL       string          `json:"url,omitempty"`
	State     string          `json:"state"`
	ExitCode  *int            `json:"exit_code,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Output    string          `json:"output,omitempty"`
	Outcome   *SandboxOutcome `json:"outcome,omitempty"`
}

// SandboxRunningBillingMode is apid's sandbox_running_billing_mode runtime
// setting (ADR-20261214155209 amendment 1): what metering a running session's
// use does. Off only records how far it has metered; shadow records what
// would have been billed; live bills it through usage_minutes.
type SandboxRunningBillingMode string

// Sandbox running billing modes.
const (
	SandboxRunningBillingOff    SandboxRunningBillingMode = "off"
	SandboxRunningBillingShadow SandboxRunningBillingMode = "shadow"
	SandboxRunningBillingLive   SandboxRunningBillingMode = "live"
)

// Valid reports whether m is one of the modes.
func (m SandboxRunningBillingMode) Valid() bool {
	switch m {
	case SandboxRunningBillingOff, SandboxRunningBillingShadow, SandboxRunningBillingLive:
		return true
	}
	return false
}
