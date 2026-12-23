package agents

// ADR-20261218143724 slice 5b-3: A2A push notifications. A caller
// registers webhooks on its task; each change of the task's A2A state or
// input turn is POSTed to them as a StreamResponse {"task": …}.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/oci"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

type a2aPushStore interface {
	SetA2APush(ctx context.Context, c agentstore.A2APushConfig, now time.Time) (agentstore.A2APushConfig, error)
	A2APushConfigs(ctx context.Context, consumer, taskID string, now time.Time) ([]agentstore.A2APushConfig, error)
	DeleteA2APush(ctx context.Context, consumer, taskID, id string, now time.Time) error
	ClaimA2APushes(ctx context.Context, now time.Time, batch int32) ([]agentstore.A2APush, error)
	FinishA2APush(ctx context.Context, taskID, id, delivered string, attempts, status int, next time.Time) error
}

var _ a2aPushStore = (*agentstore.Store)(nil)

const (
	a2aPushTimeout = 10 * time.Second
	// a2aPushPoll is how often an open task with a webhook is checked for
	// a change.
	a2aPushPoll = 2 * time.Second
)

type a2aPushAuth struct {
	Scheme      string `json:"scheme"`
	Credentials string `json:"credentials,omitempty"`
}

// a2aPushWire is a TaskPushNotificationConfig. Reads never return
// credentials.
type a2aPushWire struct {
	ID             string       `json:"id,omitempty"`
	TaskID         string       `json:"taskId,omitempty"`
	URL            string       `json:"url"`
	Token          string       `json:"token,omitempty"`
	Authentication *a2aPushAuth `json:"authentication,omitempty"`
	// PushNotificationConfig is the A2A 0.3 nesting, accepted on create.
	PushNotificationConfig *a2aPushWire `json:"pushNotificationConfig,omitempty"`
}

func pushWire(c agentstore.A2APushConfig) a2aPushWire {
	w := a2aPushWire{ID: c.ID, TaskID: c.TaskID, URL: c.URL, Token: c.Token}
	if c.Scheme != "" {
		w.Authentication = &a2aPushAuth{Scheme: c.Scheme}
	}
	return w
}

// a2aPushConfig validates a config for taskID. The URL must be https (http
// only where tests allow loopback egress); the delivery client refuses
// private addresses at dial time.
func a2aPushConfig(w a2aPushWire, consumer, taskID string) (agentstore.A2APushConfig, *a2aError) {
	if w.PushNotificationConfig != nil {
		w.PushNotificationConfig.TaskID = w.TaskID
		w = *w.PushNotificationConfig
	}
	c := agentstore.A2APushConfig{TaskID: taskID, ID: w.ID, Consumer: consumer, URL: w.URL, Token: w.Token}
	if c.ID == "" {
		c.ID = "default"
	}
	u, err := url.Parse(w.URL)
	allowed := err == nil && (u.Scheme == "https" || u.Scheme == "http" && oci.EgressAllowLoopbackFromEnv())
	switch {
	case len(c.ID) > 128 || strings.ContainsFunc(c.ID, func(r rune) bool { return r < 0x21 || r == 0x7f || r == '/' }):
		return c, errA2AParams("a push config id is at most 128 printable bytes without spaces or slashes")
	case !allowed || u.Host == "" || u.User != nil || len(w.URL) > 2048:
		return c, errA2AParams("a push notification url must be an https URL of at most 2048 bytes, without credentials")
	case len(w.Token) > 512:
		return c, errA2AParams("a push notification token is at most 512 bytes")
	}
	if a := w.Authentication; a != nil && (a.Scheme != "" || a.Credentials != "") {
		switch strings.ToLower(a.Scheme) {
		case "bearer":
			c.Scheme = "Bearer"
		case "basic":
			c.Scheme = "Basic"
		default:
			return c, errA2AParams("push notification authentication supports the Bearer and Basic schemes")
		}
		if a.Credentials == "" || len(a.Credentials) > 1024 || strings.ContainsAny(a.Credentials, "\r\n") {
			return c, errA2AParams("push notification credentials are 1 to 1024 bytes on one line")
		}
		c.Credentials = []byte(a.Credentials)
	}
	return c, nil
}

