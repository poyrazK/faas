package sandboxes

// Sessions for context suite trials (ADR-20261218233807 §7.3, amendment
// 8). apid's suite worker starts a session from a checkpoint, writes the
// context into its workspace, runs the trial's commands and closes it. The
// worker has no request: the suite's creator was checked when the suite
// was recorded (CheckpointStartable), and the session records no key.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ErrSuiteSessionRetry means the step could not be made now and may work
// later; any other error is final for the trial.
var ErrSuiteSessionRetry = errors.New("sandboxes: suite session step not possible now")

// SuiteCommand is a suite command's state.
type SuiteCommand struct {
	Running  bool
	ExitCode int
}

// SuiteWorkerReady says whether this host can run suite trials.
func (h *Handler) SuiteWorkerReady() bool {
	_, ok := h.Store.(CheckpointStore)
	return ok && h.Persistent && h.Checkpoints && h.JobClient != nil && h.JobAccount != nil
}

func problemErr(p *api.Problem) error {
	return fmt.Errorf("%s: %s", p.Code, p.Detail)
}

// startProblemErr is problemErr for a session start: a limit answered with
// 429 (concurrent sessions, the queue) clears when other sessions end, and a
// 5xx is the platform's, so both leave the trial to try again.
func startProblemErr(p *api.Problem) error {
	if p.Status == http.StatusTooManyRequests || p.Status >= http.StatusInternalServerError {
		return fmt.Errorf("%w: %s: %s", ErrSuiteSessionRetry, p.Code, p.Detail)
	}
	return problemErr(p)
}

// SuiteTrialLabel labels the session a suite trial starts with the trial's
// run key, so a worker that stopped before recording its ID adopts it.
const SuiteTrialLabel = "gregale-suite-trial"

// suiteSessionFinder finds a trial's open session by its label;
// *agentstore.Store implements it.
type suiteSessionFinder interface {
	OpenSandboxByLabel(ctx context.Context, accountID, key, value string) (string, bool, error)
}

// StartSuiteSession starts one ephemeral session from the account's
// checkpoint ref, admitted as any start from a checkpoint, living at most
// lifetimeSec or the plan's maximum, and labelled with trialKey. An open
// session already labelled with trialKey is returned instead.
func (h *Handler) StartSuiteSession(ctx context.Context, accountID, ref string, lifetimeSec int, trialKey string) (string, error) {
	store, ok := h.Store.(CheckpointStore)
	if !ok || !h.SuiteWorkerReady() {
		return "", errors.New("sandbox checkpoints are not available on this platform")
	}
	if finder, ok := h.Store.(suiteSessionFinder); ok && trialKey != "" {
		id, found, err := finder.OpenSandboxByLabel(ctx, accountID, SuiteTrialLabel, trialKey)
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrSuiteSessionRetry, err)
		}
		if found {
			return id, nil
		}
	}
	acct, err := h.JobAccount(ctx, accountID)
	if err != nil {
		return "", fmt.Errorf("%w: load account: %w", ErrSuiteSessionRetry, err)
	}
	if !h.capabilityOn(nil, acct, checkpointsCapability) {
		return "", errors.New("sandbox checkpoints are not available to this account")
	}
	k, err := store.SandboxCheckpoint(ctx, acct.ID, ref)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return "", problemErr(api.ErrSandboxCheckpointNotFound(ref))
	case err != nil:
		return "", fmt.Errorf("%w: read checkpoint: %w", ErrSuiteSessionRetry, err)
	case k.State != agentstore.SandboxCheckpointReady:
		return "", problemErr(api.ErrSandboxCheckpointNotReady(ref, k.State))
	}
	lifetimeSec = min(lifetimeSec, api.SandboxMaxLifetimeSec[acct.Plan.PlanIndex()])
	a, prob := h.checkpointStartAdmission(acct, k, api.StartSandboxCheckpointRequest{Count: 1, Kind: api.SandboxKindEphemeral,
		Labels: map[string]string{SuiteTrialLabel: trialKey}}, 0, lifetimeSec)
	if prob != nil {
		return "", startProblemErr(prob)
	}
	if a.Rules, err = h.startRules(ctx, acct.ID, k.SourceID, true); err != nil {
		return "", fmt.Errorf("%w: %w", ErrSuiteSessionRetry, err)
	}
	sessions, err := store.StartSandboxCheckpoint(ctx, a)
	if err != nil {
		return "", startProblemErr(h.checkpointProblem(acct, "sandbox.checkpoint.start", ref, err))
	}
	h.audit(ctx, "sandbox.created", sessions[0])
	return sessions[0].ID, nil
}

// suiteSession loads a trial's session and a token for it.
func (h *Handler) suiteSession(ctx context.Context, accountID, sandboxID string) (state.Account, agentstore.Sandbox, error) {
	sb, err := h.Store.Sandbox(ctx, accountID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return state.Account{}, sb, errors.New("the session is gone")
	}
	if err != nil {
		return state.Account{}, sb, fmt.Errorf("%w: read session: %w", ErrSuiteSessionRetry, err)
	}
	acct, err := h.JobAccount(ctx, accountID)
	if err != nil {
		return acct, sb, fmt.Errorf("%w: load account: %w", ErrSuiteSessionRetry, err)
	}
	return acct, sb, nil
}

