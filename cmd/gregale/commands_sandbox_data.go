package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// Bound each output page so even a command with a large retained buffer fits in one response.
const sandboxCommandPageBytes = 48 << 10

// openSandboxCommandSession opens a session a command works in. A paused
// session is resumed first and the resume is named on stderr, as `exec`, `ssh`
// and the SDKs do: logs, services, files and the rest answered only "run
// `gregale sandbox session resume` first".
func openSandboxCommandSession(ctx context.Context, client *api.Client, id string) (*sandboxSessionConnection, error) {
	sb, err := client.GetSandbox(ctx, id)
	if err != nil {
		return nil, err
	}
	if sb, err = resumePausedSandbox(ctx, client, sb, ""); err != nil {
		return nil, fmt.Errorf("resume the paused session: %w", err)
	}
	return sandboxConnectionWhenReady(ctx, client, sb)
}

// openSandboxSessionNoResume is openSandboxCommandSession for a caller that
// must not start a paused session by itself, and fails on one instead:
// `exec --no-resume`, `sync --run` (sync has its own --resume), `compare`
// (it would start every paused fork it is given) and handoff, which resumes
// where its own rules about time and spend say so.
func openSandboxSessionNoResume(ctx context.Context, client *api.Client, id string) (*sandboxSessionConnection, error) {
	sb, err := client.GetSandbox(ctx, id)
	if err != nil {
		return nil, err
	}
	return sandboxConnectionWhenReady(ctx, client, sb)
}

func sandboxConnectionWhenReady(ctx context.Context, client *api.Client, sb api.Sandbox) (*sandboxSessionConnection, error) {
	sb, err := sandboxReadyForCommands(ctx, client, sb)
	if err != nil {
		return nil, err
	}
	return &sandboxSessionConnection{client: client, session: sb}, nil
}

// openSandboxSessionResuming is openSandboxCommandSession for a command that
// runs something in the session: a paused session is resumed first, as the
// SDKs do, and the resume is named on stderr because a running session is
// billed. `exec` on a session that had paused on its idle timeout answered
// only "resume the sandbox before using its workspace".
func openSandboxSessionResuming(ctx context.Context, client *api.Client, id string) (*sandboxSessionConnection, error) {
	sb, err := client.GetSandbox(ctx, id)
	if err != nil {
		return nil, err
	}
	if sb.State == "pausing" {
		// A resume is refused until the pause has finished.
		if sb, err = waitSandboxSession(ctx, client, sb.ID, "paused", 5*time.Minute); err != nil {
			return nil, fmt.Errorf("wait for the session to pause: %w", err)
		}
	}
	if sb.State == "paused" {
		PrintProgress(osStderr, "Sandbox session %s is paused; resuming it (pass --no-resume to fail instead)", sb.ID)
		if _, err := client.ResumeSandbox(ctx, sb.ID); err != nil {
			return nil, fmt.Errorf("resume the paused session: %w", err)
		}
		if sb, err = waitSandboxSession(ctx, client, sb.ID, "ready", 5*time.Minute); err != nil {
			return nil, fmt.Errorf("resume the paused session: %w", err)
		}
	}
	if sb, err = sandboxReadyForCommands(ctx, client, sb); err != nil {
		return nil, err
	}
	return &sandboxSessionConnection{client: client, session: sb}, nil
}

func sandboxReadyForCommands(ctx context.Context, client *api.Client, session api.Sandbox) (api.Sandbox, error) {
	if session.State == "pausing" {
		return session, fmt.Errorf("sandbox %s is pausing; once it is paused, run `gregale sandbox session resume %s`", session.ID, session.ID)
	}
	if session.State == "paused" {
		return session, fmt.Errorf("sandbox %s is paused; run `gregale sandbox session resume %s` first", session.ID, session.ID)
	}
	if session.Token != "" && (session.State == "ready" || session.State == "frozen") {
		return session, nil
	}
	return waitSandboxSession(ctx, client, session.ID, "ready", time.Minute)
}

// Session credentials stay in memory. Refresh them before expiry and retry
// only when the API explicitly refused an out-of-date token.
type sandboxSessionConnection struct {
	client  *api.Client
	mu      sync.Mutex
	session api.Sandbox
}

func (t *sandboxSessionConnection) token(ctx context.Context, stale string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.session
	if s.Token == "" || s.Token == stale || (s.TokenExpiresAt != nil && time.Until(*s.TokenExpiresAt) <= time.Minute) {
		var err error
		s, err = t.client.GetSandbox(ctx, s.ID)
		if err != nil {
			return "", err
		}
		t.session = s
	}
	if s.Token == "" || s.CloseRequestedAt != nil {
		return "", fmt.Errorf("sandbox %s is %s or no longer accepts commands", s.ID, s.State)
	}
	return s.Token, nil
}

func (t *sandboxSessionConnection) call(ctx context.Context, method, path string, query url.Values, body, result any) error {
	token, err := t.token(ctx, "")
	if err != nil {
		return err
	}
	raw, err := t.client.SandboxData(ctx, t.sessionID(), token, method, path, query, body)
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxNotReady {
		token, err = t.token(ctx, token)
		if err != nil {
			return err
		}
		raw, err = t.client.SandboxData(ctx, t.sessionID(), token, method, path, query, body)
	}
	if err != nil || result == nil {
		return err
	}
	if err := json.Unmarshal(raw, result); err != nil {
		return fmt.Errorf("could not decode the sandbox response: %w", err)
	}
	return nil
}

func (t *sandboxSessionConnection) sessionID() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session.ID
}

func (t *sandboxSessionConnection) readOutput(ctx context.Context, handle string, stdout, stderr int64, wait bool) (sandboxproto.ExecOutput, error) {
	query := url.Values{"stdout_offset": {strconv.FormatInt(stdout, 10)},
		"stderr_offset": {strconv.FormatInt(stderr, 10)}, "max_bytes": {strconv.Itoa(sandboxCommandPageBytes)}}
	if wait {
		query.Set("wait_for", sandboxproto.ExecWaitOutput)
		query.Set("wait_ms", "30000")
	}
	var out sandboxproto.ExecOutput
	if err := t.call(ctx, http.MethodGet, "/exec/"+handle, query, nil, &out); err != nil {
		return out, err
	}
	if out.Handle != handle {
		return out, errors.New("the sandbox returned output for an unexpected command")
	}
	return out, nil
}
