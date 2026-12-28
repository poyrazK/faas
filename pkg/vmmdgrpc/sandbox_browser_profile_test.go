// adr: 20261128180713 §2 — a read_write browser session's profile save is
// copied by the guest, written sealed to the key agentd reserved with its
// key sealed in the record, and also runs when the session closes; a
// session holding a saved profile boots only once the profile is unpacked
// and the browser restarted on it; a read_only session saves nothing.
package vmmdgrpc_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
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
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// profileVMM is a browser guest that copies, loads and reports hand-backs,
// on a node holding fleet identity.
type profileVMM struct {
	*workspaceVMM
	fleet *agekey.Identity
	mu    sync.Mutex
	argv  [][]string
	// copied is what profile-save prints; {} when empty.
	copied string
	// oldGuest answers like a guest-init older than Request.Area.
	oldGuest bool
	// failLoad fails profile-load, as an image without it does.
	failLoad bool
}

// DialSandboxSession serves the session; an old guest refuses every request
// the way strict decoding refuses an unknown field, as Serve did before
// Area.
func (v *profileVMM) DialSandboxSession(ctx context.Context, instance, sandboxID string) (net.Conn, error) {
	if !v.oldGuest {
		return v.workspaceVMM.DialSandboxSession(ctx, instance, sandboxID)
	}
	host, guest := net.Pipe()
	go func() {
		defer func() { _ = guest.Close() }()
		c := sandboxproto.NewConn(guest)
		if _, _, err := c.Read(ctx); err != nil {
			return
		}
		_ = c.WriteJSON(ctx, sandboxproto.FrameError, sandboxproto.ErrorFrame{Code: sandboxproto.CodeInvalidRequest, Message: "the request is not valid JSON"})
	}()
	return host, nil
}

func newProfileVMM(t *testing.T) *profileVMM {
	t.Helper()
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	return &profileVMM{workspaceVMM: &workspaceVMM{sandboxRunVMM: newSandboxRunVMM()}, fleet: fleet}
}

func (v *profileVMM) RunSandboxTask(_ context.Context, _, _ string, argv []string, _ time.Duration, _ int64) (fcvm.SandboxTaskResult, error) {
	v.mu.Lock()
	v.argv = append(v.argv, argv)
	v.mu.Unlock()
	if slices.Contains(argv, "profile-handback") {
		return fcvm.SandboxTaskResult{Output: []byte(`{"handback":false}`)}, nil
	}
	if slices.Contains(argv, "profile-load") && v.failLoad {
		return fcvm.SandboxTaskResult{ExitCode: 2}, nil
	}
	if slices.Contains(argv, "profile-save") && v.copied != "" {
		return fcvm.SandboxTaskResult{Output: []byte(v.copied)}, nil
	}
	return fcvm.SandboxTaskResult{Output: []byte(`{}`)}, nil
}

func (v *profileVMM) SealBrowserProfileKey(saveID string) (*agekey.Identity, []byte, error) {
	return crashcrypt.NewKey(v.fleet.Recipient(), "browser_profile:"+saveID)
}

func (v *profileVMM) OpenBrowserProfileKey(saveID string, sealed []byte) (*agekey.Identity, error) {
	return crashcrypt.OpenKey([]*agekey.Identity{v.fleet}, "browser_profile:"+saveID, sealed)
}

func (v *profileVMM) commands() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []string
	for _, a := range v.argv {
		if len(a) > 1 && a[1] != "profile-handback" {
			out = append(out, strings.Join(a, " "))
		}
	}
	return out
}

var profileID = uuid.NewString()

func profileKey(saveID string) string {
	return "agents/browser-profiles/acct-1/" + profileID + "/" + saveID + ".tar.gz"
}

func profileStart(mode, key string, sealed []byte) *vmmdpb.RunSandboxRequest {
	start := sandboxRunStart()
	start.GetStart().Browser = true
	start.GetStart().BrowserProfile = &vmmdpb.RunSandboxBrowserProfile{ProfileId: profileID, Mode: mode, MaxBytes: 1 << 20,
		StorageKey: key, SealedKey: sealed}
	return start
}

func openProfileSession(t *testing.T, cli vmmdpb.VmmdClient, start *vmmdpb.RunSandboxRequest) (vmmdpb.Vmmd_RunSandboxClient, *vmmdpb.RunSandboxEvent, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	stream, err := cli.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(start); err != nil {
		t.Fatal(err)
	}
	ev, err := stream.Recv()
	return stream, ev, err
}

