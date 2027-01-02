package sched

// Sandbox sessions (ADR-20261027090013 §4). A session is admitted like an
// agent run, on the agent pool as KindAgentRun, and its VM lives as long as
// one RunSandbox call: schedd holds the reservation for the call and keeps no
// session state, so a restart leaves neither a VM nor a reservation behind.
// agentd owns the session, its idle timers and its end.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"github.com/onebox-faas/faas/pkg/wire"
)

// SandboxLayerKeyForArch is where imaged publishes the platform sandbox
// layer (storagekey.SandboxLayerForArch).
func SandboxLayerKeyForArch(arch string) string {
	return storagekey.SandboxLayerForArch(arch)
}

// SandboxBaseKeysForArch maps the named platform bases
// (storagekey.SandboxBaseRuntimes) to where an agent-pool imaged stages
// them; it returns the names it does not know.
func SandboxBaseKeysForArch(names []string, arch string) (map[string]string, []string) {
	keys := map[string]string{}
	var unknown []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		runtime, ok := storagekey.SandboxBaseRuntimes[name]
		if !ok {
			unknown = append(unknown, name)
			continue
		}
		keys[name] = storagekey.BaseForArch(runtime, arch)
	}
	return keys, unknown
}

// SandboxAdmission is one session's machine, already checked against the
// account's plan by apid and agentd.
type SandboxAdmission struct {
	SandboxID     string
	AccountID     string
	Plan          api.Plan
	RAMMB         int
	VCPU          int
	CPUMillicores int
	// Network is the session's network mode (ADR-20261027090013 §6); empty
	// is none, what an agentd from before network modes sends.
	Network string
	// StaticEgress is "shared" or "dedicated" when the session leaves from a
	// static address (ADR-20261220090000 §3): it runs only on the nodes
	// holding that address.
	StaticEgress string
	// WorkspaceKey is the persisted workspace the session starts from
	// (ADR-20261027090013 step 7).
	WorkspaceKey string
	// BrowserProfile is the browser session's profile (ADR-20261128180713
	// §2): vmmd loads it before booted and saves it when read_write.
	BrowserProfile *SandboxBrowserProfile
	// BrowserRecording records the browser (ADR-20261201081510 §1).
	BrowserRecording *SandboxBrowserRecording
	// EgressProxyID and EgressProxySealed are a web session's customer
	// egress proxy, sealed by apid; vmmd opens it (ADR-20261202083459 §1).
	EgressProxyID     string
	EgressProxySealed []byte
	// CredentialsSealed and CredentialsSet are the session's brokered
	// credentials, sealed by apid; vmmd opens them (ADR-20261208174206 §6).
	CredentialsSealed []byte
	CredentialsSet    string
	// Locale is a browser session's locale, timezone and location
	// (ADR-20261204171327 §3).
	Locale api.SandboxLocaleSettings
	// Device is a browser session's viewport and user agent
	// (ADR-20261205144118 §3).
	Device api.SandboxDeviceSettings
	// CaptureBodies keeps bodies in the browser's network capture
	// (ADR-20261206083500 §3).
	CaptureBodies bool
	// PaymentFrames lets the browser's agents type into payment providers'
	// frames (ADR-20261128180713 §4).
	PaymentFrames bool
	// SignedRequests has the browser sign its requests (ADR-20261226130000).
	SignedRequests bool
	// Dialogs is how the browser answers its pages' JavaScript dialogs
	// (ADR-20261206152828 §2); "" is auto.
	Dialogs string
	// RequestRules is the browser's effective request rule list as JSON
	// (ADR-20261214102716 §3); nil for none.
	RequestRules []byte
	// Docker starts a Docker Engine in the session before it is ready
	// (ADR-20261207161113 §3).
	Docker bool
	// PrivateDomains are the private names the guest resolves
	// (ADR-20261223130000 §2).
	PrivateDomains []string
	// ImageKey is the seller image's full-rootfs artifact the session
	// boots in place of the platform sandbox layer; vmmd checks its shape.
	ImageKey string
	// PinnedTemplateBuild boots the job's image directly because a template's
	// warm slot is replaced on a rebuild.
	PinnedTemplateBuild bool
	// StartCmd, ReadyCmd and ReadyTimeout are a template session's commands.
	StartCmd     string
	ReadyCmd     string
	ReadyTimeout time.Duration
	// EgressAllow and EgressDeny are a web-mode session's domain policy
	// (ADR-20261117091026 §3); vmmd validates and enforces them.
	EgressAllow []string
	EgressDeny  []string
	// WebDomainLog asks vmmd for the session's domain log
	// (ADR-20261117091026 §4), relayed to the WebDomains hook.
	WebDomainLog bool
	// TrafficLog asks vmmd for the session's traffic (ADR-20261228185458
	// §4), relayed to the Traffic hook.
	TrafficLog bool
	// UploadReport counts what a web-mode session sends to the internet,
	// UploadLimitBytes is the most it may, and UploadSentBytes what it has
	// (ADR-20270101090000 §3).
	UploadReport                      bool
	UploadLimitBytes, UploadSentBytes int64
	// Browser boots a preset session with the sandbox browser running
	// (ADR-20261116182615 §1).
	Browser bool
	// Task makes the session a sandbox task (ADR-20261116182615 §3).
	Task *SandboxTask
	// Persistent sizes the session within the persistent shapes
	// (ADR-20261122132055 §5) instead of an agent run's.
	Persistent bool
	// Resume restores a paused persistent session from its pause capture
	// (ADR-20261122132055 §2), preferring the node that holds it.
	Resume *SandboxResume
	// Volume is a persistent session's workspace volume (ADR-20261122132055
	// §4); a zero GB has none.
	Volume SandboxVolume
	// NamedVolumes are the session's named volumes (ADR-20261209094558
	// §2.4), in drive order.
	NamedVolumes []SandboxNamedVolume
	// Reattach takes over a persistent session's VM that kept running on
	// its node when its stream ended (ADR-20261122132055 §7).
	Reattach *SandboxReattach
	// ephemeralReattach: RunSandbox admits Reattach for an ephemeral
	// session because SandboxEphemeralDetach is on.
	ephemeralReattach bool
	// Base names the platform drive0 a preset session boots in place of the
	// agent base (AgentRunConfig.SandboxBases); empty is the agent base.
	// Booted echoes it (ADR-20261128180407 amendment 2).
	Base string
}

// SandboxReattach names a running session VM: its node and instance.
type SandboxReattach struct {
	NodeID   string
	Instance string
}

// SandboxVolume is a session's workspace volume as vmmd prepares it: its
// size, its newest backup (empty: never backed up) and how often vmmd
// backs it up while it runs.
type SandboxVolume struct {
	GB          int
	BackupID    string
	BackupEvery time.Duration
	// NodeID holds the volume's newest copy; StoredBackupID is the newest
	// backup the shared store holds, which a resume restores once NodeID
	// has left the pool and taken its copy and unuploaded backups with it.
	NodeID         string
	StoredBackupID string
	// SourceSandboxID is a fork's source (ADR-20261122132055 §3): BackupID
	// is the source's backup, which the fork's volume starts from.
	SourceSandboxID string
}

// SandboxVolumeBackup is vmmd's report of a stored volume backup.
type SandboxVolumeBackup struct {
	ID            string
	SizeBytes     int64
	DataChunks    int
	UploadedBytes int64
	BackupMs      int64
	Incremental   bool
	// NamedVolumeID marks a named volume's version (ADR-20261209094558
	// §2.4); Final is the one taken as the session ended, Requested one
	// taken because SandboxOpVolumeVersion asked, Pause the one a pause
	// took.
	NamedVolumeID string
	Final         bool
	Requested     bool
	Pause         bool
}

// SandboxNamedVolume is one named volume a session attaches
// (ADR-20261209094558 §2.4).
type SandboxNamedVolume struct {
	VolumeID        string
	ReadOnly        bool
	VersionID       string
	MountPath       string
	SizeGB          int
	LatestVersionID string
}

func namedVolumesToVMMProto(vols []SandboxNamedVolume) []*vmmdpb.RunSandboxNamedVolume {
	out := make([]*vmmdpb.RunSandboxNamedVolume, 0, len(vols))
	for _, v := range vols {
		mode := "rw"
		if v.ReadOnly {
			mode = "ro"
		}
		out = append(out, &vmmdpb.RunSandboxNamedVolume{VolumeId: v.VolumeID, Mode: mode, VersionId: v.VersionID,
			MountPath: v.MountPath, SizeGb: int32(v.SizeGB), LatestVersionId: v.LatestVersionID}) //nolint:gosec // G115: bounded volume size.
	}
	return out
}

// SandboxResume is a paused session's capture and the node it was taken on.
// RequireNode: the capture is on that node alone (durability node), so the
// resume runs there or is refused for capacity and tried again. A node that
// left the agent pool cannot hold it any more: the resume then goes anywhere
// and cold-boots when the restore finds no capture.
type SandboxResume struct {
	Snapshot    AgentRunSnapshot
	NodeID      string
	RequireNode bool
	// Fork: the capture is another session's (ADR-20261122132055 §3); the
	// session starts from it whatever its kind. With RequireNode the shared
	// store does not hold it yet and only its node can restore it.
	Fork bool
	// ForkedFrom is the fork's source session, which its guest learns.
	ForkedFrom string
	// DiskOnly boots the capture's disk without its memory
	// (ADR-20261218142233 §5), also when it has none (ADR-20261224185300).
	DiskOnly bool
	// WarmNodeIDs recently started sessions from the same checkpoint: their
	// node caches likely hold the capture, so placement prefers them too
	// (ADR-20261218142233 §8). Ignored with RequireNode.
	WarmNodeIDs []string
}

// preferredNodes are the nodes whose cache likely holds the capture: its
// own node and, unless the resume must run there, the warm nodes.
func (r *SandboxResume) preferredNodes() []string {
	nodes := []string{r.NodeID}
	if !r.RequireNode {
		for _, n := range r.WarmNodeIDs {
			if n != "" && !slices.Contains(nodes, n) {
				nodes = append(nodes, n)
			}
		}
	}
	return nodes
}

