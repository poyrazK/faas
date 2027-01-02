package agents

// Sandbox sessions (ADR-20261027090013): the intents apid writes. A session
// is admitted under the account's agent lock, so its queued count and its
// runs' agree; agentd claims it and owns every transition after queued
// (ADR-20261027090014).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// Sandbox session states (ADR-20261027090013 §1).
const (
	SandboxQueued   = "queued"
	SandboxStarting = "starting"
	SandboxReady    = "ready"
	SandboxFrozen   = "frozen"
	// SandboxPausing, SandboxPaused and SandboxResuming are a persistent
	// session's (ADR-20261122132055 §1): a paused session has no VM and
	// keeps a memory capture and its workspace volume.
	SandboxPausing  = "pausing"
	SandboxPaused   = "paused"
	SandboxResuming = "resuming"
	SandboxClosed   = "closed"
	SandboxExpired  = "expired"
	SandboxFailed   = "failed"
)

// Session kinds (ADR-20261027090014 §5).
const (
	SandboxEphemeral  = "ephemeral"
	SandboxPersistent = "persistent"
)

// SandboxTerminal reports a state no session leaves.
func SandboxTerminal(state string) bool {
	return state == SandboxClosed || state == SandboxExpired || state == SandboxFailed
}

// Sandbox is one session.
type Sandbox struct {
	ID string
	// Name is the session's name, "" without one (ADR-20261224200000 §1).
	Name            string
	RequiresAppRead bool
	// Identity names the session's OIDC identity (ADR-20261223213000);
	// empty when it can mint no tokens.
	Identity string
	// CreatedByKeyID is the API key that created the session, empty for a
	// sign-in or an agent tool (ADR-20261209153953 §1).
	CreatedByKeyID string
	AccountID      string
	TenantID       string
	Kind           string
	Preset         string
	RAMMB          int
	NetworkMode    string
	State          string
	IdleTimeoutSec int
	// LifetimeSec is the run time the session was admitted with, counted
	// from the claim that starts it; 0 is a session whose ExpiresAt stays
	// as admitted (a row older than the column).
	LifetimeSec int
	// PausedRetentionSec is how long the session itself asks to stay paused
	// before it ends; 0 is its plan's (ADR-20261227171500).
	PausedRetentionSec int64
	ExpiresAt          time.Time
	Labels             map[string]string
	OutcomeCode        string
	OutcomeMessage     string
	CloseRequestedAt   *time.Time
	// NodeID and InstanceID place a session once agentd has booted it.
	NodeID         string
	InstanceID     string
	LastActivityAt time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	ClosedAt       *time.Time
	// WorkspaceSnapshotID is the persisted workspace the session started
	// from, if any.
	WorkspaceSnapshotID string
	// ImageRef is the seller image the session boots, normalized; empty for
	// a preset.
	ImageRef string
	// Browser is a session created with the sandbox browser running
	// (ADR-20261116182615 §1).
	Browser bool
	// DesktopResolution is a desktop session's screen, WIDTHxHEIGHT
	// (ADR-20261124075005 §2); empty for any other session.
	DesktopResolution string
	// EgressAllow and EgressDeny are the web-mode domain policy the session
	// was admitted under (ADR-20261117091026 §2); empty is none.
	EgressAllow []string
	EgressDeny  []string
	// EgressReportAllow and EgressReportDeny are rules the session only
	// reports (ADR-20261228185458 §6).
	EgressReportAllow []string
	EgressReportDeny  []string
	// NetworkPolicy names the session's named network policy, and OwnEgress
	// holds the rules it gave itself (ADR-20261230143000); EgressAllow and
	// EgressDeny are computed from both.
	NetworkPolicy string
	OwnEgress     SandboxOwnEgress
	// UploadLimitMB is the most the session may send to the internet (0: no
	// limit), UploadSentBytes what it has sent, and UploadLimitReachedAt since
	// when it is refused more (ADR-20270101090000).
	UploadLimitMB        int
	UploadSentBytes      int64
	UploadLimitReachedAt *time.Time
	// StaticEgress is "shared" or "dedicated" when the session leaves from a
	// static address (ADR-20261220090000 §1).
	StaticEgress string
	// Persistent sessions (ADR-20261122132055): the shape and volume asked
	// for (0: the defaults), the pending pause and resume requests, when the
	// session paused, where its capture is (node or remote), whether its
	// last resume cold-booted, and the session it was forked from.
	VCPU              int
	VolumeGB          int
	PauseRequestedAt  *time.Time
	ResumeRequestedAt *time.Time
	PausedAt          *time.Time
	Durability        string
	// PauseMode is what a paused session's capture holds, api.SandboxPause*,
	// or empty without one (ADR-20261224185300).
	PauseMode   string
	ResumedCold bool
	ForkedFrom  string
	// CheckpointID is the checkpoint the session started from
	// (ADR-20261209094558 §1.4).
	CheckpointID string
	// StoredBytes is what the session keeps stored: its pause capture and
	// its newest volume backup's data (ADR-20261122132055 §8).
	StoredBytes int64
	// Locale is the session's locale, timezone and location
	// (ADR-20261204171327 §1).
	Locale SessionLocale
	// Device is the device a browser session renders as
	// (ADR-20261205144118 §1).
	Device SessionDevice
	// CaptureBodies says the browser session keeps bodies in its network
	// capture (ADR-20261206083500 §3).
	CaptureBodies bool
	// PaymentFrames says the browser session's agents may type into
	// payment providers' frames (ADR-20261128180713 §4).
	PaymentFrames bool
	// SignedRequests has the browser session sign its requests
	// (ADR-20261226130000).
	SignedRequests bool
	// Dialogs is the browser session's dialog policy (ADR-20261206152828
	// §2); "" is auto.
	Dialogs string
	// RequestRules are the browser session's stored request rules, their
	// revision and the one its guest runs (ADR-20261214102716 §3).
	RequestRules                api.SandboxBrowserRequestRules
	RequestRulesRevision        int64
	RequestRulesAppliedRevision int64
	// Credentials are the session's brokered credentials as GET shows
	// them, never a value (ADR-20261208174206 §1).
	Credentials []api.SandboxCredentialView
	// Docker says the session runs a Docker Engine (ADR-20261207161113 §1).
	Docker bool
	// Private is what the session may reach privately (ADR-20261223130000
	// §1), nil for nothing. A list leaves it out.
	Private *api.SandboxPrivate
	// MCP is what the session may call through its MCP gateway (ADR-20261231093237),
	// nil for nothing. A list leaves it out.
	MCP *api.SandboxMCP
	// Record says the browser session is recorded (ADR-20261201081510 §2).
	Record bool
	// MaxActions is the session's own action cap (ADR-20261203195815 §4);
	// 0 is the plan's.
	MaxActions int
	// EgressProxy names the account egress proxy a web session leaves
	// through (ADR-20261202083459 §1); "" for none.
	EgressProxy string
}