// openSaved reads a written save back with the key its record carried.
func openSaved(t *testing.T, vmm *profileVMM, store *memStorage, d *vmmdpb.RunSandboxPersistDone, key string) string {
	t.Helper()
	identity, err := vmm.OpenBrowserProfileKey(d.GetSnapshotId(), d.GetSealedKey())
	if err != nil {
		t.Fatalf("open the recorded key: %v", err)
	}
	r, err := crashcrypt.Backend{Inner: store, Identity: identity}.Get(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBrowserProfileSaveIsSealedAndRecorded(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	cli := newWorkspaceClient(t, vmm, store)
	stream, ev, err := openProfileSession(t, cli, profileStart("read_write", "", nil))
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v", ev, err)
	}
	saveID := uuid.NewString()
	key := profileKey(saveID)
	done := agentdSide(t, stream, &vmmdpb.RunSandboxPersistGrant{SnapshotId: saveID, StorageKey: key, MaxBytes: 1 << 20}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := cli.SaveSandboxBrowserProfile(ctx, &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: "sbx-vm", SandboxId: "sbx-1"})
	if err != nil {
		t.Fatal(err)
	}
	d := <-done
	if resp.GetBytes() != int64(len(workspaceArchive)) || d.GetSnapshotId() != saveID || len(d.GetSealedKey()) == 0 || d.GetFailed() {
		t.Fatalf("save %+v, record %+v", resp, d)
	}
	keys := store.keys()
	if _, plain := keys[key]; plain || len(keys) != 1 || keys[key+crashcrypt.Suffix] == workspaceArchive {
		t.Fatalf("stored %v; want only the sealed archive", keys)
	}
	if got := openSaved(t, vmm, store, d, key); got != workspaceArchive {
		t.Fatalf("sealed archive opens to %q", got)
	}
	if req := vmm.archives[0]; req.Area != sandboxproto.AreaBrowserProfile || req.Path != "save" || req.MaxBytes != 1<<20 {
		t.Fatalf("guest archive request %+v", req)
	}
	if got := vmm.commands(); !slices.Equal(got, []string{"gregale-browser profile-save", "gregale-browser profile-save-clear"}) {
		t.Fatalf("guest commands %v", got)
	}
}

// A copy the load could not unpack (over the plan's profile size or the
// archive entry limit) is refused before any save is reserved.
func TestOversizedProfileCopyIsNotSaved(t *testing.T) {
	maxBytes := int64(api.SandboxBrowserProfileMaxMB[api.PlanPro.PlanIndex()]) << 20
	for _, copied := range []string{
		fmt.Sprintf(`{"bytes":%d,"entries":10}`, maxBytes+1),
		fmt.Sprintf(`{"bytes":10,"entries":%d}`, api.SandboxArchiveEntriesMax+1),
	} {
		store := &memStorage{blob: map[string][]byte{}}
		vmm := newProfileVMM(t)
		vmm.copied = copied
		cli := newWorkspaceClient(t, vmm, store)
		if _, ev, err := openProfileSession(t, cli, profileStart("read_write", "", nil)); err != nil || ev.GetBooted() == nil {
			t.Fatalf("first event = %v, %v", ev, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := cli.SaveSandboxBrowserProfile(ctx, &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: "sbx-vm", SandboxId: "sbx-1"})
		cancel()
		if p, _ := grpcerr.FromStatus(err); p == nil || p.Code != api.CodeSandboxTooLarge {
			t.Fatalf("copy %s: save = %v", copied, err)
		}
		if keys := store.keys(); len(keys) != 0 || len(vmm.archives) != 0 {
			t.Fatalf("copy %s: stored %v, archived %v", copied, keys, vmm.archives)
		}
	}
}

func TestClosingSessionSavesItsProfileFirst(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	cli := newWorkspaceClient(t, vmm, store)
	stream, ev, err := openProfileSession(t, cli, profileStart("read_write", "", nil))
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v", ev, err)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	saveID := uuid.NewString()
	done := agentdSide(t, stream, &vmmdpb.RunSandboxPersistGrant{SnapshotId: saveID, StorageKey: profileKey(saveID), MaxBytes: 1 << 20}, true)
	select {
	case d := <-done:
		if got := openSaved(t, vmm, store, d, profileKey(saveID)); got != workspaceArchive {
			t.Fatalf("saved at close %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the close saved no profile")
	}
}

func TestReadOnlyProfileSavesNothing(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	cli := newWorkspaceClient(t, vmm, store)
	stream, ev, err := openProfileSession(t, cli, profileStart("read_only", "", nil))
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v", ev, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = cli.SaveSandboxBrowserProfile(ctx, &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: "sbx-vm", SandboxId: "sbx-1"})
	if p, _ := grpcerr.FromStatus(err); p == nil || p.Code != api.CodeValidation {
		t.Fatalf("read_only save = %v", err)
	}
	if err := stream.Send(&vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}}); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			break
		}
	}
	if keys := store.keys(); len(keys) != 0 || len(vmm.commands()) != 0 {
		t.Fatalf("a read_only session saved: %v %v", keys, vmm.commands())
	}
}