// SandboxForked is vmmd's answer to a fork: the published fork capture of
// a session that runs on.
type SandboxForked struct {
	Snapshot       AgentRunSnapshot
	VMStateBytes   int64
	ForkMs         int64
	HasBacking     bool
	VolumeBackupID string
	// SessionEnvChecked: vmmd found the session's environment empty, as
	// RequireNoSessionEnv asked (ADR-20261209094558 §1.2).
	SessionEnvChecked bool
	// NamedVersions are the versions taken of the named volumes the session
	// writes (ADR-20261227150000 §4).
	NamedVersions []SandboxForkVolumeVersion
}

// SandboxForkVolumeVersion is a fork capture's version of a named volume.
type SandboxForkVolumeVersion struct {
	VolumeID  string
	VersionID string
}

// SandboxPaused is vmmd's answer to a pause: the published capture.
type SandboxPaused struct {
	Snapshot     AgentRunSnapshot
	VMStateBytes int64
	PauseMs      int64
	// HasBacking: the capture's backing identity was written (ADR-510).
	HasBacking bool
	// VolumeBackupID is the volume backup that matches the capture, or
	// empty for a session without a volume.
	VolumeBackupID string
	// DeltaBaseKey is the base vmmd handed the memory upload, or empty when
	// it uploads whole (memory delta amendment).
	DeltaBaseKey string
	// DiskOnly: the capture holds the session's disk alone
	// (ADR-20261224185300).
	DiskOnly bool
}

// SandboxTask is a sandbox task as vmmd runs it.
type SandboxTask struct {
	Kind           string
	URL            string
	MaxChars       int
	Timeout        time.Duration
	MaxOutputBytes int64
}

// SandboxWebDomain is one entry of a web-mode session's domain log: a
// granted domain, or a refused one with why (ADR-20261117091026 §4).
type SandboxWebDomain struct {
	Domain  string
	Refused string
	At      time.Time
}

// SandboxBooted is vmmd's report of a booted session VM. Actions is set
// when the session takes browser actions (ADR-20261117065818 §2), and
// EgressPolicy when vmmd enforces the session's domain policy
// (ADR-20261117091026 §3).
type SandboxBooted struct {
	Method       string
	BootMs       int64
	Actions      bool
	EgressPolicy bool
	// EgressProxy: the VM leaves through its customer egress proxy
	// (ADR-20261202083459 §1).
	EgressProxy bool
	// CredentialBroker: the VM's credentials are brokered and its guest
	// trusts the session CA (ADR-20261208174206 §6).
	CredentialBroker bool
	// NetworkUpdate: the VM's vmmd applies live network updates
	// (ADR-20261210094342 §3).
	NetworkUpdate bool
	// CredentialsUpdate: a live update can give the VM brokered
	// credentials (ADR-20261210094342 §3).
	CredentialsUpdate bool
	// IPv6: the VM has IPv6 egress (ADR-20261213134629 §7).
	IPv6 bool
	// UploadLimit: the VM's vmmd counts and limits what it sends to the
	// internet (ADR-20270101090000 §3).
	UploadLimit bool
	// Reattached: the running VM took the new stream (ADR-20261122132055
	// §7); nothing booted.
	Reattached bool
	// Base echoes the session's SandboxAdmission.Base.
	Base string
}

// SandboxAction is one browser action agentd relays to the session's VM
// (ADR-20261117065818 §2); vmmd validates it.
type SandboxAction struct {
	ID             string
	Kind           string
	URL            string
	Ref            int
	Text           string
	Submit         bool
	Key            string
	Direction      string
	MaxChars       int
	Timeout        time.Duration
	MaxOutputBytes int64
	// Screenshot has vmmd also store the viewport (ADR-20261117065818 §5).
	Screenshot bool
	// Values, WaitFor, WaitMS, Paths and Tab are the fields of the kinds
	// ADR-20261128180713 §3 adds: select, wait, upload and the tab kinds.
	Values  []string
	WaitFor string
	WaitMS  int64
	Paths   []string
	Tab     int
	// Desktop is a desktop_ kind's fields (ADR-20261124075005 amendment 4).
	Desktop *SandboxDesktopAction
	// MCPTool and MCPArguments are an mcp action's Playwright MCP call
	// (ADR-20261202083459 §4).
	MCPTool      string
	MCPArguments string
	// Capture is a capture read's fields (ADR-20261206083500 §4).
	Capture *api.SandboxBrowserCapture
	// Dialog answers the tab's open JavaScript dialog, or the first one the
	// action opens (ADR-20261206152828 §3).
	Dialog *api.SandboxBrowserDialogAnswer
	// StorageState is a storage state action's workspace file
	// (ADR-20261206194509 §2).
	StorageState *api.SandboxBrowserStorageState
	// Exec is an exec session action's fields (ADR-20261207200000 §2).
	Exec *api.SandboxExecAction
	// FullPage makes the screenshot the whole page, and PDF is a pdf
	// action's api.SandboxBrowserPDF as JSON (ADR-20261208072512); vmmd
	// validates both.
	FullPage bool
	PDF      []byte
	// RequestRules is a request_rules action's fields as JSON
	// (ADR-20261214102716 §3).
	RequestRules []byte
	// ExtractSelector narrows an extract action's page (ADR-20261210083758
	// §2).
	ExtractSelector string
	// Button is a browser click's mouse button and Form the other
	// ADR-20261211201414 fields: a selector beside Ref, click's count,
	// drag's target and check's state. vmmd validates them.
	Button string
	Form   api.SandboxBrowserForm
}

// SandboxDesktopAction is a desktop action's fields, relayed as agentd
// sent them; vmmd validates them.
type SandboxDesktopAction struct {
	X, Y, ToX, ToY int
	HasPoint       bool
	Button         string
	Double         bool
	Triple         bool
	Amount         int
	Keys           []string
	App            string
	AppArgs        []string
	Target         string
	SettleMS       int
	// UntilQuiet ends a desktop_wait step once the screen is quiet
	// (ADR-20261215080439 amendment 11).
	UntilQuiet bool
	// ADR-20261124075005 amendment 9: an element action's Ref and
	// ElementAction, a tree's Scope.
	Ref           int
	ElementAction string
	Scope         string
	// Steps are a desktop_steps action's steps (ADR-20261124075005
	// amendment 23).
	Steps []SandboxDesktopStep
}

// SandboxDesktopStep is one step of a desktop_steps action, relayed as
// agentd sent it.
type SandboxDesktopStep struct {
	Kind, Text, Direction string
	Desktop               *SandboxDesktopAction
}

// SandboxActionDone is a browser action's end as vmmd reports it.
type SandboxActionDone struct {
	ActionID        string
	ExitCode        int
	Output          []byte
	TimedOut        bool
	Truncated       bool
	Error           string
	ScreenshotBytes int64
	// PDFBytes is the size of a pdf action's PDF vmmd kept, or 0.
	PDFBytes int64
}

// SandboxTaskDone is a sandbox task's end as vmmd reports it.
type SandboxTaskDone struct {
	ExitCode  int
	Output    []byte
	TimedOut  bool
	Truncated bool
	Error     string
}

// network is the mode the session boots with.
func (a SandboxAdmission) network() string {
	if a.Network == "" {
		return api.SandboxNetworkNone
	}
	return a.Network
}

// SandboxSpec is the machine vmmd boots for one session.
type SandboxSpec struct {
	Instance        string
	SandboxID       string
	AccountID       string
	Plan            api.Plan
	BaseKey         string
	LayerKey        string
	VCPU            int
	MemSizeMiB      int
	CPUMillicores   int
	QuietPauseAfter time.Duration
	Network         string
	WorkspaceKey    string
	ImageKey        string
	StartCmd        string
	ReadyCmd        string
	ReadyTimeout    time.Duration
	// Browser has vmmd start the sandbox browser as the session's commands,
	// and makes the warm snapshot the browser shape's (ADR-20261116182615).
	Browser bool
	// BrowserProfile is the browser's profile (ADR-20261128180713 §2).
	BrowserProfile *SandboxBrowserProfile
	// BrowserRecording records the browser (ADR-20261201081510 §1).
	BrowserRecording *SandboxBrowserRecording
	// EgressProxyID and EgressProxySealed are the session's customer
	// egress proxy (ADR-20261202083459 §1).
	EgressProxyID     string
	EgressProxySealed []byte
	// CredentialsSealed and CredentialsSet are the session's brokered
	// credentials (ADR-20261208174206 §6).
	CredentialsSealed []byte
	CredentialsSet    string
	// DedicatedEgressIP is the account's dedicated egress address on the
	// session's node (ADR-20261220090000 §5); invalid for every other
	// session.
	DedicatedEgressIP netip.Addr
	// Locale is the browser's locale, timezone and location
	// (ADR-20261204171327 §3).
	Locale api.SandboxLocaleSettings
	// Device is the browser's viewport and user agent
	// (ADR-20261205144118 §3).
	Device api.SandboxDeviceSettings
	// CaptureBodies keeps bodies in the browser's network capture
	// (ADR-20261206083500 §3).
	CaptureBodies bool
	// PaymentFrames lets the browser's agents type into payment providers'
	// frames (ADR-20261128180713 §4).
	PaymentFrames bool
	// SignedRequests has the browser sign its requests (ADR-20261226130000).
	SignedRequests bool
	// Dialogs is how the browser answers its pages' JavaScript dialogs
	// (ADR-20261206152828 §2); "" is auto.
	Dialogs string
	// RequestRules is the browser's effective request rule list as JSON
	// (ADR-20261214102716 §3); nil for none.
	RequestRules []byte
	// Docker starts a Docker Engine in the session before it is ready
	// (ADR-20261207161113 §3).
	Docker bool
	// PrivateDomains are the private names the guest resolves
	// (ADR-20261223130000 §2).
	PrivateDomains []string
	// Task is the session's sandbox task, if it is one.
	Task *SandboxTask
	// EgressAllow and EgressDeny are the session's domain policy.
	EgressAllow  []string
	EgressDeny   []string
	WebDomainLog bool
	TrafficLog   bool
	// See SandboxAdmission.
	UploadReport                      bool
	UploadLimitBytes, UploadSentBytes int64
	// Snapshot restores the session from a warm snapshot of the same drives,
	// machine and network mode (ADR-20261027090013 §12).
	Snapshot *AgentRunSnapshot
	// SessionCapture marks Snapshot as the session's own pause capture
	// (ADR-20261122132055 §2).
	SessionCapture bool
	// ForkedFrom is the source of a fork restored from its fork capture.
	ForkedFrom string
	// DiskOnly boots that capture's disk without its memory.
	DiskOnly bool
	// Volume is the session's workspace volume.
	Volume SandboxVolume
	// NamedVolumes are the session's named volumes.
	NamedVolumes []SandboxNamedVolume
	// Persistent: vmmd keeps the VM for a reattach when the stream is lost;
	// Reattach takes over such a VM instead of booting one
	// (ADR-20261122132055 §7).
	Persistent bool
	Reattach   bool
}

