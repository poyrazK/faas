package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

const (
	SandboxEventCapacity      = 256
	SandboxEventPageSize      = 64
	SandboxEventMaxWaitMillis = 30000

	EventCommandStarted        = "command.started"
	EventCommandExited         = "command.exited"
	EventCommandOOMKilled      = "command.oom_killed"
	EventServiceReady          = "service.ready"
	EventServiceUnready        = "service.unready"
	EventServiceUnhealthy      = "service.unhealthy"
	EventServiceRecovered      = "service.recovered"
	EventServiceRestarting     = "service.restarting"
	EventServiceRestartBlocked = "service.restart_blocked"
	EventServiceBlocked        = "service.blocked"
)

// SandboxEventQuery reads the guest's activity after an exclusive cursor.
// Filters intersect. Limit and WaitMillis apply to one call.
type SandboxEventQuery struct {
	After      int64  `json:"after,omitempty"`
	Service    string `json:"service,omitempty"`
	Handle     string `json:"handle,omitempty"`
	Type       string `json:"type,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	WaitMillis int64  `json:"wait_ms,omitempty"`
}

func (q SandboxEventQuery) Validate() *Problem {
	switch {
	case q.After < 0:
		return ErrValidation("after must be a non-negative event cursor")
	case q.Service != "" && !ValidSandboxServiceName(q.Service):
		return ErrValidation("invalid event service name")
	case q.Handle != "" && !ValidSandboxCommandHandle(q.Handle):
		return ErrValidation("invalid event command handle")
	case q.Limit < 0 || q.Limit > SandboxEventPageSize:
		return ErrValidation("event limit must be between 1 and 64 when set")
	case q.WaitMillis < 0 || q.WaitMillis > SandboxEventMaxWaitMillis:
		return ErrValidation("event wait_ms must be between 0 and 30000")
	}
	switch q.Type {
	case "", EventCommandStarted, EventCommandExited, EventCommandOOMKilled,
		EventServiceReady, EventServiceUnready, EventServiceUnhealthy, EventServiceRecovered,
		EventServiceRestarting, EventServiceRestartBlocked, EventServiceBlocked:
		return nil
	}
	return ErrValidation("unknown sandbox event type")
}

func (q SandboxEventQuery) PageSize() int {
	if q.Limit == 0 {
		return SandboxEventPageSize
	}
	return q.Limit
}

func (q SandboxEventQuery) Values() url.Values {
	values := make(url.Values)
	for key, value := range map[string]string{"service": q.Service, "handle": q.Handle, "type": q.Type} {
		if value != "" {
			values.Set(key, value)
		}
	}
	for key, value := range map[string]int64{"after": q.After, "limit": int64(q.Limit), "wait_ms": q.WaitMillis} {
		if value != 0 {
			values.Set(key, strconv.FormatInt(value, 10))
		}
	}
	return values
}

func (q SandboxEventQuery) Matches(e SandboxEvent) bool {
	return (q.Service == "" || q.Service == e.Service) && (q.Handle == "" || q.Handle == e.Handle) &&
		(q.Type == "" || q.Type == e.Type)
}

// SandboxEvent contains identifiers and bounded diagnostics, never command
// text, environment overrides, log bytes or HTTP response content.
type SandboxEvent struct {
	Sequence   int64  `json:"seq"`
	AtUnix     int64  `json:"at_unix_ms"`
	Type       string `json:"type"`
	Handle     string `json:"handle,omitempty"`
	Dependency string `json:"dependency,omitempty"`
	Service    string `json:"service,omitempty"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
}

// NextAfter advances over filtered events too. Dropped counts unavailable
// sequence numbers before filtering, since their contents are gone.
type SandboxEventPage struct {
	Items     []SandboxEvent `json:"items"`
	NextAfter int64          `json:"next_after"`
	HasMore   bool           `json:"has_more"`
	Dropped   int64          `json:"dropped,omitempty"`
}

func (e SandboxEvent) valid() bool {
	if e.Type == EventServiceBlocked {
		return e.AtUnix > 0 && e.Handle == "" && ValidSandboxServiceName(e.Service) && ValidSandboxServiceName(e.Dependency) &&
			e.Dependency != e.Service && e.Reason == "dependency_failed" && e.ExitCode == nil && e.HTTPStatus == 0 && e.Attempt == 0
	}
	if e.Dependency != "" {
		return false
	}
	if e.AtUnix <= 0 || !ValidSandboxCommandHandle(e.Handle) || (e.Service != "" && !ValidSandboxServiceName(e.Service)) {
		return false
	}
	if (e.ExitCode != nil) != (e.Type == EventCommandExited) || e.Attempt < 0 || (e.Attempt > 0) != (e.Type == EventServiceRestarting) {
		return false
	}
	if e.HTTPStatus != 0 && (e.HTTPStatus < 200 || e.HTTPStatus > 599 ||
		(e.Type != EventServiceReady && e.Type != EventServiceUnready && e.Type != EventServiceUnhealthy && e.Type != EventServiceRecovered)) {
		return false
	}
	switch e.Type {
	case EventCommandStarted, EventCommandOOMKilled:
		return e.Reason == ""
	case EventCommandExited:
		switch e.Reason {
		case "exited", "canceled", "signal", "timeout", "oom_killed":
			return true
		}
		return false
	}
	if e.Service == "" {
		return false
	}
	switch e.Type {
	case EventServiceReady, EventServiceRecovered, EventServiceRestarting:
		return e.Reason == ""
	case EventServiceUnready:
		return e.Reason == "timeout"
	case EventServiceUnhealthy:
		switch e.Reason {
		case "connection_failed", "probe_timeout", "http_error", "unexpected_status":
			return true
		}
	case EventServiceRestartBlocked:
		switch e.Reason {
		case "budget_exhausted", "oom_killed", "timeout", "start_failed", "capacity", "previous_group_running", "stop_failed":
			return true
		}
	}
	return false
}

// DecodeSandboxEvents also protects the gateway from reflecting arbitrary
// fields and the CLI from following a non-advancing page.
func DecodeSandboxEvents(raw json.RawMessage, q SandboxEventQuery) (SandboxEventPage, error) {
	var page SandboxEventPage
	invalid := errors.New("invalid sandbox event page")
	if q.Validate() != nil || len(raw) > 32<<10 || json.Unmarshal(raw, &page) != nil ||
		page.Items == nil || len(page.Items) > q.PageSize() || page.NextAfter < q.After ||
		page.Dropped < 0 || page.Dropped > page.NextAfter-q.After ||
		(page.HasMore && len(page.Items) != q.PageSize()) {
		return SandboxEventPage{}, invalid
	}
	prev := q.After + page.Dropped
	for _, e := range page.Items {
		if e.Sequence <= prev || e.Sequence > page.NextAfter || !q.Matches(e) || !e.valid() {
			return SandboxEventPage{}, invalid
		}
		prev = e.Sequence
	}
	return page, nil
}

func (c *Client) ListSandboxEvents(ctx context.Context, id, token string, q SandboxEventQuery) (SandboxEventPage, error) {
	if prob := q.Validate(); prob != nil {
		return SandboxEventPage{}, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodGet, "/events", q.Values(), nil)
	if err != nil {
		return SandboxEventPage{}, err
	}
	return DecodeSandboxEvents(raw, q)
}