// SandboxAdmission is a session to admit. QueuedMax is the plan's
// AgentRunQueuedPerAccount, which queued sessions share with queued runs.
type SandboxAdmission struct {
	// Name names the session among the account's open ones
	// (ADR-20261224200000 §1); "" leaves it unnamed.
	Name string
	// BrowserRunItem is the batch item a one-call browser run is for
	// (ADR-20261226110000); CreateSandboxWithRun ties it to the run.
	BrowserRunItem *BrowserRunItem
	// Identity names the OIDC identity the session may mint tokens for.
	Identity string
	// Caps bounds the creating agent connection's and keyless run's open
	// sessions (ADR-20261213183141); Caps.RunTokenID is recorded on the
	// session.
	Caps CreatorCaps
	// CreatedByKeyID is the API key creating the session; empty for a
	// sign-in (ADR-20261209153953 §1).
	CreatedByKeyID string
	// CLIApp is a personal app slug resolved to an immutable ID at admission.
	CLIApp string
	// CLIAppIssuerKeyID is the stored API key that delegated app reads.
	// An empty ID denotes an authenticated account session.
	CLIAppIssuerKeyID string
	// Private is the session's private access (ADR-20261223130000 §1). Its
	// apps follow CLIApp's rules, CLIAppIssuerKeyID included.
	Private *api.SandboxPrivate
	// MCP is the session's MCP servers (ADR-20261231093237). They follow CLIApp's
	// rules, CLIAppIssuerKeyID included.
	MCP *api.SandboxMCP
	// AppReadAllowed is the control plane's authorization for protected workspace data.
	AppReadAllowed bool
	// ReadableOrgApps are the ids of the organizations' apps in Private that the
	// caller may read, as apid checked (ADR-20261225075804 §3).
	ReadableOrgApps []string
	// TemplatePin is the template revision read by the admitting control plane.
	TemplatePin *SandboxTemplatePin
	// EgressProxyID is the customer egress proxy a web session leaves
	// through (ADR-20261202083459 §1).
	EgressProxyID string
	// StaticEgress is "shared" or "dedicated" when the session asked for a
	// static source address (ADR-20261220090000 §1); schedd then places it
	// only on the nodes holding that address.
	StaticEgress string
	// MaxActions is the session's own action cap (ADR-20261203195815 §4);
	// 0 is the plan's.
	MaxActions int
	// Locale is a browser or desktop session's locale, timezone and
	// location (ADR-20261204171327 §1), defaults already applied.
	Locale SessionLocale
	// Device is a browser session's device, a preset already resolved
	// (ADR-20261205144118 §1).
	Device SessionDevice
	// CaptureBodies keeps bodies in a browser session's network capture
	// (ADR-20261206083500 §3).
	CaptureBodies bool
	// PaymentFrames lets a browser session's agents type into payment
	// providers' frames (ADR-20261128180713 §4).
	PaymentFrames bool
	// SignedRequests has the browser session sign its requests
	// (ADR-20261226130000).
	SignedRequests bool
	// Dialogs is a browser session's dialog policy (ADR-20261206152828
	// §2); "" is auto.
	Dialogs string
	// RequestRules are a browser session's request rules from its first
	// page (ADR-20261214102716 §3); apid checked them.
	RequestRules api.SandboxBrowserRequestRules
	// CredentialsSealed, CredentialsSet and Credentials are the session's
	// brokered credentials (ADR-20261208174206 §6): sealed by apid to the
	// fleet recipient bound to the set, and the display fields.
	CredentialsSealed []byte
	CredentialsSet    string
	Credentials       []api.SandboxCredentialView
	// Docker starts a Docker Engine in the session (ADR-20261207161113 §1).
	Docker         bool
	AccountID      string
	TenantID       string
	Kind           string
	Preset         string
	RAMMB          int
	NetworkMode    string
	IdleTimeoutSec int
	ExpiresAt      time.Time
	// LifetimeSec, when set, is the run time ExpiresAt was computed from:
	// agentd counts it again from the claim that starts the session.
	LifetimeSec int
	// PausedRetentionSec is a persistent session's own paused retention; 0
	// is its plan's.
	PausedRetentionSec int64
	Labels             map[string]string
	QueuedMax          int
	// WorkspaceSnapshotID starts the session from a persisted workspace,
	// which must be the account's and ready.
	WorkspaceSnapshotID string
	WorkspaceFork       bool
	// ImageRef and ImageJobID boot the session from a seller image: the
	// normalized reference and the image-run runner job caching it
	// (ADR-1161). agentd claims the session once the image is ready.
	ImageRef   string
	ImageJobID string
	// TemplateID boots the session from the pinned build, if present, or the
	// newest finished build. ImageRef is then template:<name>.
	TemplateID    string
	TemplateBuild *SandboxJobTemplateBuild
	// Browser boots the session with the sandbox browser running.
	Browser bool
	// DesktopResolution makes a preset desktop session's screen,
	// WIDTHxHEIGHT (ADR-20261124075005 §2).
	DesktopResolution string
	// Task makes the session a sandbox task (ADR-20261116182615 §3).
	Task *SandboxTask
	// Ports are exposed with the session (ExposeSandboxPort's rows).
	Ports []SandboxPort
	// EgressAllow and EgressDeny are the session's effective web-mode domain
	// policy (ADR-20261117091026 §2), fixed at admission.
	EgressAllow []string
	EgressDeny  []string
	// EgressReportAllow and EgressReportDeny are rules the session only
	// reports (ADR-20261228185458 §6).
	EgressReportAllow []string
	EgressReportDeny  []string
	// NetworkPolicy is the named network policy the session uses, or nil,
	// and OwnEgress the rules it gave itself (ADR-20261230143000).
	NetworkPolicy *NetworkPolicy
	OwnEgress     SandboxOwnEgress
	// UploadLimitMB is the upload limit in force, the lower of the policy's
	// and the session's own; 0 is none (ADR-20270101090000).
	UploadLimitMB int
	// VCPU and VolumeGB size a persistent session (0: the defaults), and
	// PersistentMax is the plan's SandboxPersistentMax, checked under the
	// account's agent lock.
	VCPU          int
	VolumeGB      int
	PersistentMax int
	// BrowserProfile is the browser profile the session holds
	// (ADR-20261128180713 §2), claimed under the account's lock.
	BrowserProfile *BrowserProfileClaim
	// Record records the session's browser (ADR-20261201081510 §2).
	Record bool
	// RecordKey is the recording's own key (amendment 1); nil stores the
	// recording unencrypted.
	RecordKey *BrowserRecordingKey
	// Volumes are the named volumes the session attaches
	// (ADR-20261209094558 §2.3), in drive order.
	Volumes []SandboxVolumeAttach
}