// detachable reports whether a's VM outlives a lost stream for a reattach:
// a persistent session's without a task, and with SandboxEphemeralDetach an
// ephemeral one's without a task.
func (r *AgentRunner) detachable(a SandboxAdmission) bool {
	return (a.Persistent || r.cfg.SandboxEphemeralDetach) && a.Task == nil
}

// SandboxControl is a request agentd sends a live session's VM: a freeze,
// a close, an answer to a workspace persist (ADR-20261027090013 step 7), or
// a browser action (ADR-20261117065818 §2).
type SandboxControl struct {
	Op              SandboxOp
	PersistGrant    *SandboxPersistGrant
	PersistRecorded *SandboxPersistRecorded
	Action          *SandboxAction
	// CaptureID names a pause's capture (ADR-20261122132055 §2).
	CaptureID string
	// RequireNoSessionEnv makes a fork a checkpoint capture, refused
	// while the session's environment holds variables (ADR-20261209094558 §1.2).
	RequireNoSessionEnv bool
	// DeltaBaseKey is a pause's delta base: the mem key of the session's
	// previous capture (memory delta amendment), or empty.
	DeltaBaseKey string
	// CutCalls makes a pause end the calls in flight instead of being
	// refused while one runs (ADR-20261224160500).
	CutCalls bool
	// DiskOnly asks a pause for the disk without the memory
	// (ADR-20261224185300).
	DiskOnly bool
	// Network is a live network update (ADR-20261210094342 §3).
	Network *SandboxNetworkUpdate
}

// SandboxNetworkUpdate is a running session's new domain policy and
// credentials (ADR-20261210094342 §3); it replaces both whole.
type SandboxNetworkUpdate struct {
	Revision          int64
	EgressAllow       []string
	EgressDeny        []string
	CredentialsSealed []byte
	CredentialsSet    string
	// UploadReport and UploadLimitBytes replace the start's
	// (ADR-20270101090000 §3).
	UploadReport     bool
	UploadLimitBytes int64
}

// SandboxNetworkApplied is vmmd's answer to a network update: Error is empty
// when the VM runs Revision.
type SandboxNetworkApplied struct {
	Revision int64
	Error    string
}

// SandboxOp is what a SandboxControl asks.
type SandboxOp int

const (
	SandboxOpFreeze SandboxOp = iota + 1
	SandboxOpClose
	SandboxOpPersistGrant
	SandboxOpPersistRecorded
	SandboxOpAction
	SandboxOpPause
	// SandboxOpFork takes a fork capture CaptureID of the running session
	// (ADR-20261122132055 §3).
	SandboxOpFork
	// SandboxOpNetwork applies a live network update (ADR-20261210094342).
	SandboxOpNetwork
	// SandboxOpVolumeVersion asks for a version of every named volume the
	// session writes now (ADR-20261209094558 §2.3).
	SandboxOpVolumeVersion
)

// SandboxFreeze and SandboxClose are the controls without a payload.
var (
	SandboxFreeze = SandboxControl{Op: SandboxOpFreeze}
	SandboxClose  = SandboxControl{Op: SandboxOpClose}
)

// SandboxBrowserProfile is a browser session's profile (ADR-20261128180713
// §2): where its current archive is and the sealed key that opens it (none
// for a profile never saved), how the session holds it, and at most how
// much is unpacked.
type SandboxBrowserProfile struct {
	ProfileID  string
	Mode       string
	StorageKey string
	SealedKey  []byte
	MaxBytes   int64
	// OwnerID is the profile's owner namespace, an organization's for an
	// org profile (ADR-20261203195815 §1); empty is the session's account.
	OwnerID string
	// Kind is "desktop" for a desktop profile (ADR-20261124075005
	// amendment 10), empty for a browser profile.
	Kind string
}

// SandboxBrowserRecording is a browser session's recording
// (ADR-20261201081510 §1): MaxBytes is what it may still store; a new VM
// continues it at FirstSegment and OffsetMS.
type SandboxBrowserRecording struct {
	MaxBytes     int64
	FirstSegment int
	OffsetMS     int64
}

// Persist kinds: what a persist writes.
const (
	SandboxPersistWorkspace        = ""
	SandboxPersistBrowserProfile   = "browser_profile"
	SandboxPersistBrowserRecording = "browser_recording"
)

// SandboxPersistRequest is vmmd's request for room for one persist: a
// workspace, a browser profile save or a recording segment (kind).
type SandboxPersistRequest struct {
	RequestID string
	Kind      string
	// Segment is a browser_recording persist's segment.
	Segment *SandboxRecordingSegment
}

// SandboxRecordingSegment is one closed recording segment
// (ADR-20261201081510 §4).
type SandboxRecordingSegment struct {
	N         int
	StartMS   int64
	EndMS     int64
	Frames    int
	Bytes     int64
	Truncated bool
}

// SandboxPersistGrant is agentd's answer to a persist request: a reserved
// snapshot, or Refusal, a problem as JSON.
type SandboxPersistGrant struct {
	RequestID       string
	SnapshotID      string
	StorageKey      string
	MaxBytes        int64
	ExpiresAtUnixMs int64
	Refusal         []byte
	// SealRecipient is the public key a recording segment is encrypted to.
	SealRecipient string
}

// SandboxPersistDone is vmmd's report of a written archive, or Failed.
type SandboxPersistDone struct {
	RequestID     string
	SnapshotID    string
	Bytes         int64
	SHA256        string
	Failed        bool
	UnpackedBytes *int64
	// SealedKey is a browser profile save's sealed crashcrypt key.
	SealedKey []byte
	// Sealed: a recording segment was encrypted to the grant's SealRecipient.
	Sealed bool
}

// SandboxPersistRecorded is agentd's record of a written archive.
type SandboxPersistRecorded struct {
	RequestID string
	Recorded  bool
}

// SandboxActivity is vmmd's report of a session's calls.
type SandboxActivity struct {
	CallsInFlight int
	LastCallEnded time.Time
}

// SandboxHooks observe a live session. Booted runs once; the others as vmmd
// reports them. A hook's error ends the session.
type SandboxHooks struct {
	Booted        func(ctx context.Context, b SandboxBooted) error
	Activity      func(ctx context.Context, a SandboxActivity) error
	Frozen        func(ctx context.Context) error
	FreezeRefused func(ctx context.Context, reason string) error
	Thawed        func(ctx context.Context) error
	// PersistRequested and PersistDone relay a persist's events: a
	// workspace's, a browser profile save's or a recording segment's.
	PersistRequested func(ctx context.Context, r SandboxPersistRequest) error
	PersistDone      func(ctx context.Context, d SandboxPersistDone) error
	// Usage relays vmmd's cumulative usage of the session VM
	// (ADR-20261027090013 step 11).
	Usage func(ctx context.Context, u AgentRunUsage) error
	// TaskDone relays a sandbox task's end (ADR-20261116182615 §3).
	TaskDone func(ctx context.Context, d SandboxTaskDone) error
	// ActionDone relays a browser action's end (ADR-20261117065818 §2).
	ActionDone func(ctx context.Context, d SandboxActionDone) error
	// WebDomains relays vmmd's domain log (ADR-20261117091026 §4).
	WebDomains func(ctx context.Context, d []SandboxWebDomain) error
	// Traffic relays the session's traffic as vmmd sent it.
	Traffic func(ctx context.Context, t *vmmdpb.RunSandboxTraffic) error
	// Upload relays what the session has sent to the internet.
	Upload func(ctx context.Context, u *vmmdpb.RunSandboxUpload) error
	// Paused and PauseRefused relay vmmd's answers to a pause
	// (ADR-20261122132055 §2); the stream ends cleanly after Paused.
	Paused       func(ctx context.Context, p SandboxPaused) error
	PauseRefused func(ctx context.Context, reason string) error
	// Forked and ForkRefused relay vmmd's answers to a fork
	// (ADR-20261122132055 §3); the session runs on after either.
	Forked      func(ctx context.Context, f SandboxForked) error
	ForkRefused func(ctx context.Context, reason string) error
	// Evacuate asks the session's owner to move it off its node
	// (ADR-20261122132055 §7): the node is leaving the pool, or its vmmd is
	// stopping. It runs at most once per reason.
	Evacuate func(ctx context.Context, reason string) error
	// VolumeBackup relays a backup of the session's volume taken while it
	// runs (ADR-20261122132055 §4).
	VolumeBackup func(ctx context.Context, b SandboxVolumeBackup) error
	// NetworkApplied relays vmmd's answer to a network update
	// (ADR-20261210094342 §3).
	NetworkApplied func(ctx context.Context, a SandboxNetworkApplied) error
}

type sandboxVMMClient interface {
	RunSandbox(context.Context, SandboxSpec, SandboxHooks, <-chan SandboxControl) error
}

// sandboxRouter is the VMMRouter surface sessions use.
type sandboxRouter interface {
	RunSandbox(ctx context.Context, nodeID string, spec SandboxSpec, hooks SandboxHooks, control <-chan SandboxControl) error
}