func (h *Handler) a2aPush(ctx context.Context, s a2aStore, c a2aCall) (a2aPushStore, string, *a2aError) {
	ps, ok := h.Store.(a2aPushStore)
	if !ok {
		return nil, "", errA2ANoPush
	}
	consumer, e := h.a2aConsumer(ctx, s, c)
	return ps, consumer, e
}

// a2aSetPush registers a push config on one of the caller's tasks.
func (h *Handler) a2aSetPush(ctx context.Context, s a2aStore, c a2aCall, taskID string, w a2aPushWire) (any, *a2aError) {
	ps, consumer, e := h.a2aPush(ctx, s, c)
	if e != nil {
		return nil, e
	}
	cfg, e := a2aPushConfig(w, consumer, taskID)
	if e != nil {
		return nil, e
	}
	out, err := ps.SetA2APush(ctx, cfg, h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return nil, h.a2aStoreError(err)
	}
	return pushWire(out), nil
}

// a2aPushOp is GetTaskPushNotificationConfig (op "get"),
// ListTaskPushNotificationConfigs ("list") or
// DeleteTaskPushNotificationConfig ("delete").
func (h *Handler) a2aPushOp(ctx context.Context, s a2aStore, c a2aCall, op, taskID, id string) (any, *a2aError) {
	ps, consumer, e := h.a2aPush(ctx, s, c)
	if e != nil {
		return nil, e
	}
	if op == "delete" {
		if err := ps.DeleteA2APush(ctx, consumer, taskID, id, h.now()); err != nil {
			return nil, h.a2aStoreError(err)
		}
		return map[string]any{}, nil
	}
	cfgs, err := ps.A2APushConfigs(ctx, consumer, taskID, h.now())
	if err != nil {
		return nil, h.a2aStoreError(err)
	}
	if op == "list" {
		out := make([]a2aPushWire, 0, len(cfgs))
		for _, cfg := range cfgs {
			out = append(out, pushWire(cfg))
		}
		return map[string]any{"configs": out}, nil
	}
	for _, cfg := range cfgs {
		if cfg.ID == id {
			return pushWire(cfg), nil
		}
	}
	return nil, &a2aError{-32001, http.StatusNotFound, "push notification config not found"}
}

// a2aPushRPC answers the push notification config methods.
func (h *Handler) a2aPushRPC(ctx context.Context, s a2aStore, c a2aCall, method string, params json.RawMessage) (any, *a2aError) {
	var p a2aPushWire
	if json.Unmarshal(params, &p) != nil || p.TaskID == "" {
		return nil, errA2AParams("params need taskId")
	}
	switch method {
	case "CreateTaskPushNotificationConfig":
		return h.a2aSetPush(ctx, s, c, p.TaskID, p)
	case "ListTaskPushNotificationConfigs", "ListTaskPushNotificationConfig":
		return h.a2aPushOp(ctx, s, c, "list", p.TaskID, "")
	case "DeleteTaskPushNotificationConfig":
		return h.a2aPushOp(ctx, s, c, "delete", p.TaskID, p.ID)
	}
	return h.a2aPushOp(ctx, s, c, "get", p.TaskID, p.ID)
}

