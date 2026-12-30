package vmmdgrpc

// A one-call desktop run's output folder (ADR-20261215080439 amendment 8):
// vmmd makes it before the run's first action and, once the model is done,
// copies its files to the artifact store before the desktop is deleted. The
// guest names the files; each is stored under a number, and its size and
// digest are the host's own.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// linkDownloads has the desktop's browser, which downloads to ~/Downloads,
// save into the output folder. An empty ~/Downloads gives way to the link; one
// with files in it stays and fails the command, as downloads would not land in
// the output folder.
const linkDownloads = `out=/workspace/` + api.SandboxDesktopRunFilesDir + `; [ "$(readlink "$HOME/Downloads")" = "$out" ] || ` +
	`{ rmdir "$HOME/Downloads" 2>/dev/null; ln -sT "$out" "$HOME/Downloads"; }`

const (
	runFilesPrepareTimeout = 15 * time.Second
	// partialDownload is the suffix of a file Chromium is still downloading.
	partialDownload = ".crdownload"
	// runFileAttempts bounds the writes of one file.
	runFileAttempts = 2
)

// runFilesCheck is why a desktop_run_files action is refused, or "".
func runFilesCheck(a *vmmdpb.RunSandboxAction, wake fcvm.SandboxWakeRequest) string {
	if !storagekey.IsSandboxDesktopBase(wake.BaseKey) {
		return "a run's files are on a desktop session"
	}
	switch a.GetText() {
	case api.SandboxDesktopRunFilesPrepare, api.SandboxDesktopRunFilesPrepareDownloads, api.SandboxDesktopRunFilesCollect:
		return ""
	}
	return "unknown run files operation"
}

// runFilesAction makes the output folder, or stores what is in it.
func (s *Server) runFilesAction(ctx context.Context, wake fcvm.SandboxWakeRequest, a *vmmdpb.RunSandboxAction) *vmmdpb.RunSandboxEvent {
	var out any = struct{}{}
	var err error
	if a.GetText() == api.SandboxDesktopRunFilesCollect {
		out, err = s.collectRunFiles(ctx, wake, a.GetActionId())
	} else {
		err = s.prepareRunFiles(ctx, wake, a.GetText() == api.SandboxDesktopRunFilesPrepareDownloads)
	}
	if err != nil {
		return actionDone(a.GetActionId(), err.Error())
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return actionDone(a.GetActionId(), "could not encode the run's files")
	}
	return &vmmdpb.RunSandboxEvent{Frame: &vmmdpb.RunSandboxEvent_ActionDone{ActionDone: &vmmdpb.RunSandboxActionDone{
		ActionId: a.GetActionId(), Output: raw}}}
}

// guestCall runs one request on the session's guest.
func (s *Server) guestCall(ctx context.Context, wake fcvm.SandboxWakeRequest, req sandboxproto.Request, out any) error {
	sessions, ok := s.vmm.(sandboxSessions)
	if !ok {
		return errors.New("this node cannot reach sandbox sessions")
	}
	conn, err := sessions.DialSandboxSession(ctx, wake.Instance, wake.SandboxID)
	if err != nil {
		return errors.New("the session's VM did not answer")
	}
	defer func() { _ = conn.Close() }()
	return sandboxproto.Do(ctx, conn, req, func(uint32, []byte) error { return nil }, out)
}