// placeVolume points a session with a volume at the node holding its newest
// copy (ADR-20261122132055 §4). Once that node left the pool, its copy and
// the backups only it held are gone: vmmd restores the newest stored backup
// instead of waiting for an upload that will never land.
func (r *AgentRunner) placeVolume(ctx context.Context, a *SandboxAdmission, req *Request) {
	if a.Volume.GB == 0 || a.Volume.NodeID == "" {
		return
	}
	if known, _ := r.poolNodeState(ctx, a.Volume.NodeID); !known {
		if a.Volume.BackupID != a.Volume.StoredBackupID {
			slog.Default().Warn("sched: sandbox volume node left the pool; restoring the newest stored backup",
				"sandbox_id", a.SandboxID, "node", a.Volume.NodeID, "backup_id", a.Volume.BackupID,
				"stored_backup_id", a.Volume.StoredBackupID)
		}
		a.Volume.BackupID = a.Volume.StoredBackupID
		return
	}
	if len(req.PreferredNodeIDs) == 0 {
		req.PreferredNodeIDs = []string{a.Volume.NodeID}
	}
}

// SandboxInstanceID names a session's VM; the session ID is a UUID.
func SandboxInstanceID(sandboxID string) string { return "sandbox-" + sandboxID }

// SandboxesEnabled reports whether this runner boots sandbox sessions.
func (r *AgentRunner) SandboxesEnabled() bool { return r != nil && r.cfg.SandboxLayerKey != "" }

// RunSandbox admits one session, boots it on the chosen node's vmmd, and
// keeps it until close, ctx's end or a broken stream, then releases the
// reservation. placed runs once the reservation is held, before the boot;
// its error ends the session unbooted. A clean close returns nil.
func (r *AgentRunner) RunSandbox(ctx context.Context, a SandboxAdmission, placed func(AgentRunPlacement) error, hooks SandboxHooks, control <-chan SandboxControl) error {
	if r.cfg.SandboxLayerKey == "" {
		return ErrAgentRunsDisabled
	}
	if a.Reattach != nil && !a.Persistent && r.detachable(a) {
		// An ephemeral session reattaches as a persistent one does; the
		// admission's checks name persistence for it.
		a.ephemeralReattach = true
	}
	if err := a.validate(); err != nil {
		return err
	}
	if booted := hooks.Booted; booted != nil {
		// Every path echoes the base, so agentd knows this schedd booted it.
		hooks.Booted = func(ctx context.Context, b SandboxBooted) error {
			b.Base = a.Base
			return booted(ctx, b)
		}
	}
	if a.Reattach != nil {
		// A reattach boots nothing: the running VM keeps its base, even one
		// this schedd no longer enables.
		return r.reattachSandbox(ctx, a, placed, hooks, control)
	}
	baseKey, err := r.sandboxBaseKey(a)
	if err != nil {
		return err
	}
	req := Request{Instance: SandboxInstanceID(a.SandboxID), Plan: a.Plan, RAMMB: a.RAMMB, VCPU: a.VCPU, CPUMillicores: a.CPUMillicores, Sandbox: true}
	if a.Base != "" {
		// Bases are node-local: only the nodes that stage one boot it.
		req.basePool = r.basePool
	}
	if a.large() {
		// ADR-20261122132055 §5: large shapes run only on the nodes that
		// declare them; with none, the session is refused for capacity and
		// queues as any session no node can place.
		req.agentPool = r.largePool
		if len(r.largePool) == 0 {
			return api.NewProblem(503, api.CodeCapacity, "No node for this shape",
				fmt.Sprintf("no agent-pool node takes sessions above %d MB or %d vCPU", api.SandboxLargeShapeRAMMB, api.SandboxLargeShapeVCPU))
		}
	}
	if a.Resume != nil && a.Resume.NodeID != "" {
		// The capture's node has it in its cache; any node restores it from
		// the shared store (ADR-20261122132055 §2). A draining node still
		// holds a node-only capture while it uploads: the resume waits for
		// the upload rather than cold-booting (§7).
		req.PreferredNodeIDs = a.Resume.preferredNodes()
		if a.Resume.RequireNode && a.Resume.Fork {
			if _, active := r.poolNodeState(ctx, a.Resume.NodeID); !active {
				// A fork pinned to its capture's node has no capture
				// anywhere else yet: refuse it, and agentd waits for the
				// upload instead of booting a fork without its source's
				// memory.
				return api.NewProblem(503, api.CodeCapacity, "Capture node unavailable",
					"the fork's capture is only on node "+a.Resume.NodeID+", which is not taking sessions")
			}
		} else if a.Resume.RequireNode {
			switch known, active := r.poolNodeState(ctx, a.Resume.NodeID); {
			case !known:
				// The node is gone and its capture with it: the session
				// resumes cold wherever there is room.
				resume := *a.Resume
				resume.RequireNode = false
				a.Resume = &resume
			case !active:
				// A drain or a vmmd restart: the capture is still there,
				// so the resume waits for the node rather than resume cold
				// and drop it.
				return errCaptureNodeUnavailable(a.Resume.NodeID)
			}
		}
		if a.Resume.RequireNode {
			// As a mere preference that node would lose to an idler one, and
			// the session be refused with room to spare.
			req.captureNodeID = a.Resume.NodeID
		}
	}
	r.placeWarmSnapshot(a, baseKey, &req)
	r.placeVolume(ctx, &a, &req)
	dedicated, err := r.placeStaticEgress(ctx, &a, &req)
	if err != nil {
		return err
	}
	placement, release, err := r.admitWithVolumes(ctx, a, req)
	if err != nil && req.captureNodeID != "" && isCapacityProblem(err) {
		// The node is full, unhealthy or out of CPU: take it only if no
		// other node is a better place, as for any session.
		req.captureNodeID = ""
		placement, release, err = r.admitWithVolumes(ctx, a, req)
	}
	if err != nil {
		return err
	}
	if a.Resume != nil && a.Resume.RequireNode && placement.NodeID != a.Resume.NodeID {
		// Only that node holds the capture until its upload lands
		// (ADR-20261122132055 §2); refused before placed records a node
		// that will never run the session.
		release()
		return errCaptureNodeUnavailable(a.Resume.NodeID)
	}
	capturing := false
	defer func() {
		if !capturing {
			release()
		}
	}()
	if placed != nil {
		if err := placed(placement); err != nil {
			return err
		}
	}
	router, ok := r.router.(sandboxRouter)
	if !ok {
		return api.NewProblem(501, api.CodeNotImplemented, "Sandbox sessions unavailable", "the vmmd router does not support sandbox sessions")
	}
	spec := SandboxSpec{Instance: placement.Instance, SandboxID: a.SandboxID, AccountID: a.AccountID, Plan: a.Plan,
		BaseKey: baseKey, LayerKey: r.cfg.SandboxLayerKey, VCPU: a.VCPU, MemSizeMiB: a.RAMMB,
		CPUMillicores: a.CPUMillicores, QuietPauseAfter: api.QuietPauseAfterMillis * time.Millisecond, Network: a.network(),
		WorkspaceKey: a.WorkspaceKey, ImageKey: a.ImageKey, StartCmd: a.StartCmd, ReadyCmd: a.ReadyCmd, ReadyTimeout: a.ReadyTimeout,
		Browser: a.Browser, BrowserProfile: a.BrowserProfile, BrowserRecording: a.BrowserRecording, Task: a.Task,
		EgressAllow: a.EgressAllow, EgressDeny: a.EgressDeny, WebDomainLog: a.WebDomainLog, TrafficLog: a.TrafficLog,
		UploadReport: a.UploadReport, UploadLimitBytes: a.UploadLimitBytes, UploadSentBytes: a.UploadSentBytes, Volume: a.Volume, NamedVolumes: a.NamedVolumes,
		EgressProxyID: a.EgressProxyID, EgressProxySealed: a.EgressProxySealed, Locale: a.Locale, Device: a.Device,
		CredentialsSealed: a.CredentialsSealed, CredentialsSet: a.CredentialsSet,
		CaptureBodies: a.CaptureBodies, PaymentFrames: a.PaymentFrames, SignedRequests: a.SignedRequests, Dialogs: a.Dialogs, RequestRules: a.RequestRules, Docker: a.Docker, PrivateDomains: a.PrivateDomains, Persistent: r.detachable(a),
		DedicatedEgressIP: dedicated[placement.NodeID]}
	if a.Resume != nil {
		snap := a.Resume.Snapshot
		spec.Snapshot, spec.SessionCapture, spec.DiskOnly = &snap, true, a.Resume.DiskOnly
		if a.Resume.Fork {
			spec.ForkedFrom = a.Resume.ForkedFrom
		}
		// A resumed session is never a warm capture's proof, and its capture
		// is not the warm cache's to drop.
		return r.runResumedSandbox(ctx, router, placement, spec, hooks, control)
	}
	shape := r.sandboxShape(placement.NodeID, spec)
	// A warm snapshot has no volume drives, so vmmd cold-boots a session
	// with one whatever snapshot it is given. Offering it the shape's
	// snapshot would read that cold boot as a failed restore and drop a
	// good snapshot for every other session.
	held := shape
	if a.takesWarmSnapshot() {
		spec.Snapshot, held = r.sessionSandboxSnapshot(ctx, shape, spec)
	}
	var method string
	captured := false
	booted := hooks.Booted
	hooks.Booted = func(ctx context.Context, b SandboxBooted) error {
		method = b.Method
		if booted != nil {
			if err := booted(ctx, b); err != nil {
				return err
			}
		}
		// The boot proves the shape boots. A session that takes no warm
		// snapshot, or was offered one that did not restore, leaves the
		// capture to its end.
		if a.takesWarmSnapshot() && spec.Snapshot == nil && method == vmmdpb.WakeMethod_WAKE_COLD_BOOT.String() {
			captured = r.captureBootedSandbox(ctx, placement.NodeID, shape, spec)
		}
		return nil
	}
	err = r.runSandboxWatched(ctx, router, placement.NodeID, spec, hooks, control)
	if spec.Snapshot != nil && method != "" && method != vmmdpb.WakeMethod_WAKE_RESTORE.String() {
		r.dropSandboxSnapshot(ctx, held, spec.Snapshot)
	}
	if err != nil {
		return fmt.Errorf("sched: sandbox %s on node %s: %w", a.SandboxID, placement.NodeID, err)
	}
	// A session that cold-booted and ended cleanly proves the shape boots;
	// its capture runs under the session's reservation, which it releases. So
	// does a Docker session that restored the snapshot without Docker. One
	// session captures once: not again if its boot already did.
	proven := method == vmmdpb.WakeMethod_WAKE_COLD_BOOT.String() || method != "" && held != shape
	if !a.PinnedTemplateBuild && proven && !captured {
		if target, claimed := r.claimSessionCapture(ctx, shape, spec); claimed {
			capturing = true
			go r.captureSandbox(context.WithoutCancel(ctx), placement, spec, target, release)
		}
	}
	return nil
}