func TestSessionBootsOnItsSavedProfile(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	saveID := uuid.NewString()
	identity, sealed, err := vmm.SealBrowserProfileKey(saveID)
	if err != nil {
		t.Fatal(err)
	}
	// An organization profile's saves sit under the organization
	// (ADR-20261203195815 §1), which agentd names as the profile's owner.
	org := uuid.NewString()
	orgKey := strings.Replace(profileKey(saveID), "acct-1", org, 1)
	for _, key := range []string{profileKey(saveID), orgKey} {
		if err := (crashcrypt.Backend{Inner: store, Identity: identity, Chunked: true}).Put(context.Background(), key,
			strings.NewReader("a profile archive")); err != nil {
			t.Fatal(err)
		}
	}
	cli := newWorkspaceClient(t, vmm, store)
	otherAccount := strings.Replace(profileKey(saveID), "acct-1", "acct-2", 1)
	for _, tc := range []struct {
		name   string
		key    string
		owner  string
		sealed []byte
		code   codes.Code
	}{
		{"saved profile", profileKey(saveID), "", sealed, codes.OK},
		{"organization profile", orgKey, org, sealed, codes.OK},
		{"organization archive without its owner", orgKey, "", sealed, codes.InvalidArgument},
		{"archive outside the named owner", profileKey(saveID), org, sealed, codes.InvalidArgument},
		{"another account's archive", otherAccount, "", sealed, codes.InvalidArgument},
		{"a key sealed for another save", profileKey(uuid.NewString()), "", sealed, codes.Unavailable},
	} {
		start := profileStart("read_only", tc.key, tc.sealed)
		start.GetStart().GetBrowserProfile().OwnerId = tc.owner
		_, ev, err := openProfileSession(t, cli, start)
		if tc.code == codes.OK {
			if err != nil || ev.GetBooted() == nil {
				t.Fatalf("%s: first event = %v, %v", tc.name, ev, err)
			}
			continue
		}
		if tc.code == codes.InvalidArgument && status.Code(err) != tc.code {
			t.Fatalf("%s: start = %v, want %s", tc.name, err, tc.code)
		}
		if p, _ := grpcerr.FromStatus(err); tc.code != codes.InvalidArgument && (p == nil || p.Code != api.CodeBrowserProfileUnavailable) {
			t.Fatalf("%s: start = %v, want browser_profile_unavailable", tc.name, err)
		}
	}
	if len(vmm.extracted) != 2 || vmm.extracted[0] != "a profile archive" || vmm.extracted[1] != "a profile archive" {
		t.Fatalf("unpacked %q", vmm.extracted)
	}
	if got := vmm.commands(); len(got) != 2 || got[0] != "gregale-browser profile-load" || got[1] != got[0] {
		t.Fatalf("guest commands %v", got)
	}
}

// desktopProfileStart is a desktop session holding a desktop profile
// (ADR-20261124075005 amendment 10).
func desktopProfileStart(mode, key string, sealed []byte) *vmmdpb.RunSandboxRequest {
	start := profileStart(mode, key, sealed)
	start.GetStart().Browser = false
	start.GetStart().BaseKey = storagekey.BaseForArch(storagekey.SandboxDesktopBaseRuntime, "amd64")
	start.GetStart().BrowserProfile.Kind = "desktop"
	return start
}

