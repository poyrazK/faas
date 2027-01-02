package vmmdgrpc

// Browser profiles (ADR-20261128180713 §2). A session holding a saved
// profile gets it before it is reported booted: vmmd opens the save's
// sealed key with the fleet identity, unpacks the archive into the guest's
// profile area and has gregale-browser restart Chromium on it. A
// read_write session saves its profile when asked (the data plane's
// browser-profile:save), when a person hands back control in the live view
// and when the session closes: gregale-browser copies the profile into the
// area, agentd reserves the save, and vmmd streams the area's archive,
// sealed with a key of its own, to the reserved key.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	// browserProfileCommandTimeout bounds gregale-browser's profile-save
	// and profile-load, and browserProfileCommandOutput their output.
	browserProfileCommandTimeout = 90 * time.Second
	browserProfileCommandOutput  = 4 << 10
	// browserProfileCloseTimeout bounds the save a close waits for.
	browserProfileCloseTimeout = 2 * time.Minute
	// browserProfileHandbackEvery is how often vmmd asks whether a person
	// handed back control in the live view.
	browserProfileHandbackEvery = 15 * time.Second
	// persistKindBrowserProfile is a profile save's persist kind.
	persistKindBrowserProfile = "browser_profile"
	// browserProfileArchiveSuffix ends a save's storage key; crashcrypt adds
	// its own suffix to the object it writes.
	browserProfileArchiveSuffix = ".tar.gz"
	// sandboxBrowserCmd is the guest's browser helper.
	sandboxBrowserCmd = "gregale-browser"
	// profileKindDesktop is a desktop profile's kind (ADR-20261124075005
	// amendment 10); an empty kind is a browser profile.
	profileKindDesktop = "desktop"
)

// profileTool is the guest helper that loads and saves a session's
// profile, by its kind: gregale-browser copies Chromium's profile,
// gregale-desktop the desktop user's home (ADR-20261124075005 amendment
// 10). Both take the same profile-load, profile-save, profile-save-clear
// and profile-handback commands and use the same guest area.
type profileTool struct {
	cmd     string
	desktop bool
}

func profileToolFor(kind string) profileTool {
	if kind == profileKindDesktop {
		return profileTool{cmd: sandboxDesktopCmd, desktop: true}
	}
	return profileTool{cmd: sandboxBrowserCmd}
}

// what names the profile in problems and logs.
func (t profileTool) what() string {
	if t.desktop {
		return "desktop profile"
	}
	return "browser profile"
}

// problem is an unavailable profile of the tool's kind.
func (t profileTool) problem(status int, detail string) *api.Problem {
	if t.desktop {
		return api.NewProblem(status, api.CodeDesktopProfileUnavailable, "Desktop profile unavailable", detail)
	}
	return browserProfileProblem(status, detail)
}

// maxBytes is the plan's size for a save of the tool's kind, and the
// limit's name.
func (t profileTool) maxBytes(plan api.Plan) (int64, string) {
	if t.desktop {
		return int64(api.SandboxDesktopProfileMaxMB[plan.PlanIndex()]) << 20, "SandboxDesktopProfileMaxMB"
	}
	return int64(api.SandboxBrowserProfileMaxMB[plan.PlanIndex()]) << 20, "SandboxBrowserProfileMaxMB"
}

// browserProfileKeys seals and opens profile save keys; *fcvm.Manager
// implements it.
type browserProfileKeys interface {
	SealBrowserProfileKey(saveID string) (*agekey.Identity, []byte, error)
	OpenBrowserProfileKey(saveID string, sealed []byte) (*agekey.Identity, error)
}

func browserProfileProblem(status int, detail string) *api.Problem {
	return api.NewProblem(status, api.CodeBrowserProfileUnavailable, "Browser profile unavailable", detail)
}