// runResumedSandbox runs a session restored from its pause capture.
func (r *AgentRunner) runResumedSandbox(ctx context.Context, router sandboxRouter, placement AgentRunPlacement, spec SandboxSpec,
	hooks SandboxHooks, control <-chan SandboxControl) error {
	if err := r.runSandboxWatched(ctx, router, placement.NodeID, spec, hooks, control); err != nil {
		return fmt.Errorf("sched: sandbox %s on node %s: %w", spec.SandboxID, placement.NodeID, err)
	}
	return nil
}

// sandboxBaseKey is the drive0 a session boots: the agent base, or the
// platform base its Base names. A base goes only with a preset session's
// own drives: never an image, a template or the sandbox browser, which
// runs on the agent base.
func (r *AgentRunner) sandboxBaseKey(a SandboxAdmission) (string, error) {
	if a.Base == "" {
		return r.cfg.BaseKey, nil
	}
	key, ok := r.cfg.SandboxBases[a.Base]
	switch {
	case !ok || key == "":
		return "", &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox base %q is not enabled on this schedd", a.Base)}
	case len(r.basePool) == 0:
		return "", &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox base %q has no node that stages it", a.Base)}
	case a.ImageKey != "" || a.Browser:
		return "", &AgentRunInvalidError{Reason: "a sandbox base goes with a preset session, without an image, template or browser"}
	case (a.StartCmd != "" || a.ReadyCmd != "") && !storagekey.IsSandboxDesktopBase(key):
		// Only the desktop's commands (agentd's constants) run on a base,
		// after the boot or restore (ADR-20261124075005 amendment 2).
		return "", &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox base %q runs no start or ready commands", a.Base)}
	}
	return key, nil
}

func (a SandboxAdmission) validate() error {
	idx := a.Plan.PlanIndex()
	// An ephemeral session's plan caps are the operator's hot
	// sandbox_ephemeral_shape, which apid checks (ADR-20261128180407 §3);
	// schedd holds it to the policy's bounds.
	ramMax := max(api.AgentRunRAMMBMax[idx], api.SandboxEphemeralRAMMBBound)
	vcpuMax := max(api.AgentRunVCPUMax[idx], api.SandboxEphemeralVCPUBound)
	if a.Persistent {
		ramMax, vcpuMax = api.SandboxPersistentRAMMBMax[idx], api.SandboxPersistentVCPUMax[idx]
	}
	switch {
	case a.Resume != nil && (!a.Persistent && !a.Resume.Fork || a.WorkspaceKey != "" || a.Task != nil || a.Resume.Snapshot.StorageKey == "" ||
		a.Resume.RequireNode && a.Resume.NodeID == ""):
		return &AgentRunInvalidError{Reason: "only a persistent session or a fork resumes, from its capture and without a workspace archive or task"}
	case a.Volume.GB < 0 || a.Volume.GB > 0 && (!a.Persistent && !a.fork() || a.Task != nil || a.WorkspaceKey != "" || a.Volume.GB > api.SandboxVolumeMaxGB[idx]) ||
		a.Volume.GB == 0 && (a.Volume.BackupID != "" || a.Volume.BackupEvery != 0 || a.Volume.SourceSandboxID != "") ||
		a.Volume.SourceSandboxID != "" && (!a.fork() || a.Volume.BackupID == "") || !a.Persistent && a.Volume.BackupEvery != 0:
		return &AgentRunInvalidError{Reason: fmt.Sprintf("a %d GB volume is not a persistent session's or a fork's within the %s plan", a.Volume.GB, a.Plan)}
	case a.Reattach != nil && (!a.Persistent && !a.ephemeralReattach || a.Resume != nil || a.Reattach.NodeID == "" ||
		a.Reattach.Instance != SandboxInstanceID(a.SandboxID)):
		return &AgentRunInvalidError{Reason: "only a running persistent session reattaches, to its own instance on its node"}
	case a.Persistent && api.SandboxPersistentMax[idx] == 0:
		return &AgentRunInvalidError{Reason: fmt.Sprintf("the %s plan has no persistent sessions", a.Plan)}
	case a.SandboxID == "" || a.AccountID == "" || !a.Plan.Valid() || api.SandboxMaxLifetimeSec[idx] == 0:
		return &AgentRunInvalidError{Reason: "sandbox needs a session, an account and a plan with sessions"}
	case a.RAMMB < api.AgentRunRAMMBMin || a.RAMMB > ramMax || a.RAMMB%api.AgentRunRAMMBMin != 0:
		return &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox RAM %d MB is outside the %s plan", a.RAMMB, a.Plan)}
	case a.VCPU < 1 || a.VCPU > vcpuMax || a.CPUMillicores < 1:
		return &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox vCPU %d is outside the %s plan", a.VCPU, a.Plan)}
	case a.network() != api.SandboxNetworkNone && a.network() != api.SandboxNetworkRegistries && a.network() != api.SandboxNetworkWeb:
		return &AgentRunInvalidError{Reason: fmt.Sprintf("sandbox network mode %q is not supported", a.Network)}
	case a.PinnedTemplateBuild && !storagekey.IsSandboxTemplateLayer(a.ImageKey):
		return &AgentRunInvalidError{Reason: "a pinned build needs a sandbox template image"}
	case a.Browser && (a.ImageKey != "" || a.StartCmd != "" || a.ReadyCmd != ""):
		return &AgentRunInvalidError{Reason: "the sandbox browser goes with a preset session, without commands of its own"}
	}
	return nil
}

// large reports a session above the shape every agent-pool node takes
// (ADR-20261122132055 §5).
func (a SandboxAdmission) large() bool {
	return a.RAMMB > api.SandboxLargeShapeRAMMB || a.VCPU > api.SandboxLargeShapeVCPU
}

// fork reports a session that starts from another session's fork capture.
func (a SandboxAdmission) fork() bool { return a.Resume != nil && a.Resume.Fork }

// RunSandbox routes one session to its node's vmmd.
// DeleteSandboxVolume removes a session's workspace volume from one node's
// vmmd (ADR-20261122132055 §4) and reports whether it held one.
func (r *AgentRunner) DeleteSandboxVolume(ctx context.Context, nodeID, accountID, sandboxID string) (bool, error) {
	router, ok := r.router.(sandboxVolumeRouter)
	if !ok {
		return false, api.NewProblem(501, api.CodeNotImplemented, "Sandbox volumes unavailable", "the vmmd router does not support sandbox volumes")
	}
	return router.DeleteSandboxVolume(ctx, nodeID, accountID, sandboxID)
}

type sandboxVolumeRouter interface {
	DeleteSandboxVolume(ctx context.Context, nodeID, accountID, sandboxID string) (bool, error)
}

type sandboxVolumeClient interface {
	DeleteSandboxVolume(ctx context.Context, accountID, sandboxID string) (bool, error)
}

// DeleteSandboxVolume asks nodeID's vmmd to remove a session's volume.
func (r *VMMRouter) DeleteSandboxVolume(ctx context.Context, nodeID, accountID, sandboxID string) (bool, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return false, err
	}
	volumes, ok := cli.(sandboxVolumeClient)
	if !ok {
		return false, api.NewProblem(501, api.CodeNotImplemented, "Sandbox volumes unavailable", "vmmd client does not support sandbox volumes")
	}
	return volumes.DeleteSandboxVolume(ctx, accountID, sandboxID)
}