// SuiteSessionState says whether a trial's session can take commands, or
// has ended.
func (h *Handler) SuiteSessionState(ctx context.Context, accountID, sandboxID string) (ready, ended bool, err error) {
	sb, err := h.Store.Sandbox(ctx, accountID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, true, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("%w: read session: %w", ErrSuiteSessionRetry, err)
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return false, true, nil
	}
	return sb.State == agentstore.SandboxReady || sb.State == agentstore.SandboxFrozen, false, nil
}

func (h *Handler) suiteToken(ctx context.Context, accountID, sandboxID string) (string, error) {
	acct, sb, err := h.suiteSession(ctx, accountID, sandboxID)
	if err != nil {
		return "", err
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return "", errors.New("the session ended")
	}
	token := h.view(acct, sb, true).Token
	if token == "" {
		return "", errors.New("the session could not authorize the step")
	}
	return token, nil
}

// suiteRemote maps a data-plane error: the session's own refusals are
// final, the rest may pass.
func suiteRemote(err error) error {
	var remote *api.APIError
	if errors.As(err, &remote) && remote.Problem.Status < http.StatusInternalServerError && remote.Problem.Status != http.StatusTooManyRequests &&
		remote.Problem.Status != http.StatusConflict {
		return fmt.Errorf("%s: %s", remote.Problem.Code, remote.Problem.Detail)
	}
	return fmt.Errorf("%w: %w", ErrSuiteSessionRetry, err)
}

// HydrateSuiteSession unpacks a gzip tar archive into the session's
// workspace; contextDir is the context's directory in it.
func (h *Handler) HydrateSuiteSession(ctx context.Context, accountID, sandboxID, contextDir string, archive []byte) error {
	token, err := h.suiteToken(ctx, accountID, sandboxID)
	if err != nil {
		return err
	}
	if err := h.JobClient.HydrateSandboxWorkspace(ctx, sandboxID, token, ".", bytes.NewReader(archive)); err != nil {
		return suiteRemote(err)
	}
	// /context names the same files where the session's user may create it
	// (it is where an agent run has them); the workspace path is the
	// contract, so a refusal is not an error.
	link := struct {
		Cmd       []string `json:"cmd"`
		TimeoutMS int      `json:"timeout_ms"`
	}{[]string{"ln", "-sfn", SuiteWorkspace + "/" + contextDir, "/context"}, 10_000}
	_, _ = h.JobClient.SandboxData(ctx, sandboxID, token, http.MethodPost, "/exec", nil, link)
	return nil
}

// StartSuiteCommand starts argv in the session's workspace in the
// background and returns its handle. An error after the request was sent
// is final: the command may be running.
func (h *Handler) StartSuiteCommand(ctx context.Context, accountID, sandboxID string, argv []string, env map[string]string, timeoutSec int) (string, error) {
	acct, sb, err := h.suiteSession(ctx, accountID, sandboxID)
	if err != nil {
		return "", err
	}
	token := h.view(acct, sb, true).Token
	timeoutSec = min(timeoutSec, api.SandboxExecTimeoutMaxSec[acct.Plan.PlanIndex()])
	if token == "" || timeoutSec <= 0 {
		return "", errors.New("sandbox commands are unavailable for this session")
	}
	body := struct {
		Cmd            []string          `json:"cmd"`
		Workdir        string            `json:"workdir"`
		Background     bool              `json:"background"`
		TimeoutMS      int               `json:"timeout_ms"`
		MaxOutputBytes int               `json:"max_output_bytes"`
		Env            map[string]string `json:"env,omitempty"`
	}{argv, SuiteWorkspace, true, timeoutSec * 1000, api.SandboxTaskOutputMaxBytes, env}
	raw, err := h.JobClient.SandboxData(ctx, sandboxID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil {
		return "", fmt.Errorf("could not dispatch the command: %w", err)
	}
	if json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		return "", errors.New("could not confirm the command's dispatch")
	}
	return res.Handle, nil
}

// SuiteWorkspace is the session directory suite commands run in.
const SuiteWorkspace = "/workspace"

// SuiteCommandState reads a suite command: still running, or its exit
// code (128 plus the signal for a command that was killed, as a shell
// reports it).
func (h *Handler) SuiteCommandState(ctx context.Context, accountID, sandboxID, handle string) (SuiteCommand, error) {
	token, err := h.suiteToken(ctx, accountID, sandboxID)
	if err != nil {
		return SuiteCommand{}, err
	}
	// Output is not kept; an offset past any output reads none of it.
	q := url.Values{"max_bytes": {"1"}}
	raw, err := h.JobClient.SandboxData(ctx, sandboxID, token, http.MethodGet, "/exec/"+url.PathEscape(handle), q, nil)
	if err != nil {
		return SuiteCommand{}, suiteRemote(err)
	}
	var out sandboxproto.ExecOutput
	if json.Unmarshal(raw, &out) != nil || out.Handle != handle {
		return SuiteCommand{}, errors.New("the session returned an unreadable command result")
	}
	if out.Running {
		return SuiteCommand{Running: true}, nil
	}
	code, _ := out.Exited()
	if out.Signal != 0 {
		code = 128 + out.Signal
	}
	return SuiteCommand{ExitCode: code}, nil
}

// CloseSuiteSession closes a trial's session and says whether it has
// ended.
func (h *Handler) CloseSuiteSession(ctx context.Context, accountID, sandboxID string) (bool, error) {
	sb, err := h.Store.CloseSandbox(ctx, accountID, sandboxID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("%w: close session: %w", ErrSuiteSessionRetry, err)
	}
	return agentstore.SandboxTerminal(sb.State), nil
}