// validBrowserProfile checks a start's profile: its archive, if any, is
// the profile's and sits under its owner, the session's account or, for an
// organization profile, the organization (ADR-20261203195815 §1).
func validBrowserProfile(p *vmmdpb.RunSandboxBrowserProfile, accountID string) error {
	owner := accountID
	if p.GetOwnerId() != "" {
		owner = p.GetOwnerId()
	}
	switch {
	case p == nil:
		return nil
	case uuid.Validate(p.GetProfileId()) != nil:
		return errors.New("browser_profile needs its profile id")
	case p.GetMode() != "read_write" && p.GetMode() != "read_only":
		return errors.New("browser_profile mode must be read_write or read_only")
	case p.GetMaxBytes() < 1 || p.GetMaxBytes() > sandboxproto.MaxArchiveBytes:
		return errors.New("browser_profile needs max_bytes")
	case p.GetKind() != "" && p.GetKind() != profileKindDesktop:
		return errors.New("browser_profile kind must be empty or desktop")
	case p.GetStorageKey() == "":
		return nil
	case owner != accountID && uuid.Validate(owner) != nil:
		return errors.New("browser_profile's owner is not an id")
	case !strings.HasPrefix(p.GetStorageKey(), browserProfilePrefix(owner, p.GetProfileId())) || len(p.GetSealedKey()) == 0:
		return errors.New("browser_profile's archive is not its owner's profile, or has no key")
	}
	_, err := browserProfileSaveID(p.GetStorageKey())
	return err
}

func browserProfilePrefix(accountID, profileID string) string {
	return "agents/browser-profiles/" + accountID + "/" + profileID + "/"
}

// browserProfileSaveID is the save a storage key names, which its sealed
// key is bound to.
func browserProfileSaveID(key string) (string, error) {
	id, ok := strings.CutSuffix(path.Base(key), browserProfileArchiveSuffix)
	if !ok || uuid.Validate(id) != nil {
		return "", errors.New("browser_profile's archive key does not name a save")
	}
	return id, nil
}

// loadBrowserProfile unpacks the session's saved profile into the guest and
// restarts the browser on it. Its problem fails the session's start.
func (s *Server) loadBrowserProfile(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, p *vmmdpb.RunSandboxBrowserProfile) *api.Problem {
	tool := profileToolFor(p.GetKind())
	unavailable := func(detail string) *api.Problem { return tool.problem(http.StatusConflict, detail) }
	keys, ok := s.vmm.(browserProfileKeys)
	sessions, dial := s.vmm.(sandboxSessions)
	if s.sandboxStorage == nil || !ok || !dial || runner == nil {
		return unavailable("this node cannot load " + tool.what() + "s")
	}
	saveID, err := browserProfileSaveID(p.GetStorageKey())
	if err != nil {
		return unavailable(err.Error())
	}
	identity, err := keys.OpenBrowserProfileKey(saveID, p.GetSealedKey())
	if err != nil {
		s.log.Warn("sandbox: open profile key failed", "instance", wake.Instance, "kind", tool.what(), "err", err)
		return unavailable("the " + tool.what() + "'s key could not be opened on this node")
	}
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return unavailable("the session's VM is not running")
	}
	archive, err := crashcrypt.Backend{Inner: s.sandboxStorage, Identity: identity}.Get(ctx, p.GetStorageKey())
	if err != nil {
		s.log.Warn("sandbox: read profile failed", "instance", wake.Instance, "kind", tool.what(), "err", err)
		return unavailable("the " + tool.what() + " could not be read")
	}
	defer func() { _ = archive.Close() }()
	conn, err := dialSessionGuest(ctx, sessions, wake.Instance, wake.SandboxID)
	if err != nil {
		return unavailable("the session's VM is unreachable")
	}
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveExtract, Area: sandboxproto.AreaBrowserProfile, Path: "load",
		MaxBytes: p.GetMaxBytes(), MaxEntries: api.SandboxArchiveEntriesMax}
	if err := uploadArchive(ctx, conn, req, archive); err != nil {
		s.log.Warn("sandbox: unpack profile failed", "instance", wake.Instance, "kind", tool.what(), "err", err)
		if guestPredatesArea(err) {
			return unavailable("this session's VM image is too old to load " + tool.what() + "s; start a new session")
		}
		return unavailable(fmt.Sprintf("the %s could not be unpacked: %s", tool.what(), hydrateCause(err)))
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, []string{tool.cmd, "profile-load"},
		browserProfileCommandTimeout, browserProfileCommandOutput)
	if err != nil || res.ExitCode != 0 {
		s.log.Warn("sandbox: profile load failed", "instance", wake.Instance, "kind", tool.what(), "exit", res.ExitCode, "err", err)
		if tool.desktop {
			return unavailable("the desktop did not start again on the profile; an older desktop image cannot load profiles")
		}
		return unavailable("the browser did not start on the profile")
	}
	return nil
}