// DeleteSandboxVolume removes a session's volume from this vmmd's node.
func (c *VMMClient) DeleteSandboxVolume(ctx context.Context, accountID, sandboxID string) (bool, error) {
	if c == nil || c.cli == nil {
		return false, errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.DeleteSandboxVolume(wire.WithCorrelationOutgoing(ctx, fields),
		&vmmdpb.DeleteSandboxVolumeRequest{AccountId: accountID, SandboxId: sandboxID})
	if err != nil {
		return false, liftErr(err)
	}
	return resp.GetDeleted(), nil
}

// ErrNoVolumeWriteNode: no node of the agent pool takes work now.
var ErrNoVolumeWriteNode = errors.New("sched: no agent-pool node takes volume writes now")

// SandboxVolumeWrite is uploaded files to write into a new version of a
// named volume (ADR-20261228053000 §3).
type SandboxVolumeWrite struct {
	// PreferredNodeID held the volume last.
	PreferredNodeID string
	// NodeIDs, when set, are the only nodes asked, in this order
	// (PlaceSandboxVolumeWrite).
	NodeIDs []string
	Request *vmmdpb.WriteSandboxVolumeFilesRequest
}

type sandboxVolumeWriteRouter interface {
	WriteSandboxVolumeFiles(ctx context.Context, nodeID string, req *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error)
}

type sandboxVolumeWriteClient interface {
	WriteSandboxVolumeFiles(ctx context.Context, req *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error)
}

// ErrVolumeWriteBusy: the node writes another volume's files now.
var ErrVolumeWriteBusy = errors.New("sched: the node is writing another volume's files")

// volumeWriteNodesMax is how many nodes a placed volume write may ask: each
// may reach the account's volumes meanwhile.
const volumeWriteNodesMax = 3

// PlaceSandboxVolumeWrite is the nodes a volume write is to ask: the preferred
// one while it takes work, then others of the pool, picked anew each time so
// that a write tried again reaches nodes the last try did not.
func (r *AgentRunner) PlaceSandboxVolumeWrite(ctx context.Context, preferred string) ([]string, error) {
	nodes := r.volumeWriteNodes(ctx, preferred)
	if len(nodes) == 0 {
		return nil, ErrNoVolumeWriteNode
	}
	others := nodes
	if nodes[0].ID == preferred {
		others = nodes[1:]
	}
	rand.Shuffle(len(others), func(i, j int) { others[i], others[j] = others[j], others[i] })
	var ids []string
	for _, n := range nodes[:min(len(nodes), volumeWriteNodesMax)] {
		ids = append(ids, n.ID)
	}
	return ids, nil
}

// volumeWriteNodes is the agent pool, the preferred node first.
func (r *AgentRunner) volumeWriteNodes(ctx context.Context, preferred string) []state.ComputeNode {
	nodes := agentPoolNodes(r.engine.activeNodesForCPU(ctx), r.pool)
	slices.SortStableFunc(nodes, func(a, b state.ComputeNode) int {
		switch preferred {
		case a.ID:
			return -1
		case b.ID:
			return 1
		}
		return 0
	})
	return nodes
}

// placedVolumeNodes is those of the pool a write was placed on.
func placedVolumeNodes(pool []state.ComputeNode, ids []string) []state.ComputeNode {
	var out []state.ComputeNode
	for _, id := range ids {
		if i := slices.IndexFunc(pool, func(n state.ComputeNode) bool { return n.ID == id }); i >= 0 {
			out = append(out, pool[i])
		}
	}
	return out
}

// WriteSandboxVolumeFiles has the preferred node store the version, or the
// first of the pool's that can. A busy one is passed over, and one that does
// not answer has at most half the time left while others are untried. When
// none could, the busy ones are asked again until ctx ends.
func (r *AgentRunner) WriteSandboxVolumeFiles(ctx context.Context, w SandboxVolumeWrite) (string, *vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	router, ok := r.router.(sandboxVolumeWriteRouter)
	if !ok {
		return "", nil, api.NewProblem(501, api.CodeNotImplemented, "Sandbox volumes unavailable", "the vmmd router does not support sandbox volumes")
	}
	nodes := r.volumeWriteNodes(ctx, w.PreferredNodeID)
	if len(w.NodeIDs) > 0 {
		nodes = placedVolumeNodes(nodes, w.NodeIDs)
	}
	err := ErrNoVolumeWriteNode
	for {
		var busy []state.ComputeNode
		for i, n := range nodes {
			var resp *vmmdpb.WriteSandboxVolumeFilesResponse
			if resp, err = writeVolumeFilesOn(ctx, router, n.ID, w.Request, i == len(nodes)-1); err == nil {
				return n.ID, resp, nil
			}
			if errors.Is(err, ErrVolumeWriteBusy) {
				busy = append(busy, n)
			}
			if ctx.Err() != nil {
				return "", nil, err
			}
		}
		if len(busy) == 0 {
			return "", nil, err
		}
		nodes = busy
		select {
		case <-ctx.Done():
			return "", nil, err
		case <-time.After(volumeWriteBusyPause):
		}
	}
}

// volumeWriteBusyPause is between two rounds of asking busy nodes.
const volumeWriteBusyPause = time.Second

func writeVolumeFilesOn(ctx context.Context, router sandboxVolumeWriteRouter, nodeID string, req *vmmdpb.WriteSandboxVolumeFilesRequest, last bool) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	if deadline, ok := ctx.Deadline(); ok && !last {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Until(deadline)/2)
		defer cancel()
	}
	return router.WriteSandboxVolumeFiles(ctx, nodeID, req)
}

// WriteSandboxVolumeFiles asks nodeID's vmmd to store the version.
func (r *VMMRouter) WriteSandboxVolumeFiles(ctx context.Context, nodeID string, req *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	volumes, ok := cli.(sandboxVolumeWriteClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented, "Sandbox volumes unavailable", "vmmd client does not support sandbox volumes")
	}
	return volumes.WriteSandboxVolumeFiles(ctx, req)
}

// WriteSandboxVolumeFiles stores the version on this vmmd's node.
func (c *VMMClient) WriteSandboxVolumeFiles(ctx context.Context, req *vmmdpb.WriteSandboxVolumeFilesRequest) (*vmmdpb.WriteSandboxVolumeFilesResponse, error) {
	if c == nil || c.cli == nil {
		return nil, errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.WriteSandboxVolumeFiles(wire.WithCorrelationOutgoing(ctx, fields), req)
	if status.Code(err) == codes.ResourceExhausted {
		return nil, errors.Join(ErrVolumeWriteBusy, liftErr(err))
	}
	if err != nil {
		return nil, liftErr(err)
	}
	return resp, nil
}

func (r *VMMRouter) RunSandbox(ctx context.Context, nodeID string, spec SandboxSpec, hooks SandboxHooks, control <-chan SandboxControl) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	sandboxClient, ok := cli.(sandboxVMMClient)
	if !ok {
		return api.NewProblem(501, api.CodeNotImplemented, "Sandbox sessions unavailable", "vmmd client does not support sandbox sessions")
	}
	return sandboxClient.RunSandbox(ctx, spec, hooks, control)
}

// RunSandbox boots one session VM on vmmd and relays control and reports
// until close or the stream's end; vmmd destroys the VM then.
func (c *VMMClient) RunSandbox(ctx context.Context, spec SandboxSpec, hooks SandboxHooks, control <-chan SandboxControl) error {
	if c == nil || c.cli == nil {
		return errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	streamCtx, stop := context.WithCancel(wire.WithCorrelationOutgoing(ctx, fields))
	defer stop()
	stream, err := c.cli.RunSandbox(streamCtx)
	if err != nil {
		return liftErr(err)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Start{Start: &vmmdpb.RunSandboxStart{
		Instance: spec.Instance, SandboxId: spec.SandboxID, AccountId: spec.AccountID, Plan: string(spec.Plan),
		BaseKey: spec.BaseKey, LayerKey: spec.LayerKey, VcpuCount: int32(spec.VCPU), MemSizeMib: int32(spec.MemSizeMiB),
		CpuMillicores: int32(spec.CPUMillicores), QuietPauseAfterMs: spec.QuietPauseAfter.Milliseconds(), NetworkMode: spec.Network,
		WorkspaceKey: spec.WorkspaceKey, ImageKey: spec.ImageKey, StartCmd: spec.StartCmd, ReadyCmd: spec.ReadyCmd,
		ReadyTimeoutMs: spec.ReadyTimeout.Milliseconds(), Snapshot: snapshotToProto(spec.Snapshot), Browser: spec.Browser,
		BrowserProfile: browserProfileToVMMProto(spec.BrowserProfile),
		Recording:      browserRecordingToVMMProto(spec.BrowserRecording),
		EgressProxyId:  spec.EgressProxyID, EgressProxySealed: spec.EgressProxySealed,
		CredentialsSealed: spec.CredentialsSealed, CredentialsSet: spec.CredentialsSet,
		DedicatedEgressIp:     addrString(spec.DedicatedEgressIP),
		Locale:                sandboxLocaleToVMMProto(spec.Locale),
		Device:                sandboxDeviceToVMMProto(spec.Device),
		BrowserCaptureBodies:  spec.Browser && spec.CaptureBodies,
		BrowserPaymentFrames:  spec.Browser && spec.PaymentFrames,
		BrowserSignedRequests: spec.Browser && spec.SignedRequests,
		BrowserDialogs:        sandboxDialogsForVMM(spec),
		BrowserRequestRules:   sandboxRequestRulesForVMM(spec),
		Docker:                spec.Docker,
		PrivateDomains:        spec.PrivateDomains,
		Task:                  sandboxTaskToProto(spec.Task),
		EgressAllow:           spec.EgressAllow, EgressDeny: spec.EgressDeny, WebDomainLog: spec.WebDomainLog, TrafficLog: spec.TrafficLog,
		UploadReport: spec.UploadReport, UploadLimitBytes: spec.UploadLimitBytes, UploadSentBytes: spec.UploadSentBytes,
		SessionCapture: spec.SessionCapture, ForkedFrom: spec.ForkedFrom, DiskOnly: spec.DiskOnly,
		VolumeGb:       int32(spec.Volume.GB), //nolint:gosec // G115: bounded by the plan's volume cap.
		VolumeBackupId: spec.Volume.BackupID, VolumeBackupIntervalMs: spec.Volume.BackupEvery.Milliseconds(),
		VolumeSourceSandboxId: spec.Volume.SourceSandboxID,
		NamedVolumes:          namedVolumesToVMMProto(spec.NamedVolumes),
		Detachable:            spec.Persistent, Reattach: spec.Reattach,
	}}}); err != nil {
		return liftErr(err)
	}
	closed := make(chan struct{})
	go func() {
		closing := false
		for {
			select {
			case <-streamCtx.Done():
				return
			case req, ok := <-control:
				if !ok {
					return
				}
				// After close only a persist's answers go on: vmmd saves a
				// browser profile before it ends the stream
				// (ADR-20261128180713 §2).
				if closing && req.Op != SandboxOpPersistGrant && req.Op != SandboxOpPersistRecorded {
					continue
				}
				msg := sandboxControlFrame(req)
				if msg == nil {
					continue
				}
				if stream.Send(msg) != nil {
					return
				}
				if req == SandboxClose {
					closing = true
					close(closed)
				}
			}
		}
	}()
	var paused bool
	hooks = withPausedMark(hooks, &paused)
	var booted bool
	hooks = withBootedMark(hooks, &booted)
	err = receiveSandbox(streamCtx, stream, hooks)
	if booted && status.Code(err) == codes.NotFound {
		return ErrSandboxVMEnded
	}
	select {
	case <-closed:
		if errors.Is(err, io.EOF) {
			return nil
		}
	default:
	}
	// vmmd ends the stream after paused: the VM is captured and gone
	// (ADR-20261122132055 §2).
	if paused && errors.Is(err, io.EOF) {
		return nil
	}
	if errors.Is(err, io.EOF) {
		return errors.New("sched: sandbox stream ended before close")
	}
	return err
}

