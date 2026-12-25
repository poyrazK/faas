package sandboxsync

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

// runOutputMax is how much of the end of each output stream a Command keeps.
const runOutputMax = 1 << 20

// RunOptions shape a RunSynced.
type RunOptions struct {
	// Sync are the options of both syncs. Direction must be both and DryRun
	// unset.
	Sync Options
	// Dir is the command's directory; the synced one by default.
	Dir string
	Env map[string]string
	// Timeout stops the command after this long (1 minute by default),
	// within the plan's limit.
	Timeout time.Duration
}

// Command is how a RunSynced command ended.
type Command struct {
	ExitCode int
	TimedOut bool
	// Stdout and Stderr are the last 1 MiB of each stream; Truncated says
	// that there was more.
	Stdout, Stderr string
	Truncated      bool
}

// RunResult is what a RunSynced did.
type RunResult struct {
	// Before is the sync that sent the local edits. When it was not applied
	// nothing ran, and Command and After are nil.
	Before Result
	// Command is the command's outcome: a non-zero exit is not an error.
	Command *Command
	// After is the sync that brought the command's files back; its planned
	// pulls name them. It is not applied when a conflict or held deletes
	// stopped it.
	After *Result
}

// RunSynced syncs localDir, runs argv in the synced directory, and syncs
// again to bring back the files it changed (ADR-20261218140941 amendment
// 14). An error with Command set means the command ran and its files are
// still in the sandbox: Sync for them rather than run it again.
func (c *Client) RunSynced(ctx context.Context, sandboxID, localDir string, argv []string, o RunOptions) (RunResult, error) {
	if len(argv) == 0 {
		return RunResult{}, errors.New("give a program to run")
	}
	if o.Sync.DryRun || (o.Sync.Direction != "" && o.Sync.Direction != DirectionBoth) {
		return RunResult{}, errors.New("RunSynced syncs both ways: leave out DryRun and Direction")
	}
	before, err := c.Sync(ctx, sandboxID, localDir, o.Sync)
	out := RunResult{Before: before}
	if err != nil || !before.Applied {
		return out, err
	}
	if o.Dir == "" {
		o.Dir = before.Remote
	}
	s := &session{c: c, id: sandboxID}
	handle, err := s.start(ctx, argv, o)
	if err != nil {
		return out, err
	}
	command, err := s.follow(ctx, handle)
	if err != nil {
		if ctx.Err() != nil {
			s.kill(ctx, handle)
		}
		return out, err
	}
	out.Command = &command
	after, err := c.Sync(ctx, sandboxID, localDir, o.Sync)
	out.After = &after
	return out, err
}

func (s *session) start(ctx context.Context, argv []string, o RunOptions) (string, error) {
	ask := map[string]any{"cmd": argv, "workdir": o.Dir, "background": true, "idempotency_key": wsync.NewID()}
	if len(o.Env) > 0 {
		ask["env"] = o.Env
	}
	if o.Timeout > 0 {
		ask["timeout_ms"] = max(1, o.Timeout.Milliseconds())
	}
	body, err := json.Marshal(ask)
	if err != nil {
		return "", err
	}
	var started struct {
		Handle string `json:"handle"`
	}
	err = s.retry(ctx, func() error {
		return s.json(ctx, http.MethodPost, "/exec", nil, body, &started)
	})
	if err == nil && started.Handle == "" {
		err = errors.New("the sandbox started the command without a handle")
	}
	return started.Handle, err
}

// follow reads the command's output until it ends.
func (s *session) follow(ctx context.Context, handle string) (Command, error) {
	var stdout, stderr []byte
	var c Command
	keep := func(kept, more []byte) []byte {
		kept = append(kept, more...)
		if over := len(kept) - runOutputMax; over > 0 {
			kept, c.Truncated = append([]byte(nil), kept[over:]...), true
		}
		return kept
	}
	var at [2]int64
	for {
		var page struct {
			Running      bool   `json:"running"`
			ExitCode     *int   `json:"exit_code"`
			Signal       int    `json:"signal"`
			TimedOut     bool   `json:"timed_out"`
			Stdout       []byte `json:"stdout"`
			Stderr       []byte `json:"stderr"`
			StdoutOffset int64  `json:"stdout_offset"`
			StderrOffset int64  `json:"stderr_offset"`
			Skipped      bool   `json:"skipped_output"`
		}
		q := url.Values{"stdout_offset": {strconv.FormatInt(at[0], 10)}, "stderr_offset": {strconv.FormatInt(at[1], 10)}}
		err := s.retry(ctx, func() error {
			return s.json(ctx, http.MethodGet, "/exec/"+url.PathEscape(handle), q, nil, &page)
		})
		if err != nil {
			return c, err
		}
		stdout, stderr = keep(stdout, page.Stdout), keep(stderr, page.Stderr)
		c.Truncated = c.Truncated || page.Skipped
		next := [2]int64{page.StdoutOffset, page.StderrOffset}
		if !page.Running && next == at {
			c.Stdout, c.Stderr, c.TimedOut = string(stdout), string(stderr), page.TimedOut
			switch {
			case page.ExitCode != nil:
				c.ExitCode = *page.ExitCode
			case page.Signal > 0:
				c.ExitCode = 128 + page.Signal
			default:
				c.ExitCode = -1
			}
			return c, nil
		}
		at = next
		if page.Running {
			if err := pause(ctx, 200*time.Millisecond); err != nil {
				return c, err
			}
		}
	}
}

func (s *session) kill(ctx context.Context, handle string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if body, err := s.data(ctx, http.MethodDelete, "/exec/"+url.PathEscape(handle), nil, "", "application/json", nil); err == nil {
		_ = body.Close()
	}
}

func (s *session) json(ctx context.Context, method, sub string, q url.Values, body []byte, out any) error {
	contentType := ""
	if body != nil {
		contentType = "application/json"
	}
	res, err := s.data(ctx, method, sub, q, contentType, "application/json", body)
	if err != nil {
		return err
	}
	defer func() { _ = res.Close() }()
	return json.NewDecoder(res).Decode(out)
}

// retry asks again when an answer was lost or the server failed: the calls
// it makes are safe to repeat (a start carries a key).
func (s *session) retry(ctx context.Context, call func() error) error {
	for attempt := 1; ; attempt++ {
		err := call()
		var apiErr *APIError
		if err == nil || attempt == 5 || ctx.Err() != nil || errors.Is(err, ErrSessionEnded) || (errors.As(err, &apiErr) && apiErr.Status < 500) {
			return err
		}
		if waitErr := pause(ctx, time.Duration(attempt)*500*time.Millisecond); waitErr != nil {
			return waitErr
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