// guestPredatesArea reports a guest refusing a request as invalid. vmmd
// builds the profile request itself, so a refusal means guest-init predates
// Request.Area: it decodes requests strictly (sandboxproto.DecodeStrict) and
// refuses the field instead of unpacking the profile into the workspace.
func guestPredatesArea(err error) bool {
	var refused *sandboxproto.GuestError
	return errors.As(err, &refused) && refused.Code == sandboxproto.CodeInvalidRequest
}

// browserProfileCopy is what profile-save prints about its copy.
type browserProfileCopy struct {
	Bytes   int64 `json:"bytes"`
	Entries int   `json:"entries"`
}

// browserProfileCopyTooLarge says why a profile copy is over what a load
// unpacks (the plan's profile size of the tool's kind,
// SandboxArchiveEntriesMax entries), or "": a save the load would refuse
// is never recorded. A copy reported without its counts passes; the
// archive's own cap still bounds it.
func browserProfileCopyTooLarge(output []byte, plan api.Plan, tool profileTool) string {
	var c browserProfileCopy
	if json.Unmarshal(bytes.TrimSpace(output), &c) != nil {
		return ""
	}
	maxBytes, limit := tool.maxBytes(plan)
	switch {
	case c.Bytes > maxBytes:
		return fmt.Sprintf("the %s is %d bytes unpacked, over the plan's %d (%s)", tool.what(), c.Bytes, maxBytes, limit)
	case c.Entries > api.SandboxArchiveEntriesMax:
		return fmt.Sprintf("the %s has %d files and directories, over %d (SandboxArchiveEntriesMax)", tool.what(), c.Entries, api.SandboxArchiveEntriesMax)
	}
	return ""
}

// uploadArchive streams archive into an archive_extract request.
func uploadArchive(ctx context.Context, conn net.Conn, req sandboxproto.Request, archive io.Reader) error {
	client, err := sandboxproto.Start(ctx, conn, req)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stop()
	uploaded := make(chan error, 1)
	go func() { uploaded <- client.Upload(ctx, archive) }()
	_, waitErr := client.Wait(ctx, nil)
	_ = client.Close()
	return errors.Join(waitErr, <-uploaded)
}

// SaveSandboxBrowserProfile saves a read_write browser session's profile
// now.
func (s *Server) SaveSandboxBrowserProfile(ctx context.Context, req *vmmdpb.SaveSandboxBrowserProfileRequest) (*vmmdpb.SaveSandboxBrowserProfileResponse, error) {
	act := s.sandboxActivityFor(req.GetInstance())
	if req.GetInstance() == "" || act == nil || act.sandboxID != req.GetSandboxId() {
		return nil, status.Error(codes.NotFound, "no such sandbox session")
	}
	if act.saveProfile == nil {
		return nil, grpcerr.ToStatus(api.ErrValidation("the session holds no browser or desktop profile read_write"))
	}
	ctx, cancel := context.WithTimeout(ctx, browserProfileCloseTimeout)
	defer cancel()
	if !act.tryBegin(ctx) {
		return nil, status.Error(codes.Unavailable, "the sandbox is pausing; resume it and retry")
	}
	defer func() { act.end(time.Now()) }()
	result, err := act.saveProfile(ctx)
	if err != nil {
		return nil, err
	}
	return &vmmdpb.SaveSandboxBrowserProfileResponse{Bytes: result.Bytes, Sha256: result.SHA256}, nil
}