// SandboxTemplatePin identifies the build and commands approved at admission.
type SandboxTemplatePin struct {
	RootfsKey string
	SandboxTemplateSpec
}

// SandboxFilter narrows a session listing. Before pages backwards from a
// session.
type SandboxFilter struct {
	State string
	// CreatedByKey keeps only the sessions that key created.
	CreatedByKey string
	Before       *Sandbox
	Limit        int
}

// ErrSandboxNameTaken is a create under a name an open session holds.
var ErrSandboxNameTaken = errors.New("an open sandbox session has that name")

// SandboxNameTakenError is ErrSandboxNameTaken with the name.
type SandboxNameTakenError struct{ Name string }

func (e *SandboxNameTakenError) Error() string {
	return fmt.Sprintf("an open sandbox session has the name %q", e.Name)
}

// Is makes errors.Is(err, ErrSandboxNameTaken) hold.
func (e *SandboxNameTakenError) Is(target error) bool { return target == ErrSandboxNameTaken }

// checkSandboxName refuses a name an open session of the account holds; ""
// is no name. The caller holds the account's lock.
func (s *Store) checkSandboxName(ctx context.Context, tx pgx.Tx, accountID, name string) error {
	if name == "" {
		return nil
	}
	_, err := s.q.OpenSandboxSessionNamed(ctx, tx, sqlc.OpenSandboxSessionNamedParams{AccountID: accountID, Name: name})
	switch {
	case err == nil:
		return &SandboxNameTakenError{Name: name}
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	}
	return fmt.Errorf("find named sandbox session: %w", err)
}

// checkSandboxNames is checkSandboxName for the count sessions a request
// starts under name (api.SandboxNumberedName).
func (s *Store) checkSandboxNames(ctx context.Context, tx pgx.Tx, accountID, name string, count int) error {
	if name == "" {
		return nil
	}
	for i := range count {
		if err := s.checkSandboxName(ctx, tx, accountID, api.SandboxNumberedName(name, i, count)); err != nil {
			return err
		}
	}
	return nil
}

// OpenSandboxNamed reads the account's open session of a name; ErrNotFound
// when none holds it.
func (s *Store) OpenSandboxNamed(ctx context.Context, accountID, name string) (Sandbox, error) {
	id, err := s.q.OpenSandboxSessionNamed(ctx, s.pool, sqlc.OpenSandboxSessionNamedParams{AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return Sandbox{}, ErrNotFound
	}
	if err != nil {
		return Sandbox{}, fmt.Errorf("find named sandbox session: %w", err)
	}
	return s.Sandbox(ctx, accountID, id)
}

// CreateSandbox inserts a queued session.
func (s *Store) CreateSandbox(ctx context.Context, a SandboxAdmission) (Sandbox, error) {
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return Sandbox{}, fmt.Errorf("encode labels: %w", err)
	}
	var out Sandbox
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		id, err := s.insertSandbox(ctx, tx, a, labels)
		if err != nil {
			return err
		}
		out, err = s.sandboxIn(ctx, tx, a.AccountID, id)
		return err
	})
	if err != nil {
		return Sandbox{}, err
	}
	return out, nil
}

