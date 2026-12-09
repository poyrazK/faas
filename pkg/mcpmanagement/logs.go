package mcpmanagement

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type logsArgs struct {
	App          string `json:"app,omitempty" jsonschema:"App slug; omit when using project and service"`
	Project      string `json:"project,omitempty" jsonschema:"Project slug; pass with service instead of app"`
	Service      string `json:"service,omitempty" jsonschema:"One Compose service name; discover with gregale_list_project_services in Diagnose"`
	DeploymentID string `json:"deployment_id,omitempty" jsonschema:"Requires deployment log access"`
	Limit        int    `json:"limit,omitempty" jsonschema:"1 to 100 (default 20)"`
	Level        string `json:"level,omitempty" jsonschema:"info, warn, or error"`
	Grep         string `json:"grep,omitempty" jsonschema:"Literal substring up to 256 bytes"`
	Since        string `json:"since,omitempty" jsonschema:"RFC3339 lower bound"`
}

type logEntry struct {
	api.LogEvent
	LineTruncated bool `json:"line_truncated,omitempty"`
}

type logSnapshot struct {
	Items     []logEntry        `json:"items"`
	Gaps      []api.LogGapEvent `json:"gaps,omitempty"`
	Truncated bool              `json:"truncated"`
	// Source is "archive" when a parked app's retained logs are shown;
	// InstanceID and Note then name the instance and say what was read.
	Source     string `json:"source,omitempty"`
	InstanceID string `json:"instance_id,omitempty"`
	Note       string `json:"note,omitempty"`
	// endReason is the stream's terminal reason, such as archive_missing.
	endReason string
	ended     bool
}

// errNoRunningInstance is the live stream's degraded frame for an app with no
// running instance (code not_found). Any other degraded frame means the
// scheduler is unavailable.
var errNoRunningInstance = errors.New("app has no running instance")

func validateLogs(args logsArgs) error {
	if err := validateSegment(args.App, "app"); err != nil {
		return err
	}
	return validateLogFilters(args)
}

func validateLogFilters(args logsArgs) error {
	if args.DeploymentID != "" {
		if err := validateSegment(args.DeploymentID, "deployment_id"); err != nil {
			return err
		}
	}
	if args.Level != "" && !api.IsValidLogLevel(args.Level) {
		return invalid("invalid_argument", "level must be info, warn, or error")
	}
	if len(args.Grep) > api.MaxLogGrepPatternBytes || strings.ContainsAny(args.Grep, "\r\n\x00") {
		return invalid("invalid_argument", "grep must be a single line of at most 256 bytes")
	}
	if args.Since != "" {
		if _, err := time.Parse(time.RFC3339Nano, args.Since); err != nil {
			return invalid("invalid_argument", "since must be an RFC3339 timestamp")
		}
	}
	return nil
}

func (m *management) getLogs(ctx context.Context, args logsArgs) (any, error) {
	if m.opts.Environments != nil && args.DeploymentID == "" {
		return nil, invalid("deployment_required", "environment-restricted connections require an exact consented deployment ID for logs")
	}
	if args.Project != "" || args.Service != "" {
		return m.getProjectServiceLogs(ctx, args)
	}
	if err := validateLogs(args); err != nil {
		return nil, err
	}
	limit, err := pageLimit(args.Limit)
	if err != nil {
		return nil, err
	}
	body, err := m.logsClient().StreamAppLogs(ctx, args.App, args.DeploymentID, false, api.LogFilter{Level: args.Level, Grep: args.Grep, Since: args.Since})
	if err != nil {
		return nil, err
	}
	defer func() { _ = body.Close() }()
	// Stream the snapshot keeping only the newest `limit` entries. A busy
	// app's retained lines are megabytes, and buffering the whole snapshot
	// under a 1 MiB bound made get_logs fail for it unless the agent guessed
	// a narrow since.
	source := &countingReader{r: io.LimitReader(body, maxLogStreamBytes)}
	result, err := decodeLogStream(ctx, source, limit, m.clean, nil)
	if source.n >= maxLogStreamBytes {
		result.Truncated = true
	}
	if errors.Is(err, errNoRunningInstance) {
		// A scale-to-zero app is parked most of the time: read its newest
		// instance's retained logs, as `gregale logs` does (H10-72).
		return m.parkedLogs(ctx, args, limit)
	}
	return result, err
}