// saveBrowserProfile writes one save of the session's profile: the guest
// copies it into its area, agentd reserves the save, and the area's archive
// goes sealed to the reserved key. Actions wait while it runs: the copy
// reads the browser's live profile.
func (s *Server) saveBrowserProfile(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, act *sandboxActivity,
	tool profileTool) (sandboxproto.ArchiveResult, error) {
	keys, ok := s.vmm.(browserProfileKeys)
	if s.sandboxStorage == nil || !ok || runner == nil {
		return sandboxproto.ArchiveResult{}, status.Error(codes.Unimplemented, "this vmmd saves no "+tool.what()+"s")
	}
	if err := act.lockActions(ctx); err != nil {
		return sandboxproto.ArchiveResult{}, status.Error(codes.DeadlineExceeded, "another action or profile save is still running; retry")
	}
	defer act.unlockActions()
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if err := s.thawSandbox(ctx, wake.Instance, act); err != nil {
		return sandboxproto.ArchiveResult{}, status.Error(codes.Unavailable, "the sandbox could not be thawed; retry")
	}
	if err := s.prepareGuest(ctx, wake.Instance); err != nil {
		return sandboxproto.ArchiveResult{}, status.Error(codes.Unavailable, "the sandbox is frozen or resuming; retry")
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, []string{tool.cmd, "profile-save"},
		browserProfileCommandTimeout, browserProfileCommandOutput)
	if err != nil || res.ExitCode != 0 {
		s.log.Warn("sandbox: profile copy failed", "instance", wake.Instance, "kind", tool.what(), "exit", res.ExitCode, "err", err)
		return sandboxproto.ArchiveResult{}, grpcerr.ToStatus(tool.problem(http.StatusServiceUnavailable,
			"the "+tool.what()+" could not be copied; save again"))
	}
	if problem := browserProfileCopyTooLarge(res.Output, wake.Plan, tool); problem != "" {
		return sandboxproto.ArchiveResult{}, grpcerr.ToStatus(sandboxproto.Problem(sandboxproto.ErrorFrame{Code: sandboxproto.CodeTooLarge, Message: problem}))
	}
	grant, err := s.persistGrantKind(ctx, act, persistKindBrowserProfile)
	if err != nil {
		return sandboxproto.ArchiveResult{}, err
	}
	identity, sealed, err := keys.SealBrowserProfileKey(grant.GetSnapshotId())
	if err != nil {
		s.persistFailed(ctx, act, grant)
		s.log.Warn("sandbox: seal profile key failed", "instance", wake.Instance, "kind", tool.what(), "err", err)
		return sandboxproto.ArchiveResult{}, grpcerr.ToStatus(tool.problem(http.StatusServiceUnavailable,
			"this node cannot seal "+tool.what()+"s"))
	}
	sealedStore := crashcrypt.Backend{Inner: s.sandboxStorage, Identity: identity, Chunked: true}
	req := sandboxproto.Request{Op: sandboxproto.OpArchiveCreate, Area: sandboxproto.AreaBrowserProfile, Path: "save", MaxBytes: grant.GetMaxBytes()}
	result, err := s.writeGuestArchive(ctx, wake.Instance, wake.SandboxID, req, sealedStore, grant.GetStorageKey())
	// The archived (or failed) copy is a second profile in the guest's
	// memory; it goes now rather than at the next save.
	if _, clearErr := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, []string{tool.cmd, "profile-save-clear"},
		browserProfileCommandTimeout, browserProfileCommandOutput); clearErr != nil {
		s.log.Warn("sandbox: clear the profile copy failed", "instance", wake.Instance, "kind", tool.what(), "err", clearErr)
	}
	if err != nil {
		s.persistFailed(ctx, act, grant)
		return sandboxproto.ArchiveResult{}, err
	}
	if err := s.persistRecordSealed(ctx, act, grant, result, sealed, sealedStore); err != nil {
		return sandboxproto.ArchiveResult{}, err
	}
	s.log.Info("sandbox: profile saved", "instance", wake.Instance, "kind", tool.what(), "bytes", result.Bytes)
	return result, nil
}