// CreateSandboxes inserts n queued sessions alike in one transaction under
// the account's lock: each insert counts the ones before it against the
// queued and persistent caps, and one refusal admits none. The sessions are
// read back in the same transaction, so a failed read admits none either:
// an error never leaves sessions the caller has no IDs for. a.Name names
// them as api.SandboxNumberedName does.
func (s *Store) CreateSandboxes(ctx context.Context, a SandboxAdmission, n int) ([]Sandbox, error) {
	if n < 1 {
		return nil, fmt.Errorf("create sandboxes: count %d", n)
	}
	labels, err := json.Marshal(nonNilLabels(a.Labels))
	if err != nil {
		return nil, fmt.Errorf("encode labels: %w", err)
	}
	var out []Sandbox
	err = s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		if err := s.checkSandboxNames(ctx, tx, a.AccountID, a.Name, n); err != nil {
			return err
		}
		ids := make([]string, 0, n)
		for i := range n {
			one := a
			one.Name = api.SandboxNumberedName(a.Name, i, n)
			id, err := s.insertSandbox(ctx, tx, one, labels)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		out = make([]Sandbox, 0, n)
		for _, id := range ids {
			sb, err := s.sandboxIn(ctx, tx, a.AccountID, id)
			if err != nil {
				return err
			}
			out = append(out, sb)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// insertSandbox admits a session within the account's lock.
func (s *Store) insertSandbox(ctx context.Context, tx pgx.Tx, a SandboxAdmission, labels []byte) (string, error) {
	// Before the caps, so a retry under a taken name says so rather than
	// naming a limit its own first session filled.
	if err := s.checkSandboxName(ctx, tx, a.AccountID, a.Name); err != nil {
		return "", err
	}
	if err := s.checkTenant(ctx, tx, a.AccountID, a.TenantID); err != nil {
		return "", err
	}
	sharesApps := a.Private != nil && len(a.Private.Apps)+len(a.Private.Callers) > 0
	// A platform tenant's session never reaches the customer's own network.
	usesConnector := a.Private != nil && len(a.Private.Connectors) > 0
	requiresAppRead := a.CLIApp != "" || sharesApps || usesConnector || a.MCP != nil
	if (a.CLIApp != "" || usesConnector) && a.TenantID != "" || requiresAppRead && a.CLIAppIssuerKeyID != "" && !isUUID(a.CLIAppIssuerKeyID) {
		return "", ErrSandboxCLIApp
	}
	if a.CLIApp != "" {
		active, err := s.q.SandboxCLIAppGrantsEnabled(ctx, tx)
		if err != nil {
			return "", fmt.Errorf("read sandbox CLI grant activation: %w", err)
		}
		if !active {
			return "", ErrSandboxCLIAppGrantsDisabled
		}
	}
	if a.WorkspaceSnapshotID != "" {
		protected, forTenant, err := s.usableSnapshot(ctx, tx, a.AccountID, a.WorkspaceSnapshotID)
		if err != nil {
			return "", err
		}
		// A protected snapshot is the account's own, or also the tenant's
		// whose session saved it.
		if protected && a.TenantID != "" && a.TenantID != forTenant {
			return "", ErrSandboxAppReadRequired
		}
		requiresAppRead = requiresAppRead || protected
	}
	if requiresAppRead && !a.AppReadAllowed {
		return "", ErrSandboxAppReadRequired
	}
	if build := a.TemplateBuild; build != nil {
		available, err := s.q.SandboxTemplateBuildAvailable(ctx, tx, sqlc.SandboxTemplateBuildAvailableParams{
			AccountID: a.AccountID, TemplateID: a.TemplateID, BuildID: build.BuildID,
		})
		if err != nil {
			return "", fmt.Errorf("check pinned sandbox template build: %w", err)
		}
		if !available {
			return "", ErrSandboxTemplateBuildUnavailable
		}
	}
	if a.EgressProxyID != "" {
		// Delete holds the same lock (ADR-20261202083459 §3).
		present, err := s.q.SandboxEgressProxyExists(ctx, tx, sqlc.SandboxEgressProxyExistsParams{ID: a.EgressProxyID, AccountID: a.AccountID})
		if err != nil {
			return "", fmt.Errorf("check egress proxy: %w", err)
		}
		if !present {
			return "", ErrEgressProxyGone
		}
	}
	if err := s.networkPolicyPresent(ctx, tx, a.AccountID, a.NetworkPolicy); err != nil {
		return "", err
	}
	runs, err := s.q.CountQueuedAgentRuns(ctx, tx, a.AccountID)
	if err != nil {
		return "", fmt.Errorf("count queued runs: %w", err)
	}
	sessions, err := s.q.CountQueuedSandboxSessions(ctx, tx, a.AccountID)
	if err != nil {
		return "", fmt.Errorf("count queued sessions: %w", err)
	}
	if queued := int(runs + sessions); queued >= a.QueuedMax {
		return "", &LimitError{Limit: "AgentRunQueuedPerAccount", Max: a.QueuedMax, Observed: queued}
	}
	if err := s.checkCreatorCaps(ctx, tx, a.CreatedByKeyID, a.Caps, 1); err != nil {
		return "", err
	}
	if a.Kind == SandboxPersistent {
		persistent, err := s.q.CountPersistentSandboxSessions(ctx, tx, a.AccountID)
		if err != nil {
			return "", fmt.Errorf("count persistent sessions: %w", err)
		}
		if int(persistent) >= a.PersistentMax {
			return "", &LimitError{Limit: "SandboxPersistentMax", Max: a.PersistentMax, Observed: int(persistent)}
		}
	}
	params := sqlc.InsertSandboxSessionParams{AccountID: a.AccountID, TenantID: optText(a.TenantID),
		Kind: a.Kind, Preset: a.Preset, RamMb: int32(a.RAMMB), NetworkMode: a.NetworkMode, IdleTimeoutSec: int32(a.IdleTimeoutSec),
		ExpiresAt: pgtype.Timestamptz{Time: a.ExpiresAt, Valid: true}, Labels: labels, WorkspaceSnapshotID: optText(a.WorkspaceSnapshotID),
		ImageRef: optText(a.ImageRef), ImageJobID: optText(a.ImageJobID), TemplateID: optText(a.TemplateID), Browser: a.Browser,
		EgressAllow: optRules(a.EgressAllow), EgressDeny: optRules(a.EgressDeny), EgressReportAllow: optRules(a.EgressReportAllow), EgressReportDeny: optRules(a.EgressReportDeny), Vcpu: optInt16(a.VCPU), VolumeGb: optInt(a.VolumeGB), DesktopResolution: optText(a.DesktopResolution),
		EgressProxyID: optText(a.EgressProxyID), StaticEgress: optText(a.StaticEgress), MaxActions: optInt(a.MaxActions), Locale: optText(a.Locale.Locale),
		Timezone: optText(a.Locale.Timezone), BrowserCaptureBodies: a.CaptureBodies, BrowserPaymentFrames: a.PaymentFrames, BrowserSignedRequests: a.SignedRequests, RequiresAppRead: requiresAppRead, BrowserDialogs: optText(a.Dialogs),
		Docker: a.Docker, CreatedByKeyID: optText(a.CreatedByKeyID),
		CreatedByRunTokenID: optText(a.Caps.RunTokenID), LifetimeSec: optInt(a.LifetimeSec), Name: optText(a.Name), IdentityName: optText(a.Identity),
		PausedRetentionSec: optInt8(a.PausedRetentionSec)}
	params.NetworkPolicyID, params.NetworkPolicyRevision = a.NetworkPolicy.params()
	params.OwnEgressAllow, params.OwnEgressDeny, params.OwnEgressReport = optRules(a.OwnEgress.Allow), optRules(a.OwnEgress.Deny), a.OwnEgress.Report
	params.UploadLimitMb, params.OwnUploadLimitMb = optInt(a.UploadLimitMB), optInt(a.OwnEgress.UploadLimitMB)
	if !a.RequestRules.Empty() {
		rules, err := json.Marshal(a.RequestRules)
		if err != nil {
			return "", fmt.Errorf("encode sandbox request rules: %w", err)
		}
		params.BrowserRequestRules = rules
	}
	if len(a.CredentialsSealed) > 0 {
		views, err := json.Marshal(a.Credentials)
		if err != nil {
			return "", fmt.Errorf("encode sandbox credentials: %w", err)
		}
		params.CredentialsSealed, params.CredentialsSet, params.Credentials = a.CredentialsSealed, optText(a.CredentialsSet), views
	}
	if requiresAppRead && a.ImageJobID != "" {
		key, err := s.q.LockReadySandboxRegistryImage(ctx, tx, sqlc.LockReadySandboxRegistryImageParams{
			JobID: a.ImageJobID, AccountID: a.AccountID, ImageRef: a.ImageRef,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrSandboxBootImageUnavailable
		}
		if err != nil {
			return "", fmt.Errorf("pin sandbox registry image: %w", err)
		}
		jobID, valid := storagekey.JobLayerJobID(key)
		ownAttempt := valid && jobID == a.ImageJobID && key != storagekey.JobLayer(jobID)
		if !ownAttempt && !storagekey.IsSharedImageLayer(key) {
			return "", ErrSandboxBootImageUnavailable
		}
		params.PinnedRegistryRootfsKey = optText(key)
	}
	if requiresAppRead && a.TemplateID != "" {
		pin := a.TemplatePin
		if pin == nil || pin.RootfsKey == "" {
			return "", ErrSandboxCLIApp
		}
		params.PinnedTemplateRootfsKey = optText(pin.RootfsKey)
		params.PinnedTemplateStartCmd = optText(pin.StartCmd)
		params.PinnedTemplateReadyCmd = optText(pin.ReadyCmd)
		params.PinnedTemplateReadyTimeoutS = optInt(pin.ReadyTimeoutSec)
	}
	params.GeoLatitude, params.GeoLongitude, params.GeoAccuracyM = a.Locale.geoParams()
	params.Device, params.UserAgent = optText(a.Device.Device), optText(a.Device.UserAgent)
	params.ViewportWidth, params.ViewportHeight, params.ViewportScale, params.ViewportMobile = a.Device.viewportParams()
	if build := a.TemplateBuild; build != nil {
		params.TemplateBuildID = optText(build.BuildID)
		params.TemplateStartCmd = optText(build.StartCmd)
		params.TemplateReadyCmd = optText(build.ReadyCmd)
		params.TemplateReadyTimeoutS = optInt(build.ReadyTimeoutSec)
	}
	if a.Task != nil {
		params.TaskKind, params.TaskUrl, params.TaskMaxChars = optText(a.Task.Kind), optText(a.Task.URL), optInt(a.Task.MaxChars)
	}
	id, err := s.q.InsertSandboxSession(ctx, tx, params)
	if err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && dbErr.ConstraintName == "layer_artifact_retention_reference_fence" {
			return "", ErrSandboxBootImageUnavailable
		}
		return "", fmt.Errorf("insert sandbox session: %w", err)
	}
	if a.CLIApp != "" {
		n, err := s.q.InsertSandboxCLIApp(ctx, tx, sqlc.InsertSandboxCLIAppParams{
			SessionID: id, AccountID: a.AccountID, Slug: a.CLIApp, IssuerKeyID: a.CLIAppIssuerKeyID,
			IssuedByAccountSession: a.CLIAppIssuerKeyID == "",
		})
		if err != nil {
			return "", fmt.Errorf("link sandbox CLI app: %w", err)
		}
		if n == 0 {
			return "", ErrSandboxCLIApp
		}
	}
	if err := s.insertSandboxPrivate(ctx, tx, a, id); err != nil {
		return "", err
	}
	if err := s.insertSandboxMCP(ctx, tx, a, id); err != nil {
		return "", err
	}
	if a.BrowserProfile != nil {
		if err := s.holdBrowserProfile(ctx, tx, a, id, requiresAppRead); err != nil {
			return "", err
		}
	}
	if len(a.Volumes) > 0 {
		if err := s.attachNamedVolumes(ctx, tx, a.AccountID, id, a.Kind, a.Volumes); err != nil {
			return "", err
		}
	}
	if a.Record {
		params := sqlc.SetSandboxSessionRecordParams{SessionID: id}
		if a.RecordKey != nil {
			params.Recipient, params.KeySealed = pgtype.Text{String: a.RecordKey.Recipient, Valid: true}, a.RecordKey.Sealed
		}
		if err := s.q.SetSandboxSessionRecord(ctx, tx, params); err != nil {
			return "", fmt.Errorf("set sandbox session record: %w", err)
		}
	}
	for _, p := range a.Ports {
		if p.Port < 1 || p.Port > 65535 || (p.Visibility != SandboxPortPrivate && p.Visibility != SandboxPortPublic) {
			return "", fmt.Errorf("insert sandbox session: invalid port %d or visibility %q", p.Port, p.Visibility)
		}
		if _, err := s.q.UpsertSandboxPort(ctx, tx, sqlc.UpsertSandboxPortParams{SandboxID: id, AccountID: a.AccountID,
			Port: int32(p.Port), Visibility: p.Visibility, AllowedIps: append([]string{}, p.AllowedIPs...)}); err != nil {
			return "", fmt.Errorf("insert sandbox port: %w", err)
		}
	}
	return id, nil
}

// checkTenant requires an active platform tenant of the account; no tenant
// is the seller's own.
func (s *Store) checkTenant(ctx context.Context, tx pgx.Tx, accountID, tenantID string) error {
	if tenantID == "" {
		return nil
	}
	if !isUUID(tenantID) {
		return ErrTenantNotFound
	}
	status, err := s.q.GetTenantStatus(ctx, tx, sqlc.GetTenantStatusParams{TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrTenantNotFound
	}
	if err != nil {
		return fmt.Errorf("read tenant: %w", err)
	}
	if status != "active" {
		return ErrTenantInactive
	}
	return nil
}

// Sandbox reads one session of the account.
func (s *Store) Sandbox(ctx context.Context, accountID, id string) (Sandbox, error) {
	return s.sandboxIn(ctx, s.pool, accountID, id)
}

// sandboxIn reads a session through db, a transaction or the pool.
func (s *Store) sandboxIn(ctx context.Context, db sqlc.DBTX, accountID, id string) (Sandbox, error) {
	if !isUUID(id) {
		return Sandbox{}, ErrNotFound
	}
	row, err := s.q.GetSandboxSession(ctx, db, sqlc.GetSandboxSessionParams{SessionID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Sandbox{}, ErrNotFound
	}
	if err != nil {
		return Sandbox{}, fmt.Errorf("read sandbox session: %w", err)
	}
	sb, err := sandboxFrom(sqlc.ListSandboxSessionsRow(row))
	if err != nil {
		return Sandbox{}, err
	}
	if sb.Private, err = s.sandboxPrivate(ctx, db, id); err != nil {
		return Sandbox{}, err
	}
	sb.MCP, err = s.sandboxMCP(ctx, db, id)
	return sb, err
}

// Sandboxes lists the account's sessions, newest first.
func (s *Store) Sandboxes(ctx context.Context, accountID string, f SandboxFilter) ([]Sandbox, error) {
	params := sqlc.ListSandboxSessionsParams{AccountID: accountID, State: optText(f.State), CreatedByKeyID: optText(f.CreatedByKey), MaxRows: int32(f.Limit)}
	if b := f.Before; b != nil {
		params.BeforeCreatedAt = pgtype.Timestamptz{Time: b.CreatedAt, Valid: true}
		params.BeforeID = optText(b.ID)
	}
	rows, err := s.q.ListSandboxSessions(ctx, s.pool, params)
	if err != nil {
		return nil, fmt.Errorf("list sandbox sessions: %w", err)
	}
	out := make([]Sandbox, 0, len(rows))
	for _, row := range rows {
		sb, err := sandboxFrom(row)
		if err != nil {
			return nil, err
		}
		out = append(out, sb)
	}
	return out, nil
}

// UpdateSandboxTimeouts changes a live session's idle timeout and end. A
// session with a stored lifetime moves its end by the change in lifetimeSec
// (0 leaves it); one without takes expiresAt.
// ErrFinished: the session ended.
func (s *Store) UpdateSandboxTimeouts(ctx context.Context, accountID, id string, idleTimeoutSec, lifetimeSec int, expiresAt time.Time) (Sandbox, error) {
	if !isUUID(id) {
		return Sandbox{}, ErrNotFound
	}
	n, err := s.q.UpdateSandboxSessionTimeouts(ctx, s.pool, sqlc.UpdateSandboxSessionTimeoutsParams{IdleTimeoutSec: int32(idleTimeoutSec),
		LifetimeSec: optInt(lifetimeSec), ExpiresAt: pgtype.Timestamptz{Time: expiresAt, Valid: true}, SessionID: id, AccountID: accountID})
	if err != nil {
		return Sandbox{}, fmt.Errorf("update sandbox session: %w", err)
	}
	sb, err := s.Sandbox(ctx, accountID, id)
	if err == nil && n == 0 {
		return sb, ErrFinished
	}
	return sb, err
}

// SetSandboxPausedRetention sets how long a persistent session stays paused
// before it ends; 0 seconds goes back to planRetention. A paused session's
// clock starts again from now (ADR-20261227171500).
// ErrFinished: the session ended or is closing.
func (s *Store) SetSandboxPausedRetention(ctx context.Context, accountID, id string, seconds int64, planRetention time.Duration) (Sandbox, error) {
	if !isUUID(id) {
		return Sandbox{}, ErrNotFound
	}
	n, err := s.q.SetSandboxPausedRetention(ctx, s.pool, sqlc.SetSandboxPausedRetentionParams{PausedRetentionSec: optInt8(seconds),
		PlanRetentionSec: int64(planRetention / time.Second), SessionID: id, AccountID: accountID})
	if err != nil {
		return Sandbox{}, fmt.Errorf("set sandbox paused retention: %w", err)
	}
	sb, err := s.Sandbox(ctx, accountID, id)
	if err == nil && n == 0 {
		return sb, ErrFinished
	}
	return sb, err
}

// CloseSandbox closes a queued session, or asks agentd to close a claimed
// one. Closing an ended session changes nothing.
func (s *Store) CloseSandbox(ctx context.Context, accountID, id string) (Sandbox, error) {
	if !isUUID(id) {
		return Sandbox{}, ErrNotFound
	}
	params := sqlc.CloseQueuedSandboxSessionParams{SessionID: id, AccountID: accountID}
	if _, err := s.q.CloseQueuedSandboxSession(ctx, s.pool, params); err != nil {
		return Sandbox{}, fmt.Errorf("close sandbox session: %w", err)
	}
	n, err := s.q.RequestSandboxSessionClose(ctx, s.pool, sqlc.RequestSandboxSessionCloseParams(params))
	if err != nil {
		return Sandbox{}, fmt.Errorf("request sandbox session close: %w", err)
	}
	if n > 0 {
		s.nudgeSandboxSession(ctx, id)
	}
	return s.Sandbox(ctx, accountID, id)
}

// ErrSandboxNotPausable is a pause of a session that is not a running
// persistent one, or a resume of one that is not paused.
var ErrSandboxNotPausable = errors.New("sandbox session cannot be paused or resumed in its state")

// ErrSandboxPlanNoPersistent is a resume on a plan without persistent
// sessions (SandboxPersistentMax 0), as after a downgrade to Free: the
// session stays paused with its capture until the account upgrades or its
// paused retention ends.
var ErrSandboxPlanNoPersistent = errors.New("the account's plan has no persistent sandbox sessions")

// ErrSandboxVolumeVersionBehind is a resume refused because the session
// writes a named volume whose newest copy only its pause's node holds, and
// that node has not taken the resume back within SandboxPinnedResumeWaitSec
// (ADR-20261209094558 amendment 1). ResumeSandboxAccepting resumes it.
var ErrSandboxVolumeVersionBehind = errors.New("the sandbox's newest named volume copy is on a node that has not come back")

// PauseSandbox asks agentd to pause a running persistent session
// (ADR-20261122132055 §1). A session already pausing or paused is answered
// as it is.
func (s *Store) PauseSandbox(ctx context.Context, accountID, id string) (Sandbox, error) {
	return s.requestPauseOrResume(ctx, accountID, id, pauseRequest{pause: true})
}

// PauseSandboxFilesystem is PauseSandbox keeping the session's disk without
// its memory (ADR-20261224185300): the resume boots it cold.
func (s *Store) PauseSandboxFilesystem(ctx context.Context, accountID, id string) (Sandbox, error) {
	return s.requestPauseOrResume(ctx, accountID, id, pauseRequest{pause: true, diskOnly: true})
}

// ResumeSandbox asks agentd to resume a paused persistent session. A
// session already resuming or running is answered as it is.
func (s *Store) ResumeSandbox(ctx context.Context, accountID, id string) (Sandbox, error) {
	return s.requestPauseOrResume(ctx, accountID, id, pauseRequest{})
}

// ResumeSandboxAccepting is ResumeSandbox for an owner who accepts that a
// session refused with ErrSandboxVolumeVersionBehind boots from its written
// volumes' newest stored versions, without its capture.
func (s *Store) ResumeSandboxAccepting(ctx context.Context, accountID, id string) (Sandbox, error) {
	return s.requestPauseOrResume(ctx, accountID, id, pauseRequest{acceptOlder: true})
}

// pauseRequest is a pause (of the disk alone with diskOnly), or a resume
// (accepting older volume versions with acceptOlder).
type pauseRequest struct{ pause, diskOnly, acceptOlder bool }

func (s *Store) requestPauseOrResume(ctx context.Context, accountID, id string, req pauseRequest) (Sandbox, error) {
	if !isUUID(id) {
		return Sandbox{}, ErrNotFound
	}
	sb, err := s.Sandbox(ctx, accountID, id)
	if err != nil {
		return Sandbox{}, err
	}
	if sb.Kind != SandboxPersistent || SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return sb, ErrSandboxNotPausable
	}
	var n int64
	if req.pause {
		switch sb.State {
		case SandboxPausing, SandboxPaused:
			return sb, nil
		}
		n, err = s.q.RequestSandboxSessionPause(ctx, s.pool, sqlc.RequestSandboxSessionPauseParams{DiskOnly: req.diskOnly, SessionID: id, AccountID: accountID})
	} else {
		switch sb.State {
		case SandboxResuming, SandboxReady, SandboxFrozen, SandboxQueued, SandboxStarting:
			return sb, nil
		}
		load, loadErr := s.q.AccountAgentLoad(ctx, s.pool, accountID)
		if loadErr != nil {
			return sb, fmt.Errorf("read the account's plan: %w", loadErr)
		}
		if plan := api.Plan(load.Plan); !plan.Valid() || api.SandboxPersistentMax[plan.PlanIndex()] == 0 {
			return sb, ErrSandboxPlanNoPersistent
		}
		if err := s.checkResumeVolumes(ctx, accountID, id, req.acceptOlder); err != nil {
			return sb, err
		}
		n, err = s.q.RequestSandboxSessionResume(ctx, s.pool, sqlc.RequestSandboxSessionResumeParams{SessionID: id, AccountID: accountID})
	}
	if err != nil {
		return Sandbox{}, fmt.Errorf("request sandbox pause or resume: %w", err)
	}
	if n == 0 {
		return sb, ErrSandboxNotPausable
	}
	if req.pause {
		s.nudgeSandboxSession(ctx, id)
	}
	return s.Sandbox(ctx, accountID, id)
}

// checkResumeVolumes records the owner's acceptance of older volume
// versions, or refuses a resume that would boot from them without it, and
// leaves the refusal as the paused session's outcome (ADR-20261209094558
// amendment 1).
func (s *Store) checkResumeVolumes(ctx context.Context, accountID, id string, acceptOlder bool) error {
	if acceptOlder {
		if _, err := s.q.AcceptSandboxOlderVolumeVersions(ctx, s.pool, sqlc.AcceptSandboxOlderVolumeVersionsParams{SessionID: id, AccountID: accountID}); err != nil {
			return fmt.Errorf("accept older sandbox volume versions: %w", err)
		}
		return nil
	}
	behind, err := s.q.SandboxResumeVolumeBehind(ctx, s.pool, sqlc.SandboxResumeVolumeBehindParams{SessionID: id,
		WaitSeconds: float64(api.SandboxPinnedResumeWaitSec)})
	if err != nil {
		return fmt.Errorf("read sandbox volume pins: %w", err)
	}
	if !behind {
		return nil
	}
	if err := s.q.MarkSandboxResumeVolumeBehind(ctx, s.pool, sqlc.MarkSandboxResumeVolumeBehindParams{SessionID: id, AccountID: accountID,
		OutcomeCode: api.CodeSandboxVolumeVersionBehind, OutcomeMessage: api.SandboxVolumeVersionBehindMessage}); err != nil {
		return fmt.Errorf("record sandbox resume refusal: %w", err)
	}
	return ErrSandboxVolumeVersionBehind
}

// nudgeSandboxSession wakes the agentd replica holding session id to renew
// its lease now (db.NotifySandboxSessionRequest). Best effort: the request
// is recorded, and the next renewal sees it if the nudge is lost.
func (s *Store) nudgeSandboxSession(ctx context.Context, id string) {
	_ = s.q.NotifySandboxSessionRequest(ctx, s.pool, id)
}

// SandboxSessionRequests streams the ids of sessions apid recorded a pause,
// close or fork request on, for agentd to renew their leases at once.
func (s *Store) SandboxSessionRequests(ctx context.Context, log *slog.Logger) (<-chan string, error) {
	notes, err := db.SubscribeWithReconnect(ctx, s.pool, []string{db.NotifySandboxSessionRequest}, log)
	if err != nil {
		return nil, fmt.Errorf("listen for sandbox session requests: %w", err)
	}
	ids := make(chan string, 64)
	go func() {
		defer close(ids)
		for n := range notes {
			if n.Channel != db.NotifySandboxSessionRequest || !isUUID(n.Payload) {
				continue
			}
			select {
			case ids <- n.Payload:
			default: // a busy consumer catches up at the next renewal
			}
		}
	}()
	return ids, nil
}

func sandboxFrom(row sqlc.ListSandboxSessionsRow) (Sandbox, error) {
	sb := Sandbox{ID: row.ID, Name: row.Name, RequiresAppRead: row.RequiresAppRead, Identity: row.IdentityName, CreatedByKeyID: row.CreatedByKeyID, AccountID: row.AccountID, TenantID: row.TenantID, Kind: row.Kind, Preset: row.Preset,
		RAMMB: int(row.RamMb), NetworkMode: row.NetworkMode, State: row.State, IdleTimeoutSec: int(row.IdleTimeoutSec),
		LifetimeSec: int(row.LifetimeSec), PausedRetentionSec: row.PausedRetentionSec, ExpiresAt: row.ExpiresAt.Time.UTC(), OutcomeCode: row.OutcomeCode.String, OutcomeMessage: row.OutcomeMessage.String,
		CloseRequestedAt: optTime(row.CloseRequestedAt), LastActivityAt: row.LastActivityAt.Time.UTC(),
		CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(), ClosedAt: optTime(row.ClosedAt),
		NodeID: row.NodeID, InstanceID: row.InstanceID, WorkspaceSnapshotID: row.WorkspaceSnapshotID, ImageRef: row.ImageRef, Browser: row.Browser, DesktopResolution: row.DesktopResolution,
		EgressAllow: row.EgressAllow, EgressDeny: row.EgressDeny, EgressReportAllow: row.EgressReportAllow, EgressReportDeny: row.EgressReportDeny, VCPU: int(row.Vcpu), VolumeGB: int(row.VolumeGb),
		PauseRequestedAt: optTime(row.PauseRequestedAt), ResumeRequestedAt: optTime(row.ResumeRequestedAt), PausedAt: optTime(row.PausedAt),
		Durability: row.Durability, PauseMode: row.PauseMode, ResumedCold: row.ResumedCold, ForkedFrom: row.ForkedFrom, CheckpointID: row.CheckpointID, StoredBytes: row.StoredBytes,
		Locale:        localeFromRow(row.Locale, row.Timezone, row.GeoLatitude, row.GeoLongitude, row.GeoAccuracyM),
		Device:        deviceFromRow(row.Device, row.ViewportWidth, row.ViewportHeight, row.ViewportScale, row.ViewportMobile, row.UserAgent),
		CaptureBodies: row.BrowserCaptureBodies, PaymentFrames: row.BrowserPaymentFrames, SignedRequests: row.BrowserSignedRequests, Dialogs: row.BrowserDialogs, Docker: row.Docker,
		RequestRulesRevision: row.BrowserRequestRulesRevision, RequestRulesAppliedRevision: row.BrowserRequestRulesApplied, StaticEgress: row.StaticEgress,
		Record: row.Record, MaxActions: int(row.MaxActions), EgressProxy: row.EgressProxy,
		NetworkPolicy: row.NetworkPolicy, OwnEgress: SandboxOwnEgress{Allow: row.OwnEgressAllow, Deny: row.OwnEgressDeny, Report: row.OwnEgressReport, UploadLimitMB: int(row.OwnUploadLimitMb)},
		UploadLimitMB: int(row.UploadLimitMb), UploadSentBytes: row.UploadSentBytes, UploadLimitReachedAt: optTime(row.UploadLimitReachedAt)}
	if err := json.Unmarshal(row.Labels, &sb.Labels); err != nil {
		return Sandbox{}, fmt.Errorf("decode sandbox labels: %w", err)
	}
	if err := json.Unmarshal(row.BrowserRequestRules, &sb.RequestRules); err != nil {
		return Sandbox{}, fmt.Errorf("decode sandbox request rules: %w", err)
	}
	if len(row.Credentials) > 0 && string(row.Credentials) != "[]" {
		if err := json.Unmarshal(row.Credentials, &sb.Credentials); err != nil {
			return Sandbox{}, fmt.Errorf("decode sandbox credentials: %w", err)
		}
	}
	return sb, nil
}

func nonNilLabels(labels map[string]string) map[string]string {
	if labels == nil {
		return map[string]string{}
	}
	return labels
}

// optRules is a policy list as stored: NULL when empty, so a session
// without a policy reads as one.
func optRules(rules []string) []string {
	if len(rules) == 0 {
		return nil
	}
	return rules
}

// SandboxEgressPolicy is an account's default web-mode domain policy
// (ADR-20261117091026 §2).
type SandboxEgressPolicy struct {
	Allow     []string
	Deny      []string
	UpdatedAt time.Time
}

// SandboxEgressPolicy reads the account's default policy; an account without
// one has the empty policy.
func (s *Store) SandboxEgressPolicy(ctx context.Context, accountID string) (SandboxEgressPolicy, error) {
	row, err := s.q.GetSandboxEgressPolicy(ctx, s.pool, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxEgressPolicy{Allow: []string{}, Deny: []string{}}, nil
	}
	if err != nil {
		return SandboxEgressPolicy{}, fmt.Errorf("read sandbox egress policy: %w", err)
	}
	return SandboxEgressPolicy{Allow: row.AllowRules, Deny: row.DenyRules, UpdatedAt: row.UpdatedAt.Time.UTC()}, nil
}

// PutSandboxEgressPolicy replaces the account's default policy. Sessions
// already admitted keep theirs.
func (s *Store) PutSandboxEgressPolicy(ctx context.Context, accountID string, allow, deny []string) (SandboxEgressPolicy, error) {
	if allow == nil {
		allow = []string{}
	}
	if deny == nil {
		deny = []string{}
	}
	row, err := s.q.PutSandboxEgressPolicy(ctx, s.pool, sqlc.PutSandboxEgressPolicyParams{AccountID: accountID, AllowRules: allow, DenyRules: deny})
	if err != nil {
		return SandboxEgressPolicy{}, fmt.Errorf("put sandbox egress policy: %w", err)
	}
	return SandboxEgressPolicy{Allow: row.AllowRules, Deny: row.DenyRules, UpdatedAt: row.UpdatedAt.Time.UTC()}, nil
}