// logsClient returns the client for app log streams: the connection's own
// client, or one for LogsAPIBase with the same credential. App logs are served
// by the compute gateway behind the public edge; apid's loopback listener,
// which the hosted bridge uses for everything else, answers them 404.
func (m *management) logsClient() *api.Client {
	if m.opts.LogsAPIBase == "" || m.opts.LogsAPIBase == m.opts.APIBase {
		return m.client
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.logs == nil {
		c := api.NewClient(m.opts.LogsAPIBase, m.client.Token())
		c.SetCompletionCache(nil)
		c.HTTPClient().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		m.logs = c
	}
	return m.logs
}

// countingReader counts the bytes read through it.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func decodeLogs(ctx context.Context, data []byte, limit int, clean func(string) string) (logSnapshot, error) {
	return decodeLogStream(ctx, bytes.NewReader(data), limit, clean, nil)
}

// decodeLogStream keeps the newest limit entries; keep, when set, drops lines
// the server did not filter (archived logs).
func decodeLogStream(ctx context.Context, source io.Reader, limit int, clean func(string) string, keep func(api.LogEvent) bool) (logSnapshot, error) {
	result := logSnapshot{Items: make([]logEntry, 0, limit)}
	decoder := api.NewDecoder(source)
	// The input is byte-bounded. Drain on early returns so the SDK parser
	// cannot remain blocked sending a later event to its channel.
	defer func() {
		for range decoder.Events() {
		}
		_ = decoder.Close()
	}()
	for {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case event, ok := <-decoder.Events():
			if !ok {
				if err := <-decoder.Errors(); err != nil && !errors.Is(err, io.EOF) {
					return result, fmt.Errorf("decode log snapshot: %w", err)
				}
				return result, nil
			}
			if err := appendLogEvent(&result, event, limit, clean, keep); err != nil {
				return result, err
			}
		}
	}
}

func appendLogEvent(result *logSnapshot, event api.Event, limit int, clean func(string) string, keep func(api.LogEvent) bool) error {
	switch event.Event {
	case "log":
		var line api.LogEvent
		if json.Unmarshal([]byte(event.Data), &line) != nil {
			return invalid("invalid_response", "API returned a malformed log entry")
		}
		if keep != nil && !keep(line) {
			return nil
		}
		if len(result.Items) == limit {
			copy(result.Items, result.Items[1:])
			result.Items = result.Items[:limit-1]
			result.Truncated = true
		}
		line.Line = clean(line.Line)
		truncated := len(line.Line) > maxLogLineBytes
		line.Line = safetext.Truncate(line.Line, maxLogLineBytes)
		result.Items = append(result.Items, logEntry{line, truncated})
		result.Truncated = result.Truncated || truncated
	case "gap":
		var gap api.LogGapEvent
		if json.Unmarshal([]byte(event.Data), &gap) != nil {
			return invalid("invalid_response", "API returned a malformed log gap")
		}
		if len(result.Gaps) < limit {
			result.Gaps = append(result.Gaps, gap)
		} else {
			result.Truncated = true
		}
	case "error":
		var p api.Problem
		if json.Unmarshal([]byte(event.Data), &p) != nil || p.Code == "" {
			return invalid("logs_unavailable", "API reported a log stream error")
		}
		return &api.APIError{Problem: p}
	case "degraded":
		var frame struct {
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(event.Data), &frame) == nil && frame.Code == "not_found" {
			return errNoRunningInstance
		}
		return invalid("logs_unavailable", "The log stream is degraded because the scheduler is temporarily unavailable; retry shortly")
	case "end":
		result.ended = true
		var end struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal([]byte(event.Data), &end) == nil {
			result.endReason = end.Reason
		}
	}
	return nil
}