// watchHandback saves the profile after a person hands back control in the
// live view (a login likely just happened). It asks the guest every
// browserProfileHandbackEvery while the VM runs; a frozen VM is not woken.
func (s *Server) watchHandback(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, act *sandboxActivity, tool profileTool) {
	tick := time.NewTicker(browserProfileHandbackEvery)
	defer tick.Stop()
	// pending: a hand-back was read (reading clears the guest's marker)
	// but not saved yet, because a pause or another call held the session.
	pending := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-act.done:
			return
		case <-tick.C:
		}
		if act.closing.Load() {
			continue
		}
		if !pending && !s.handedBack(ctx, runner, wake, tool) {
			continue
		}
		pending = true
		if !act.tryBegin(ctx) {
			continue
		}
		pending = false
		saveCtx, cancel := context.WithTimeout(ctx, browserProfileCloseTimeout)
		if _, err := act.saveProfile(saveCtx); err != nil {
			s.log.Warn("sandbox: profile save after hand-back failed", "instance", wake.Instance, "kind", tool.what(), "err", err)
		}
		cancel()
		act.end(time.Now())
	}
}

// handedBack reports whether a person handed back control since it last
// asked, without waking a frozen or quiet-paused VM: a person in the live
// view keeps the guest running, and a hand-back the guest records just
// before a quiet pause is seen at its next wake or saved at close.
func (s *Server) handedBack(ctx context.Context, runner sandboxTaskRunner, wake fcvm.SandboxWakeRequest, tool profileTool) bool {
	if q, ok := s.vmm.(quietReporter); ok && q.QuietPauseReport(wake.Instance).Paused {
		return false
	}
	s.beginActivity(wake.Instance)
	defer s.endActivity(wake.Instance)
	if s.prepareGuest(ctx, wake.Instance) != nil {
		return false
	}
	res, err := runner.RunSandboxTask(ctx, wake.Instance, wake.SandboxID, []string{tool.cmd, "profile-handback"},
		10*time.Second, browserProfileCommandOutput)
	return err == nil && res.ExitCode == 0 && strings.Contains(string(res.Output), `"handback":true`)
}

// persistGrantKind asks agentd for a reservation of kind.
func (s *Server) persistGrantKind(ctx context.Context, act *sandboxActivity, kind string) (*vmmdpb.RunSandboxPersistGrant, error) {
	requestID := uuid.NewString()
	msg, err := act.exchange(ctx, requestID, &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PersistRequested{
		PersistRequested: &vmmdpb.RunSandboxPersistRequested{RequestId: requestID, Kind: kind}}}, sandboxGrantTimeout)
	if err != nil {
		return nil, sandboxExchangeStatus(err)
	}
	return checkPersistGrant(msg, requestID)
}

// persistRecordSealed reports a written profile save with its sealed key
// and waits for agentd's record; a save agentd did not record is deleted.
func (s *Server) persistRecordSealed(ctx context.Context, act *sandboxActivity, grant *vmmdpb.RunSandboxPersistGrant, result sandboxproto.ArchiveResult,
	sealed []byte, store crashcrypt.Backend) error {
	done := &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_PersistDone{PersistDone: &vmmdpb.RunSandboxPersistDone{
		RequestId: grant.GetRequestId(), SnapshotId: grant.GetSnapshotId(), Bytes: result.Bytes, Sha256: result.SHA256, SealedKey: sealed}}}
	msg, err := act.exchange(ctx, grant.GetRequestId(), done, sandboxRecordTimeout)
	if err == nil && msg.GetPersistRecorded().GetRecorded() {
		return nil
	}
	s.deleteArchive(ctx, store, grant.GetStorageKey())
	if err != nil {
		return sandboxExchangeStatus(err)
	}
	return grpcerr.ToStatus(browserProfileProblem(http.StatusServiceUnavailable, "the save could not be recorded; save again"))
}
