package sandboxes

// adr: 20261218142233 amendment "a version ships no credentials" — before
// the clean session is frozen into the ready checkpoint, its files are
// searched for credentials. The search runs in the session, so only the few
// files that seem to hold one are read here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// toolSecretDirs are where a session's user and root keep files.
var toolSecretDirs = []string{"/workspace", "/home", "/root"}

const (
	// toolSecretNoTools is toolSecretScript's exit code without the commands
	// it needs.
	toolSecretNoTools = 3
	// toolSecretShown bounds the findings a failed version names.
	toolSecretShown = 3
	// toolSecretScript lists the text files under $4… smaller than $3 512-byte
	// blocks that hold one of $1's strings, one per line, and match $2. The
	// strings come first because BusyBox reads fixed strings several times
	// faster than an expression. It passes installed dependencies, whose test
	// keys are not the publisher's, and git's compressed objects. A file the
	// expression cannot judge is listed too: ScanCredentials decides.
	toolSecretScript = `text=$1 re=$2 blocks=$3; shift 3
for tool in find tr wc; do command -v "$tool" >/dev/null || exit 3; done
printf '%s\n' "$text" | grep -qF -e "$text" || exit 3
LC_ALL=C; export LC_ALL
for dir; do
  [ -d "$dir" ] || continue
  find "$dir" \( -name node_modules -o -name site-packages -o -name dist-packages -o -name .cache -o -name .npm \
    -o -name .nvm -o -name .rustup -o -path '*/.git/objects' -o -path '*/go/pkg/mod' -o -path '*/.cargo/registry' \) -prune \
    -o -type f -size "-$blocks" -exec grep -lF -e "$text" -- {} + 2>/dev/null
done | while IFS= read -r file; do
  [ "$(tr -d '\000' <"$file" | wc -c)" -eq "$(wc -c <"$file")" ] || continue
  grep -qE -e "$re" -- "$file" 2>/dev/null
  [ $? -eq 1 ] || printf '%s\n' "$file"
done
exit 0`
)

// errToolSecretTimeout is a search that ran out of time.
var errToolSecretTimeout = errors.New("the search for credentials ran out of time")

// toolSecretCheck looks for credentials in the clean session's files, which
// are exactly what every call of v would get. checked is false when v failed
// or the session must be asked again after the delay.
func (h *Handler) toolSecretCheck(ctx context.Context, acct state.Account, v *agentstore.SandboxToolVersion) (checked bool, delay time.Duration, err error) {
	sb, err := h.Store.Sandbox(ctx, v.AccountID, v.Progress.CleanSessionID)
	if err != nil {
		return false, 0, err
	}
	findings, problem, err := h.toolSecrets(ctx, sb.ID, h.view(acct, sb, true).Token)
	if errors.Is(err, errToolSecretTimeout) {
		if h.now().Sub(v.CreatedAt) < time.Duration(api.SandboxToolSecretRetrySec)*time.Second {
			return false, h.toolStepWait(v), nil
		}
		failTool(v, api.SandboxToolErrSecretCheck, "could not check the session's files for credentials in time; delete the files the tool does not need")
		return false, 0, nil
	}
	if err != nil {
		if h.Log != nil {
			h.Log.WarnContext(ctx, "sandbox tool secret check", "account_id", v.AccountID, "version_id", v.ID, "sandbox_id", sb.ID, "err", err)
		}
		var remote *api.APIError
		if errors.As(err, &remote) && remote.Problem.Status < http.StatusInternalServerError && remote.Problem.Status != http.StatusTooManyRequests {
			failTool(v, api.SandboxToolErrSecretCheck, "could not check the session's files for credentials")
			// The platform's failure, not the publisher's.
			v.Progress.FailureOutcome = api.SandboxToolCallErrDispatch
			return false, 0, nil
		}
		return false, h.toolStepWait(v), nil
	}
	switch {
	case len(findings) > 0:
		failTool(v, api.SandboxToolErrSecretFound, toolSecretMessage(findings))
		return false, 0, nil
	case problem != "":
		failTool(v, api.SandboxToolErrSecretCheck, "could not check the session's files for credentials: "+problem)
		return false, 0, nil
	}
	return true, 0, nil
}