func receiveSandbox(ctx context.Context, stream vmmdpb.Vmmd_RunSandboxClient, hooks SandboxHooks) error {
	call := func(hook func(context.Context) error) error {
		if hook == nil {
			return nil
		}
		return hook(ctx)
	}
	for {
		event, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return io.EOF
		}
		if err != nil {
			return liftErr(err)
		}
		switch {
		case event.GetBooted() != nil:
			if hooks.Booted != nil {
				b := event.GetBooted()
				err = hooks.Booted(ctx, SandboxBooted{Method: b.GetMethod().String(), BootMs: b.GetBootMs(), Actions: b.GetActions(), EgressPolicy: b.GetEgressPolicy(),
					EgressProxy: b.GetEgressProxy(), Reattached: b.GetReattached(), CredentialBroker: b.GetCredentialBroker(),
					NetworkUpdate: b.GetNetworkUpdate(), CredentialsUpdate: b.GetCredentialsUpdate(), IPv6: b.GetIpv6(), UploadLimit: b.GetUploadLimit()})
			}
		case event.GetActivity() != nil:
			if hooks.Activity != nil {
				a := SandboxActivity{CallsInFlight: int(event.GetActivity().GetCallsInFlight())}
				if ms := event.GetActivity().GetLastCallEndedUnixMs(); ms > 0 {
					a.LastCallEnded = time.UnixMilli(ms)
				}
				err = hooks.Activity(ctx, a)
			}
		case event.GetFrozen() != nil:
			err = call(hooks.Frozen)
		case event.GetFreezeRefused() != nil:
			if hooks.FreezeRefused != nil {
				err = hooks.FreezeRefused(ctx, event.GetFreezeRefused().GetReason())
			}
		case event.GetThawed() != nil:
			err = call(hooks.Thawed)
		case event.GetPersistRequested() != nil:
			if hooks.PersistRequested != nil {
				err = hooks.PersistRequested(ctx, persistRequestFromVMMProto(event.GetPersistRequested()))
			}
		case event.GetPersistDone() != nil:
			if hooks.PersistDone != nil {
				d := event.GetPersistDone()
				err = hooks.PersistDone(ctx, SandboxPersistDone{RequestID: d.GetRequestId(), SnapshotID: d.GetSnapshotId(),
					Bytes: d.GetBytes(), SHA256: d.GetSha256(), Failed: d.GetFailed(), SealedKey: d.GetSealedKey(), UnpackedBytes: d.UnpackedBytes, Sealed: d.GetSealed()})
			}
		case event.GetUsage() != nil:
			if hooks.Usage != nil {
				err = hooks.Usage(ctx, agentRunUsageFromProto(event.GetUsage()))
			}
		case event.GetTaskDone() != nil:
			if hooks.TaskDone != nil {
				d := event.GetTaskDone()
				err = hooks.TaskDone(ctx, SandboxTaskDone{ExitCode: int(d.GetExitCode()), Output: d.GetOutput(), TimedOut: d.GetTimedOut(),
					Truncated: d.GetTruncated(), Error: d.GetError()})
			}
		case event.GetActionDone() != nil:
			if hooks.ActionDone != nil {
				d := event.GetActionDone()
				err = hooks.ActionDone(ctx, SandboxActionDone{ActionID: d.GetActionId(), ExitCode: int(d.GetExitCode()), Output: d.GetOutput(),
					TimedOut: d.GetTimedOut(), Truncated: d.GetTruncated(), Error: d.GetError(), ScreenshotBytes: d.GetScreenshotBytes(),
					PDFBytes: d.GetPdfBytes()})
			}
		case event.GetWebDomains() != nil:
			if hooks.WebDomains != nil {
				err = hooks.WebDomains(ctx, sandboxWebDomainsFromProto(event.GetWebDomains()))
			}
		case event.GetTraffic() != nil:
			if hooks.Traffic != nil {
				err = hooks.Traffic(ctx, event.GetTraffic())
			}
		case event.GetUpload() != nil:
			if hooks.Upload != nil {
				err = hooks.Upload(ctx, event.GetUpload())
			}
		case event.GetPaused() != nil:
			if hooks.Paused != nil {
				p := event.GetPaused()
				s := p.GetSnapshot()
				err = hooks.Paused(ctx, SandboxPaused{Snapshot: AgentRunSnapshot{StorageKey: s.GetStorageKey(),
					VMStateStorageKey: s.GetVmstateStorageKey(), FCVersion: s.GetFcVersion(), MemBytes: s.GetMemBytes()},
					VMStateBytes: p.GetVmstateBytes(), PauseMs: p.GetPauseMs(), HasBacking: p.GetHasBacking(),
					VolumeBackupID: p.GetVolumeBackupId(), DeltaBaseKey: p.GetDeltaBaseKey(), DiskOnly: p.GetDiskOnly()})
			}
		case event.GetVolumeBackup() != nil:
			if hooks.VolumeBackup != nil {
				b := event.GetVolumeBackup()
				err = hooks.VolumeBackup(ctx, SandboxVolumeBackup{ID: b.GetBackupId(), SizeBytes: b.GetSizeBytes(),
					DataChunks: int(b.GetDataChunks()), UploadedBytes: b.GetUploadedBytes(), BackupMs: b.GetBackupMs(),
					Incremental: b.GetIncremental(), NamedVolumeID: b.GetNamedVolumeId(), Final: b.GetFinal(), Requested: b.GetRequested(),
					Pause: b.GetPause()})
			}
		case event.GetPauseRefused() != nil:
			if hooks.PauseRefused != nil {
				err = hooks.PauseRefused(ctx, event.GetPauseRefused().GetReason())
			}
		case event.GetForked() != nil:
			if hooks.Forked != nil {
				f := event.GetForked()
				s := f.GetSnapshot()
				var named []SandboxForkVolumeVersion
				for _, v := range f.GetNamedVersions() {
					named = append(named, SandboxForkVolumeVersion{VolumeID: v.GetVolumeId(), VersionID: v.GetVersionId()})
				}
				err = hooks.Forked(ctx, SandboxForked{Snapshot: AgentRunSnapshot{StorageKey: s.GetStorageKey(),
					VMStateStorageKey: s.GetVmstateStorageKey(), FCVersion: s.GetFcVersion(), MemBytes: s.GetMemBytes()},
					VMStateBytes: f.GetVmstateBytes(), ForkMs: f.GetForkMs(), HasBacking: f.GetHasBacking(),
					VolumeBackupID: f.GetVolumeBackupId(), SessionEnvChecked: f.GetSessionEnvChecked(), NamedVersions: named})
			}
		case event.GetForkRefused() != nil:
			if hooks.ForkRefused != nil {
				err = hooks.ForkRefused(ctx, event.GetForkRefused().GetReason())
			}
		case event.GetEvacuate() != nil:
			if hooks.Evacuate != nil {
				err = hooks.Evacuate(ctx, event.GetEvacuate().GetReason())
			}
		case event.GetNetworkApplied() != nil:
			if hooks.NetworkApplied != nil {
				a := event.GetNetworkApplied()
				err = hooks.NetworkApplied(ctx, SandboxNetworkApplied{Revision: a.GetRevision(), Error: a.GetError()})
			}
		default:
			return errors.New("sched: sandbox stream returned an empty event")
		}
		if err != nil {
			return err
		}
	}
}

// sandboxControlFrame is the vmmd frame for one control, or nil for one
// without a payload it needs.
func sandboxControlFrame(req SandboxControl) *vmmdpb.RunSandboxRequest {
	switch req.Op {
	case SandboxOpFreeze:
		return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Freeze{Freeze: &vmmdpb.RunSandboxFreeze{}}}
	case SandboxOpClose:
		return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}
	case SandboxOpPersistGrant:
		if g := req.PersistGrant; g != nil {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_PersistGrant{PersistGrant: &vmmdpb.RunSandboxPersistGrant{
				RequestId: g.RequestID, SnapshotId: g.SnapshotID, StorageKey: g.StorageKey, MaxBytes: g.MaxBytes,
				ExpiresAtUnixMs: g.ExpiresAtUnixMs, Refusal: g.Refusal, SealRecipient: g.SealRecipient}}}
		}
	case SandboxOpPersistRecorded:
		if r := req.PersistRecorded; r != nil {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_PersistRecorded{PersistRecorded: &vmmdpb.RunSandboxPersistRecorded{
				RequestId: r.RequestID, Recorded: r.Recorded}}}
		}
	case SandboxOpPause:
		if req.CaptureID != "" {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Pause{Pause: &vmmdpb.RunSandboxPause{CaptureId: req.CaptureID, DeltaBaseKey: req.DeltaBaseKey,
				CutCalls: req.CutCalls, DiskOnly: req.DiskOnly}}}
		}
	case SandboxOpFork:
		if req.CaptureID != "" {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Fork{Fork: &vmmdpb.RunSandboxFork{CaptureId: req.CaptureID,
				RequireNoSessionEnv: req.RequireNoSessionEnv}}}
		}
	case SandboxOpNetwork:
		if n := req.Network; n != nil {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Network{Network: &vmmdpb.RunSandboxNetwork{
				Revision: n.Revision, EgressAllow: n.EgressAllow, EgressDeny: n.EgressDeny,
				CredentialsSealed: n.CredentialsSealed, CredentialsSet: n.CredentialsSet,
				UploadReport: n.UploadReport, UploadLimitBytes: n.UploadLimitBytes}}}
		}
	case SandboxOpVolumeVersion:
		return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_VolumeVersion{VolumeVersion: &vmmdpb.RunSandboxVolumeVersion{}}}
	case SandboxOpAction:
		if a := req.Action; a != nil {
			return &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Action{Action: &vmmdpb.RunSandboxAction{
				ActionId: a.ID, Kind: a.Kind, Url: a.URL, Ref: int32(a.Ref), Text: a.Text, Submit: a.Submit, Key: a.Key,
				Direction: a.Direction, MaxChars: int32(a.MaxChars), TimeoutMs: a.Timeout.Milliseconds(), MaxOutputBytes: a.MaxOutputBytes,
				Screenshot: a.Screenshot, Values: a.Values, WaitFor: a.WaitFor, WaitMs: a.WaitMS, Paths: a.Paths, Tab: int32(a.Tab),
				Desktop: desktopActionToVMMD(a.Desktop), McpTool: a.MCPTool, McpArguments: a.MCPArguments,
				Capture: sandboxCaptureToVMMProto(a.Capture), Dialog: sandboxDialogToVMMProto(a.Dialog),
				StorageState: sandboxStorageStateToVMMProto(a.StorageState), Exec: sandboxExecToVMMProto(a.Exec),
				FullPage: a.FullPage, Pdf: a.PDF, ExtractSelector: a.ExtractSelector, RequestRules: a.RequestRules, Selector: a.Form.Selector, Button: a.Button,
				ClickCount: int32(a.Form.ClickCount), ToRef: int32(a.Form.ToRef), ToSelector: a.Form.ToSelector, //nolint:gosec // G115: validated by apid.
				Checked: a.Form.Checked}}}
		}
	}
	return nil
}