// serveA2APush is the HTTP+JSON binding under
// /tasks/{id}/pushNotificationConfigs[/{configId}].
func (h *Handler) serveA2APush(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall, taskID, configID string) {
	ctx := r.Context()
	var out any
	var e *a2aError
	switch {
	case r.Method == http.MethodPost && configID == "":
		var p a2aPushWire
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&p); err != nil {
			e = errA2AParams("invalid request body")
			break
		}
		out, e = h.a2aSetPush(ctx, s, c, taskID, p)
	case r.Method == http.MethodGet && configID == "":
		out, e = h.a2aPushOp(ctx, s, c, "list", taskID, "")
	case r.Method == http.MethodGet:
		out, e = h.a2aPushOp(ctx, s, c, "get", taskID, configID)
	case r.Method == http.MethodDelete:
		out, e = h.a2aPushOp(ctx, s, c, "delete", taskID, configID)
	default:
		e = &a2aError{-32601, http.StatusNotFound, "no such A2A operation"}
	}
	if e != nil {
		h.writeA2AError(w, nil, false, e)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// a2aPushKey is what a delivery reports: the A2A state and input turn.
func a2aPushKey(t agentstore.Handoff) string {
	return a2aState(t) + ":" + strconv.Itoa(t.InputTurns)
}

// claimA2APushes takes the due webhooks. Each job sends each due webhook the task's current state when it
// changed since the last delivery, retrying a failed one with backoff up
// to AgentA2APushAttempts times.
func (h *Handler) claimA2APushes(ctx context.Context, limit int32) ([]a2aOutsideJob, error) {
	ps, ok := h.Store.(a2aPushStore)
	tasks, ok2 := h.Store.(a2aStore)
	if !ok || !ok2 {
		return nil, nil
	}
	due, err := ps.ClaimA2APushes(ctx, h.now(), limit)
	if err != nil {
		return nil, fmt.Errorf("claim a2a pushes: %w", err)
	}
	jobs := make([]a2aOutsideJob, 0, len(due))
	for _, p := range due {
		jobs = append(jobs, func(ctx context.Context) error { return h.deliverA2APush(ctx, ps, tasks, p) })
	}
	return jobs, nil
}

func (h *Handler) deliverA2APush(ctx context.Context, ps a2aPushStore, tasks a2aStore, p agentstore.A2APush) error {
	now := h.now()
	t, err := tasks.A2ATask(ctx, p.Consumer, p.TaskID, now)
	if errors.Is(err, agentstore.ErrNotFound) {
		return ps.FinishA2APush(ctx, p.TaskID, p.ID, p.DeliveredKey, 0, 0, time.Time{})
	}
	if err != nil {
		return err
	}
	idle := now.Add(a2aPushPoll)
	if a2aTerminal(t) {
		idle = time.Time{}
	}
	key := a2aPushKey(t)
	if key == p.DeliveredKey {
		return ps.FinishA2APush(ctx, p.TaskID, p.ID, key, 0, 0, idle)
	}
	status, err := h.postA2APush(ctx, p, t)
	if err == nil {
		return ps.FinishA2APush(ctx, p.TaskID, p.ID, key, 0, status, idle)
	}
	attempts := p.Attempts + 1
	if attempts >= api.AgentA2APushAttempts {
		// Give up on this change; the next one is delivered afresh.
		return ps.FinishA2APush(ctx, p.TaskID, p.ID, key, 0, status, idle)
	}
	return ps.FinishA2APush(ctx, p.TaskID, p.ID, p.DeliveredKey, attempts, status, now.Add(time.Duration(1<<attempts)*time.Second))
}

func (h *Handler) a2aPushClient() *http.Client {
	if h.A2APushClient != nil {
		return h.A2APushClient
	}
	c := *webhookout.SharedHTTPClient()
	c.Timeout = a2aPushTimeout
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}

// postA2APush POSTs {"task": …} to the webhook. The caller authenticates it
// with the token (X-A2A-Notification-Token) or the Authorization header it
// configured. Response bodies are discarded unread beyond 4 KiB.
func (h *Handler) postA2APush(ctx context.Context, p agentstore.A2APush, t agentstore.Handoff) (int, error) {
	body, err := json.Marshal(map[string]any{"task": a2aTaskOf(t, h.a2aBase(t.Recipient.App))})
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, a2aPushTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", a2aVersion)
	if p.Token != "" {
		req.Header.Set("X-A2A-Notification-Token", p.Token)
	}
	if p.Scheme != "" {
		req.Header.Set("Authorization", p.Scheme+" "+string(p.Credentials))
	}
	res, err := h.a2aPushClient().Do(req)
	if err != nil {
		return 0, fmt.Errorf("a2a push: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return res.StatusCode, fmt.Errorf("a2a push: status %d", res.StatusCode)
	}
	return res.StatusCode, nil
}