// A desktop profile loads and saves through gregale-desktop, within the
// plan's desktop profile size, and refuses a session of the other kind.
func TestDesktopProfileUsesTheDesktopHelper(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	saveID := uuid.NewString()
	identity, sealed, err := vmm.SealBrowserProfileKey(saveID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (crashcrypt.Backend{Inner: store, Identity: identity, Chunked: true}).Put(context.Background(), profileKey(saveID),
		strings.NewReader("a home archive")); err != nil {
		t.Fatal(err)
	}
	cli := newWorkspaceClient(t, vmm, store)
	browserOnDesktop := desktopProfileStart("read_only", "", nil)
	browserOnDesktop.GetStart().BrowserProfile.Kind = ""
	desktopOnBrowser := profileStart("read_only", "", nil)
	desktopOnBrowser.GetStart().BrowserProfile.Kind = "desktop"
	badKind := desktopProfileStart("read_only", "", nil)
	badKind.GetStart().BrowserProfile.Kind = "home"
	for name, start := range map[string]*vmmdpb.RunSandboxRequest{
		"a browser profile on a desktop": browserOnDesktop, "a desktop profile on a browser": desktopOnBrowser, "an unknown kind": badKind,
	} {
		if _, _, err := openProfileSession(t, cli, start); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("%s: start = %v, want InvalidArgument", name, err)
		}
	}
	// Over a browser profile's size but within Pro's desktop profile size.
	vmm.copied = fmt.Sprintf(`{"bytes":%d,"entries":10}`, int64(api.SandboxBrowserProfileMaxMB[api.PlanPro.PlanIndex()])<<20+1)
	stream, ev, err := openProfileSession(t, cli, desktopProfileStart("read_write", profileKey(saveID), sealed))
	if err != nil || ev.GetBooted() == nil {
		t.Fatalf("first event = %v, %v", ev, err)
	}
	if len(vmm.extracted) != 1 || vmm.extracted[0] != "a home archive" {
		t.Fatalf("unpacked %q", vmm.extracted)
	}
	next := uuid.NewString()
	done := agentdSide(t, stream, &vmmdpb.RunSandboxPersistGrant{SnapshotId: next, StorageKey: profileKey(next), MaxBytes: 1 << 20}, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := cli.SaveSandboxBrowserProfile(ctx, &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: "sbx-vm", SandboxId: "sbx-1"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	<-done
	want := []string{"gregale-desktop profile-load", "gregale-desktop profile-save", "gregale-desktop profile-save-clear"}
	if got := vmm.commands(); !slices.Equal(got, want) {
		t.Fatalf("guest commands %v, want %v", got, want)
	}
	// Past the plan's desktop profile size, the save is refused.
	vmm.copied = fmt.Sprintf(`{"bytes":%d,"entries":10}`, int64(api.SandboxDesktopProfileMaxMB[api.PlanPro.PlanIndex()])<<20+1)
	_, err = cli.SaveSandboxBrowserProfile(ctx, &vmmdpb.SaveSandboxBrowserProfileRequest{Instance: "sbx-vm", SandboxId: "sbx-1"})
	if p, _ := grpcerr.FromStatus(err); p == nil || p.Code != api.CodeSandboxTooLarge || !strings.Contains(p.Detail, "SandboxDesktopProfileMaxMB") {
		t.Fatalf("an oversized desktop profile save = %v", err)
	}
}

// A desktop image too old for profile-load fails the start as a desktop
// profile problem.
func TestDesktopProfileLoadFailureNamesTheDesktop(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	vmm.failLoad = true
	saveID := uuid.NewString()
	identity, sealed, err := vmm.SealBrowserProfileKey(saveID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (crashcrypt.Backend{Inner: store, Identity: identity, Chunked: true}).Put(context.Background(), profileKey(saveID),
		strings.NewReader("a home archive")); err != nil {
		t.Fatal(err)
	}
	cli := newWorkspaceClient(t, vmm, store)
	_, _, err = openProfileSession(t, cli, desktopProfileStart("read_only", profileKey(saveID), sealed))
	if p, _ := grpcerr.FromStatus(err); p == nil || p.Code != api.CodeDesktopProfileUnavailable {
		t.Fatalf("start = %v, want desktop_profile_unavailable", err)
	}
}

// A guest older than Request.Area refuses the profile's unpack; the session
// does not start, and the problem names the old image rather than an
// invalid request.
func TestOldGuestRefusesProfileLoad(t *testing.T) {
	store := &memStorage{blob: map[string][]byte{}}
	vmm := newProfileVMM(t)
	vmm.oldGuest = true
	saveID := uuid.NewString()
	identity, sealed, err := vmm.SealBrowserProfileKey(saveID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (crashcrypt.Backend{Inner: store, Identity: identity, Chunked: true}).Put(context.Background(), profileKey(saveID),
		strings.NewReader("a profile archive")); err != nil {
		t.Fatal(err)
	}
	cli := newWorkspaceClient(t, vmm, store)
	_, _, err = openProfileSession(t, cli, profileStart("read_only", profileKey(saveID), sealed))
	p, _ := grpcerr.FromStatus(err)
	if p == nil || p.Code != api.CodeBrowserProfileUnavailable || !strings.Contains(p.Detail, "too old") {
		t.Fatalf("start = %v, want browser_profile_unavailable naming the old image", err)
	}
	if len(vmm.extracted) != 0 || len(vmm.commands()) != 0 {
		t.Fatalf("unpacked %q, ran %v", vmm.extracted, vmm.commands())
	}
}