// withPausedMark sets *paused once vmmd reports the pause, so the stream's
// end after it is clean.
func withPausedMark(hooks SandboxHooks, paused *bool) SandboxHooks {
	inner := hooks.Paused
	hooks.Paused = func(ctx context.Context, p SandboxPaused) error {
		*paused = true
		if inner != nil {
			return inner(ctx, p)
		}
		return nil
	}
	return hooks
}

// withBootedMark notes that vmmd reported the session's VM booted: a
// NotFound after it means the VM is gone, not that the start named something
// the node does not have.
func withBootedMark(hooks SandboxHooks, booted *bool) SandboxHooks {
	inner := hooks.Booted
	hooks.Booted = func(ctx context.Context, b SandboxBooted) error {
		*booted = true
		if inner != nil {
			return inner(ctx, b)
		}
		return nil
	}
	return hooks
}

func sandboxWebDomainsFromProto(f *vmmdpb.RunSandboxWebDomains) []SandboxWebDomain {
	out := make([]SandboxWebDomain, 0, len(f.GetDomains()))
	for _, d := range f.GetDomains() {
		out = append(out, SandboxWebDomain{Domain: d.GetDomain(), Refused: d.GetRefused(), At: time.UnixMilli(d.GetAtUnixMs())})
	}
	return out
}

func sandboxTaskToProto(t *SandboxTask) *vmmdpb.RunSandboxTask {
	if t == nil {
		return nil
	}
	return &vmmdpb.RunSandboxTask{Kind: t.Kind, Url: t.URL, MaxChars: int32(t.MaxChars), TimeoutMs: t.Timeout.Milliseconds(),
		MaxOutputBytes: t.MaxOutputBytes}
}

// poolNodeState reports whether the node is still one of this pool's, and
// whether it takes work now. A node the store cannot read now counts as
// known and inactive: only a node that is gone is given up on.
func (r *AgentRunner) poolNodeState(ctx context.Context, nodeID string) (known, active bool) {
	n, ok := r.engine.breakerNode(ctx, nodeID)
	if !ok {
		if _, err := r.engine.store.ComputeNodeByID(ctx, nodeID); err != nil && !errors.Is(err, state.ErrNotFound) {
			return true, false
		}
		return false, false
	}
	if !r.pool[n.ID] && !r.pool[n.Name] {
		return false, false
	}
	return true, n.Active
}

// errCaptureNodeUnavailable refuses a resume whose capture only its node
// holds while that node cannot take it; the resume is retried.
func errCaptureNodeUnavailable(nodeID string) error {
	return api.NewProblem(503, api.CodeCapacity, "Capture node busy",
		"the paused session's capture is only on node "+nodeID+", which cannot take it now")
}

func browserRecordingToVMMProto(r *SandboxBrowserRecording) *vmmdpb.RunSandboxRecording {
	if r == nil {
		return nil
	}
	return &vmmdpb.RunSandboxRecording{MaxBytes: r.MaxBytes, FirstSegment: int32(r.FirstSegment), OffsetMs: r.OffsetMS} //nolint:gosec // G115: at most 999999.
}

func persistRequestFromVMMProto(p *vmmdpb.RunSandboxPersistRequested) SandboxPersistRequest {
	r := SandboxPersistRequest{RequestID: p.GetRequestId(), Kind: p.GetKind()}
	if g := p.GetSegment(); g != nil {
		r.Segment = &SandboxRecordingSegment{N: int(g.GetN()), StartMS: g.GetStartMs(), EndMS: g.GetEndMs(), Frames: int(g.GetFrames()),
			Bytes: g.GetBytes(), Truncated: g.GetTruncated()}
	}
	return r
}

// sandboxLocaleToVMMProto is a browser's settings on vmmd's start, nil
// when none is set.
func sandboxLocaleToVMMProto(l api.SandboxLocaleSettings) *vmmdpb.RunSandboxLocale {
	if l.IsZero() {
		return nil
	}
	out := &vmmdpb.RunSandboxLocale{Locale: l.Locale, Timezone: l.Timezone}
	if l.Geo != nil {
		out.HasGeo, out.Latitude, out.Longitude, out.AccuracyM = true, l.Geo.Latitude, l.Geo.Longitude, int32(l.Geo.Accuracy) //nolint:gosec // G115: at most 100000.
	}
	return out
}

// sandboxDeviceToVMMProto is a browser's device on vmmd's start, nil when
// none is set (ADR-20261205144118 §3).
func sandboxDeviceToVMMProto(d api.SandboxDeviceSettings) *vmmdpb.RunSandboxDevice {
	if d.IsZero() {
		return nil
	}
	out := &vmmdpb.RunSandboxDevice{UserAgent: d.UserAgent}
	if v := d.Viewport; v != nil {
		out.HasViewport, out.Width, out.Height, out.Scale, out.Mobile = true, int32(v.Width), int32(v.Height), v.Scale, v.Mobile //nolint:gosec // G115: at most 3840.
	}
	return out
}

// sandboxStorageStateToVMMProto is a storage state action's workspace file
// for vmmd (ADR-20261206194509 §2), nil for other kinds.
func sandboxStorageStateToVMMProto(s *api.SandboxBrowserStorageState) *vmmdpb.RunSandboxStorageState {
	if s == nil {
		return nil
	}
	return &vmmdpb.RunSandboxStorageState{Path: s.Path, Remove: s.Remove}
}

// sandboxDialogToVMMProto is an action's answer to a JavaScript dialog on
// vmmd's action (ADR-20261206152828 §3), nil when it carries none.
func sandboxDialogToVMMProto(d *api.SandboxBrowserDialogAnswer) *vmmdpb.RunSandboxDialogAnswer {
	if d == nil {
		return nil
	}
	return &vmmdpb.RunSandboxDialogAnswer{Accept: d.Accept, Text: d.Text}
}

// sandboxExecToVMMProto is an exec session action's fields on vmmd's
// stream (ADR-20261207200000 §2), nil when the action is not one.
func sandboxExecToVMMProto(e *api.SandboxExecAction) *vmmdpb.RunSandboxExecAction {
	if e == nil {
		return nil
	}
	return &vmmdpb.RunSandboxExecAction{Argv: e.Argv, Shell: e.Shell, Workdir: e.Workdir, Env: e.Env,
		TimeoutS: int32(e.TimeoutS), Path: e.Path, Content: e.Content, Mode: e.Mode, Depth: int32(e.Depth)} //nolint:gosec // G115: validated by apid and vmmd.
}

// sandboxRequestRulesForVMM is a browser session's request rules for vmmd
// (ADR-20261214102716 §3), nil for any other session.
func sandboxRequestRulesForVMM(spec SandboxSpec) []byte {
	if !spec.Browser {
		return nil
	}
	return spec.RequestRules
}

// sandboxDialogsForVMM is a browser session's dialog policy for vmmd
// (ADR-20261206152828 §2), "" for any other session.
func sandboxDialogsForVMM(spec SandboxSpec) string {
	if !spec.Browser {
		return ""
	}
	return spec.Dialogs
}

// sandboxCaptureToVMMProto is a capture read's fields on vmmd's action
// (ADR-20261206083500 §4), nil when the action is not one.
func sandboxCaptureToVMMProto(c *api.SandboxBrowserCapture) *vmmdpb.RunSandboxCaptureRead {
	if c == nil {
		return nil
	}
	return &vmmdpb.RunSandboxCaptureRead{Limit: int32(c.Limit), After: c.After, UrlContains: c.URLContains, //nolint:gosec // G115: at most SandboxBrowserCaptureReadMax.
		ErrorsOnly: c.ErrorsOnly, Level: c.Level, Entry: c.Entry, Path: c.Path}
}

func browserProfileToVMMProto(p *SandboxBrowserProfile) *vmmdpb.RunSandboxBrowserProfile {
	if p == nil {
		return nil
	}
	return &vmmdpb.RunSandboxBrowserProfile{ProfileId: p.ProfileID, Mode: p.Mode, StorageKey: p.StorageKey, SealedKey: p.SealedKey,
		MaxBytes: p.MaxBytes, Kind: p.Kind, OwnerId: p.OwnerID}
}

// desktopActionToVMMD is a desktop action's fields on vmmd's stream, or nil
// for a browser action.
func desktopActionToVMMD(d *SandboxDesktopAction) *vmmdpb.RunSandboxDesktopAction {
	if d == nil {
		return nil
	}
	out := &vmmdpb.RunSandboxDesktopAction{X: int32(d.X), Y: int32(d.Y), HasPoint: d.HasPoint, ToX: int32(d.ToX), ToY: int32(d.ToY), //nolint:gosec // G115: agentd bounds points to the screen.
		Button: d.Button, Double: d.Double, Triple: d.Triple, Amount: int32(d.Amount), Keys: d.Keys, App: d.App, AppArgs: d.AppArgs, //nolint:gosec // G115: bounded scroll amount.
		Target: d.Target, SettleMs: int32(d.SettleMS), //nolint:gosec // G115: bounded settle wait.
		Ref: int32(d.Ref), ElementAction: d.ElementAction, Scope: d.Scope, UntilQuiet: d.UntilQuiet} //nolint:gosec // G115: agentd bounds the tree ref.
	for _, st := range d.Steps {
		out.Steps = append(out.Steps, &vmmdpb.RunSandboxDesktopStep{Kind: st.Kind, Text: st.Text, Direction: st.Direction,
			Desktop: desktopActionToVMMD(st.Desktop)})
	}
	return out
}