// toolSecrets returns the credentials in the session's files. problem says
// why the search is not complete, in the publisher's terms.
func (h *Handler) toolSecrets(ctx context.Context, sessionID, token string) (findings []secretscan.Finding, problem string, err error) {
	argv := append([]string{"/bin/sh", "-c", toolSecretScript, "sh", secretscan.CredentialText(), secretscan.CredentialExpression(),
		strconv.Itoa(api.SandboxToolSecretFileMaxBytes / 512)}, toolSecretDirs...)
	res, err := h.toolSecretExec(ctx, sessionID, token, argv)
	switch {
	case err != nil:
		return nil, "", err
	case res.TimedOut:
		return nil, "", errToolSecretTimeout
	case res.ExitCode == toolSecretNoTools || res.ExitCode == 127:
		return nil, "its image lacks find, grep, tr or wc", nil
	case res.ExitCode != 0 || res.Signal != 0:
		return nil, fmt.Sprintf("the search ended with exit code %d", res.ExitCode), nil
	}
	files := strings.FieldsFunc(res.Stdout, func(r rune) bool { return r == '\n' })
	if res.OutputTruncated || len(files) > api.SandboxToolSecretFilesMax {
		problem = fmt.Sprintf("more than %d files seem to hold one", api.SandboxToolSecretFilesMax)
	}
	for _, file := range files[:min(len(files), api.SandboxToolSecretFilesMax)] {
		res, err := h.toolSecretExec(ctx, sessionID, token, []string{"cat", "--", file})
		if err != nil {
			return nil, "", err
		}
		if res.ExitCode != 0 || res.TimedOut || res.OutputTruncated {
			problem = "could not read " + toolSecretPath(file)
			continue
		}
		findings = append(findings, secretscan.ScanCredentials(file, []byte(res.Stdout))...)
	}
	return findings, problem, nil
}

// toolSecretExec runs argv as root, which reads every file, whatever its
// mode, and waits for it.
func (h *Handler) toolSecretExec(ctx context.Context, sessionID, token string, argv []string) (api.SandboxForegroundExecResult, error) {
	var res api.SandboxForegroundExecResult
	body := struct {
		Cmd            []string `json:"cmd"`
		Workdir        string   `json:"workdir"`
		RunAs          string   `json:"run_as"`
		TimeoutMS      int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{argv, "/", sandboxproto.RunAsRoot, api.SandboxToolSecretScanSec * 1000, api.SandboxToolSecretFileMaxBytes}
	raw, err := h.JobClient.SandboxData(ctx, sessionID, token, http.MethodPost, "/exec", nil, body)
	if err != nil {
		return res, err
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return res, fmt.Errorf("decode the secret check's result: %w", err)
	}
	return res, nil
}

// toolSecretMessage names where the credentials are, never their values.
func toolSecretMessage(findings []secretscan.Finding) string {
	places := make([]string, 0, toolSecretShown)
	for _, f := range findings[:min(len(findings), toolSecretShown)] {
		places = append(places, fmt.Sprintf("%s:%d (%s)", toolSecretPath(f.File), f.Line, f.Provider))
	}
	more := ""
	if n := len(findings) - len(places); n > 0 {
		more = fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("the session's files hold what looks like a credential, which every caller's session would get: %s%s. Delete it and publish again, or add %s to the line if it is not a secret",
		strings.Join(places, ", "), more, secretscan.AllowSecretMarker)
}

// toolSecretPath is a path fit for a message: short, and quoted when it
// holds anything unprintable.
func toolSecretPath(path string) string {
	const max = 200
	if r := []rune(path); len(r) > max {
		path = "…" + string(r[len(r)-max:])
	}
	if q := strconv.Quote(path); q != `"`+path+`"` {
		return q
	}
	return path
}