func (s *Server) prepareRunFiles(ctx context.Context, wake fcvm.SandboxWakeRequest, downloads bool) error {
	ctx, cancel := context.WithTimeout(ctx, runFilesPrepareTimeout)
	defer cancel()
	var made struct{}
	// The desktop may start with a workspace that has the folder, from an
	// earlier run (amendment 9): what is in it is not this run's.
	err := s.guestCall(ctx, wake, sandboxproto.Request{Op: sandboxproto.OpFileRemove, Path: api.SandboxDesktopRunFilesDir, Recursive: true}, &made)
	var refused *sandboxproto.GuestError
	if err != nil && (!errors.As(err, &refused) || refused.Code != sandboxproto.CodeNotFound) {
		return guestError(err)
	}
	if err := s.guestCall(ctx, wake, sandboxproto.Request{Op: sandboxproto.OpFileMkdir, Path: api.SandboxDesktopRunFilesDir, Parents: true}, &made); err != nil {
		return guestError(err)
	}
	if !downloads {
		return nil
	}
	var res sandboxproto.ExecResult
	if err := s.guestCall(ctx, wake, sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"sh", "-c", linkDownloads},
		TimeoutMillis: runFilesPrepareTimeout.Milliseconds(), MaxOutputBytes: sandboxproto.MaxOutputBytes}, &res); err != nil {
		return guestError(err)
	}
	if res.ExitCode != 0 {
		return errors.New("the browser's downloads could not be kept with the run's files")
	}
	return nil
}

// collectRunFiles stores the output folder's files, in the order the guest
// lists them, within the plan's size and the run's count. The rest is
// counted as left out.
func (s *Server) collectRunFiles(ctx context.Context, wake fcvm.SandboxWakeRequest, actionID string) (api.SandboxDesktopRunCollected, error) {
	out := api.SandboxDesktopRunCollected{Files: []api.SandboxDesktopRunCollectedFile{}}
	if s.sandboxStorage == nil {
		return out, errors.New("this node stores no files")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxDesktopRunFilesTimeoutSec)*time.Second)
	defer cancel()
	var list sandboxproto.FileList
	err := s.guestCall(ctx, wake, sandboxproto.Request{Op: sandboxproto.OpFileList, Path: api.SandboxDesktopRunFilesDir,
		Depth: sandboxproto.MaxListDepth}, &list)
	var refused *sandboxproto.GuestError
	switch {
	case errors.As(err, &refused) && refused.Code == sandboxproto.CodeNotFound:
		// The run deleted the folder: it leaves no files.
		return out, nil
	case err != nil:
		return out, guestError(err)
	}
	if list.Truncated {
		out.LeftOut++
	}
	left := int64(api.SandboxDesktopRunFilesMaxMB[wake.Plan.PlanIndex()]) << 20
	failed := false
	for _, e := range list.Entries {
		if e.Type == sandboxproto.TypeDir {
			continue
		}
		name, inside := strings.CutPrefix(e.Path, api.SandboxDesktopRunFilesDir+"/")
		if !inside || e.Type != sandboxproto.TypeFile || !api.ValidSandboxDesktopRunFileName(name) || strings.HasSuffix(name, partialDownload) ||
			e.Size < 1 || e.Size > left || len(out.Files) == api.SandboxDesktopRunFilesMax || ctx.Err() != nil {
			out.LeftOut++
			continue
		}
		n := len(out.Files) + 1
		size, sum := s.storeRunFile(ctx, wake, e.Path, storagekey.SandboxRunFile(wake.AccountID, wake.SandboxID, actionID, n), left)
		if size == 0 {
			out.LeftOut++
			failed = true
			continue
		}
		left -= size
		out.Files = append(out.Files, api.SandboxDesktopRunCollectedFile{N: n, Name: name, Size: size, SHA256: sum})
	}
	if failed && len(out.Files) == 0 {
		return out, errors.New("the files could not be stored")
	}
	return out, nil
}

// storeRunFile stores one guest file and answers its size and digest as the
// host counted them, or a zero size when it was not kept.
func (s *Server) storeRunFile(ctx context.Context, wake fcvm.SandboxWakeRequest, path, key string, maxBytes int64) (int64, string) {
	for range runFileAttempts {
		sum := sha256.New()
		if size := s.copyGuestFile(ctx, wake, path, key, maxBytes, "run file", sum); size > 0 {
			return size, "sha256:" + hex.EncodeToString(sum.Sum(nil))
		}
		if ctx.Err() != nil {
			break
		}
	}
	return 0, ""
}
