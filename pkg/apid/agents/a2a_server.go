package agents

// ADR-20261218143724 slice 5a: Gregale agents as A2A 1.0 servers, at
// /v1/a2a/agents/{app} on apid. Each task is a handoff offered to the
// app's handoffs inbox by one of its API consumers.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentartifacts"
	"github.com/onebox-faas/faas/pkg/agentcard"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type a2aStore interface {
	A2AAgentCard(ctx context.Context, app string, c agentstore.A2ACaller) (agentstore.A2ACard, error)
	A2AConsumer(ctx context.Context, app string, c agentstore.A2ACaller, create bool) (string, error)
	CreateA2ATask(ctx context.Context, consumer string, in agentstore.A2AOffer, now time.Time) (agentstore.Handoff, error)
	A2ATask(ctx context.Context, consumer, id string, now time.Time) (agentstore.Handoff, error)
	ListA2ATasks(ctx context.Context, app, consumer, contextID string, before agentstore.Handoff, size int32, now time.Time) ([]agentstore.Handoff, error)
	CancelA2ATask(ctx context.Context, consumer, id string, now time.Time) (agentstore.Handoff, error)
	AnswerA2ATask(ctx context.Context, consumer, id, messageID string, answer []byte, files []string, now time.Time) (agentstore.Handoff, error)
	A2AFiles(ctx context.Context, taskID string) ([]agentstore.A2AFile, error)
	FinishA2AFile(ctx context.Context, taskID, id string, receipt api.AgentArtifactReceipt) error
	A2AResultFile(ctx context.Context, consumer, taskID, name string, now time.Time) (string, agentstore.Artifact, error)
}

var _ a2aStore = (*agentstore.Store)(nil)

const (
	a2aWaitMax    = 25 * time.Second
	a2aStreamMax  = 10 * time.Minute
	a2aPoll       = time.Second
	a2aPageSize   = 50
	a2aPageMax    = 100
	a2aMessageMax = 400 // sender_call holds "<consumer>:<messageId>" in 512 bytes
)

// a2aError is an A2A error in either binding.
type a2aError struct {
	code   int // JSON-RPC code
	status int // HTTP status
	msg    string
}

func (e *a2aError) Error() string { return e.msg }

func errA2AParams(msg string) *a2aError { return &a2aError{-32602, http.StatusBadRequest, msg} }
func errA2AContent(msg string) *a2aError {
	return &a2aError{-32005, http.StatusUnsupportedMediaType, msg}
}

var (
	errA2ATaskNotFound  = &a2aError{-32001, http.StatusNotFound, "task not found"}
	errA2ANotCancelable = &a2aError{-32002, http.StatusConflict, "the task has already ended"}
	errA2ANoPush        = &a2aError{-32003, http.StatusBadRequest, "push notifications are unavailable"}
	errA2AUnsupported   = func(msg string) *a2aError { return &a2aError{-32004, http.StatusBadRequest, msg} }
	errA2AVersion       = &a2aError{-32009, http.StatusBadRequest, "send A2A-Version: 1.0; earlier protocol versions are not supported"}
	errA2AInternal      = &a2aError{-32603, http.StatusInternalServerError, "the task could not be processed"}
)

// a2aCall is one resolved request: the receiving app, its card and the
// caller's consumer of that app.
type a2aCall struct {
	app    string
	caller agentstore.A2ACaller
	card   agentstore.A2ACard
}

// ServeA2A answers every A2A route of one app. apidserver authenticates the
// caller (a Gregale key or a consumer key of the app) and checks the
// agent_a2a flag for the receiving account; rest is the path after the app.
func (h *Handler) ServeA2A(w http.ResponseWriter, r *http.Request, app, rest string, caller agentstore.A2ACaller) {
	s, ok := h.Store.(a2aStore)
	if !ok || !h.callbacksConfigured() {
		http.NotFound(w, r)
		return
	}
	card, err := s.A2AAgentCard(r.Context(), app, caller)
	if err != nil || !slices.Contains(card.Card.Accepts, "a2a") {
		http.NotFound(w, r)
		return
	}
	if !h.requireAgentsEnabled(w, r, card.AccountID) {
		return
	}
	c := a2aCall{app: app, caller: caller, card: card}
	if r.Method == http.MethodGet && (rest == "/.well-known/agent-card.json" || rest == "/agent-card.json") {
		h.writeA2ACard(w, c)
		return
	}
	if v := r.Header.Get("A2A-Version"); v != a2aVersion {
		h.writeA2AError(w, nil, rest == "", errA2AVersion)
		return
	}
	if caller.Account == "" && caller.Consumer == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if rest == "" && r.Method == http.MethodPost {
		h.serveA2ARPC(w, r, s, c)
		return
	}
	h.serveA2AREST(w, r, s, c, rest)
}

func (h *Handler) a2aBase(app string) string { return h.CallbackBaseURL + "/v1/a2a/agents/" + app }

func (h *Handler) writeA2ACard(w http.ResponseWriter, c a2aCall) {
	card := agentcard.A2A(c.card.Card, c.card.DeploymentID)
	base := h.a2aBase(c.app)
	card["supportedInterfaces"] = []map[string]string{
		{"url": base, "protocolBinding": "JSONRPC", "protocolVersion": a2aVersion},
		{"url": base, "protocolBinding": "HTTP+JSON", "protocolVersion": a2aVersion}}
	if caps, ok := card["capabilities"].(map[string]any); ok {
		caps["streaming"], caps["pushNotifications"] = true, true
		extensions, _ := caps["extensions"].([]map[string]any)
		caps["extensions"] = append(extensions, map[string]any{"uri": A2AChainExtension, "required": false,
			"description": "Gregale agents send the mission chain above a task, signed by Gregale."})
	}
	card["securitySchemes"] = map[string]any{"gregale": map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Bearer",
		"description": "A Gregale API or agent key, or a consumer key of this app"}}}
	requirements := []map[string]any{{"schemes": map[string]any{"gregale": map[string]any{"list": []string{}}}}}
	if o := c.card.OAuth; o.Issuer != "" {
		audience := o.Audience
		if audience == "" {
			audience = base
		}
		card["securitySchemes"].(map[string]any)["oauth"] = map[string]any{"openIdConnectSecurityScheme": map[string]any{
			"openIdConnectUrl": strings.TrimSuffix(o.Issuer, "/") + "/.well-known/openid-configuration",
			"description":      "A token of " + o.Issuer + " with audience " + audience}}
		requirements = append(requirements, map[string]any{"schemes": map[string]any{"oauth": map[string]any{"list": []string{}}}})
	}
	card["securityRequirements"] = requirements
	w.Header().Set("Cache-Control", "private, max-age=60")
	writeJSON(w, http.StatusOK, card)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type a2aRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (h *Handler) writeA2AError(w http.ResponseWriter, id json.RawMessage, rpc bool, e *a2aError) {
	if rpc {
		if len(id) == 0 {
			id = json.RawMessage("null")
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": e.code, "message": e.msg}})
		return
	}
	writeJSON(w, e.status, map[string]any{"error": map[string]any{"code": e.status, "status": strings.ToUpper(strings.ReplaceAll(http.StatusText(e.status), " ", "_")), "message": e.msg}})
}

func (h *Handler) serveA2ARPC(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall) {
	var req a2aRPCRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.AgentA2ARequestMaxBytes)).Decode(&req); err != nil {
		h.writeA2AError(w, nil, true, &a2aError{-32700, http.StatusBadRequest, "parse error"})
		return
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		h.writeA2AError(w, req.ID, true, &a2aError{-32600, http.StatusBadRequest, "invalid request"})
		return
	}
	var ref struct {
		ID            string `json:"id"`
		ContextID     string `json:"contextId"`
		PageSize      *int32 `json:"pageSize"`
		PageToken     string `json:"pageToken"`
		Status        string `json:"status"`
		HistoryLength *int32 `json:"historyLength"`
	}
	var send a2aSendParams
	switch req.Method {
	case "SendMessage", "SendStreamingMessage":
		if json.Unmarshal(req.Params, &send) != nil {
			h.writeA2AError(w, req.ID, true, errA2AParams("invalid params"))
			return
		}
	case "GetTask", "ListTasks", "CancelTask", "SubscribeToTask":
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &ref) != nil {
			h.writeA2AError(w, req.ID, true, errA2AParams("invalid params"))
			return
		}
	case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs",
		"ListTaskPushNotificationConfig", "DeleteTaskPushNotificationConfig":
		out, e := h.a2aPushRPC(r.Context(), s, c, req.Method, req.Params)
		if e != nil {
			h.writeA2AError(w, req.ID, true, e)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": out})
		return
	default:
		h.writeA2AError(w, req.ID, true, &a2aError{-32601, http.StatusNotFound, "method not found"})
		return
	}
	ctx := r.Context()
	var out any
	var e *a2aError
	switch req.Method {
	case "SendMessage":
		var t agentstore.Handoff
		if t, e = h.a2aSend(ctx, s, c, send); e == nil {
			out = map[string]any{"task": a2aTaskOf(t, h.a2aBase(c.app))}
		}
	case "SendStreamingMessage":
		t, e := h.a2aSend(ctx, s, c, send)
		if e != nil {
			h.writeA2AError(w, req.ID, true, e)
			return
		}
		h.a2aStream(w, r, s, c, t, req.ID)
		return
	case "GetTask":
		var t agentstore.Handoff
		if t, e = h.a2aGet(ctx, s, c, ref.ID); e == nil {
			out = a2aTaskOf(t, h.a2aBase(c.app))
		}
	case "ListTasks":
		out, e = h.a2aList(ctx, s, c, ref.ContextID, ref.Status, ref.PageToken, ref.PageSize)
	case "CancelTask":
		var t agentstore.Handoff
		if t, e = h.a2aCancel(ctx, s, c, ref.ID); e == nil {
			out = a2aTaskOf(t, h.a2aBase(c.app))
		}
	case "SubscribeToTask":
		t, e := h.a2aGet(ctx, s, c, ref.ID)
		if e == nil && a2aTerminal(t) {
			e = errA2AUnsupported("the task has already ended; read it with GetTask")
		}
		if e != nil {
			h.writeA2AError(w, req.ID, true, e)
			return
		}
		h.a2aStream(w, r, s, c, t, req.ID)
		return
	}
	if e != nil {
		h.writeA2AError(w, req.ID, true, e)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": out})
}

// serveA2AREST is the HTTP+JSON binding: /message:send, /message:stream,
// /tasks, /tasks/{id}, /tasks/{id}:cancel and /tasks/{id}:subscribe.
func (h *Handler) serveA2AREST(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall, rest string) {
	ctx := r.Context()
	switch {
	case r.Method == http.MethodPost && (rest == "/message:send" || rest == "/message:stream"):
		var send a2aSendParams
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.AgentA2ARequestMaxBytes)).Decode(&send); err != nil {
			h.writeA2AError(w, nil, false, errA2AParams("invalid request body"))
			return
		}
		t, e := h.a2aSend(ctx, s, c, send)
		if e != nil {
			h.writeA2AError(w, nil, false, e)
			return
		}
		if rest == "/message:stream" {
			h.a2aStream(w, r, s, c, t, nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"task": a2aTaskOf(t, h.a2aBase(c.app))})
	case r.Method == http.MethodGet && rest == "/tasks":
		q := r.URL.Query()
		var size *int32
		if v := q.Get("pageSize"); v != "" {
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil {
				h.writeA2AError(w, nil, false, errA2AParams("pageSize must be a number"))
				return
			}
			n32 := int32(n)
			size = &n32
		}
		out, e := h.a2aList(ctx, s, c, q.Get("contextId"), q.Get("status"), q.Get("pageToken"), size)
		if e != nil {
			h.writeA2AError(w, nil, false, e)
			return
		}
		writeJSON(w, http.StatusOK, out)
	case strings.HasPrefix(rest, "/tasks/"):
		h.serveA2ATask(w, r, s, c, strings.TrimPrefix(rest, "/tasks/"))
	case strings.Contains(rest, "pushNotificationConfigs"):
		h.writeA2AError(w, nil, false, errA2ANoPush)
	default:
		h.writeA2AError(w, nil, false, &a2aError{-32601, http.StatusNotFound, "no such A2A operation"})
	}
}

func (h *Handler) serveA2ATask(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall, ref string) {
	ctx := r.Context()
	if id, cfg, ok := strings.Cut(ref, "/pushNotificationConfigs"); ok && (cfg == "" || strings.HasPrefix(cfg, "/")) {
		h.serveA2APush(w, r, s, c, id, strings.TrimPrefix(cfg, "/"))
		return
	}
	if id, name, ok := strings.Cut(ref, "/files/"); ok && r.Method == http.MethodGet {
		h.a2aResultFile(w, r, s, c, id, name)
		return
	}
	id, verb, _ := strings.Cut(ref, ":")
	if strings.Contains(id, "/") {
		h.writeA2AError(w, nil, false, &a2aError{-32601, http.StatusNotFound, "no such A2A operation"})
		return
	}
	var t agentstore.Handoff
	var e *a2aError
	switch {
	case r.Method == http.MethodGet && verb == "":
		t, e = h.a2aGet(ctx, s, c, id)
	case r.Method == http.MethodPost && verb == "cancel":
		t, e = h.a2aCancel(ctx, s, c, id)
	case r.Method == http.MethodGet && verb == "subscribe":
		if t, e = h.a2aGet(ctx, s, c, id); e == nil && a2aTerminal(t) {
			e = errA2AUnsupported("the task has already ended; read it with GET /tasks/{id}")
		}
		if e == nil {
			h.a2aStream(w, r, s, c, t, nil)
			return
		}
	default:
		e = &a2aError{-32601, http.StatusNotFound, "no such A2A operation"}
	}
	if e != nil {
		h.writeA2AError(w, nil, false, e)
		return
	}
	writeJSON(w, http.StatusOK, a2aTaskOf(t, h.a2aBase(c.app)))
}

// a2aSend offers a new task. A follow-up message on a task waits for
// input-required (slice 5b). Unless returnImmediately, it waits a short
// while for the receiver to finish.
func (h *Handler) a2aSend(ctx context.Context, s a2aStore, c a2aCall, p a2aSendParams) (agentstore.Handoff, *a2aError) {
	var push *a2aPushWire
	if p.Configuration != nil && len(p.Configuration.TaskPushNotificationConfig) > 0 && string(p.Configuration.TaskPushNotificationConfig) != "null" {
		push = new(a2aPushWire)
		if json.Unmarshal(p.Configuration.TaskPushNotificationConfig, push) != nil {
			return agentstore.Handoff{}, errA2AParams("configuration.taskPushNotificationConfig is invalid")
		}
		if _, e := a2aPushConfig(*push, "", ""); e != nil {
			return agentstore.Handoff{}, e
		}
	}
	t, e := h.a2aSendMessage(ctx, s, c, p)
	if e == nil && push != nil {
		_, e = h.a2aSetPush(ctx, s, c, t.ID, *push)
	}
	return t, e
}

func (h *Handler) a2aSendMessage(ctx context.Context, s a2aStore, c a2aCall, p a2aSendParams) (agentstore.Handoff, *a2aError) {
	m := p.Message
	switch {
	case m.MessageID == "" || len(m.MessageID) > a2aMessageMax:
		return agentstore.Handoff{}, errA2AParams(fmt.Sprintf("message.messageId is required, at most %d bytes", a2aMessageMax))
	case m.Role != "ROLE_USER":
		return agentstore.Handoff{}, errA2AParams("message.role must be ROLE_USER")
	case len(m.ContextID) > 128:
		return agentstore.Handoff{}, errA2AParams("message.contextId is at most 128 bytes")
	}
	if m.TaskID != "" {
		return h.a2aAnswer(ctx, s, c, p)
	}
	skill, e := a2aSkill(p, c.card.Card)
	if e != nil {
		return agentstore.Handoff{}, e
	}
	var skillID string
	if skill != nil {
		skillID = skill.ID
	}
	task, files, e := a2aTaskRequest(m, skillID)
	if e != nil {
		return agentstore.Handoff{}, e
	}
	if e := checkA2AInput(skill, task); e != nil {
		return agentstore.Handoff{}, e
	}
	if len(files) > 0 && h.Files == nil {
		return agentstore.Handoff{}, errA2AContent("file parts are unavailable")
	}
	contract, err := agentcard.HandoffContract(skill, nil, nil)
	if err != nil {
		return agentstore.Handoff{}, errA2AParams(err.Error())
	}
	body, err := handoffContent(task)
	if err != nil {
		return agentstore.Handoff{}, errA2AParams(err.Error())
	}
	consumer, err := s.A2AConsumer(ctx, c.app, c.caller, true)
	if err != nil {
		return agentstore.Handoff{}, h.a2aStoreError(err)
	}
	contextID := m.ContextID
	if contextID == "" {
		contextID = uuid.NewSHA1(uuid.MustParse(consumer), []byte(m.MessageID)).String()
	}
	t, err := s.CreateA2ATask(ctx, consumer, agentstore.A2AOffer{App: c.app, Caller: c.caller, MessageID: m.MessageID, ContextID: contextID,
		Request: body, Lifetime: api.AgentHandoffDefaultSeconds * time.Second, Skill: skillID, Contract: contract, Files: a2aFileNames(files),
		Chain: h.a2aInboundChain(m, c.app), Missions: h.A2AMissions != nil && h.A2AMissions(ctx, c.app)},
		h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return agentstore.Handoff{}, h.a2aStoreError(err)
	}
	if e := h.storeA2AFiles(ctx, s, t, files); e != nil {
		return agentstore.Handoff{}, e
	}
	if p.Configuration != nil && p.Configuration.ReturnImmediately {
		return t, nil
	}
	return h.a2aWait(ctx, s, consumer, t), nil
}

// checkA2AInput holds the message's data part to the skill's declared input
// schema, as a handoff inside Gregale is.
func checkA2AInput(skill *api.AgentCardSkill, task handoffTask) *a2aError {
	if skill == nil {
		return nil
	}
	var input json.RawMessage
	if task.Context != nil {
		var err error
		if input, err = json.Marshal(task.Context); err != nil {
			return errA2AParams("the data part is invalid")
		}
	}
	if err := agentcard.CheckInput(*skill, input); err != nil {
		return errA2AParams(err.Error())
	}
	return nil
}

// a2aAnswer is a message on an existing task: the caller's answer to the
// receiving agent's question (TASK_STATE_INPUT_REQUIRED).
func (h *Handler) a2aAnswer(ctx context.Context, s a2aStore, c a2aCall, p a2aSendParams) (agentstore.Handoff, *a2aError) {
	m := p.Message
	answer, files, e := a2aTaskRequest(m, "")
	if e != nil {
		return agentstore.Handoff{}, e
	}
	if len(files) > 0 && h.Files == nil {
		return agentstore.Handoff{}, errA2AContent("file parts are unavailable")
	}
	body, err := handoffContent(answer)
	if err != nil {
		return agentstore.Handoff{}, errA2AParams(err.Error())
	}
	consumer, e := h.a2aConsumer(ctx, s, c)
	if e != nil {
		return agentstore.Handoff{}, e
	}
	if m.ContextID != "" {
		t, err := s.A2ATask(ctx, consumer, m.TaskID, h.now())
		if err != nil {
			return agentstore.Handoff{}, h.a2aStoreError(err)
		}
		if m.ContextID != t.ContextID {
			return agentstore.Handoff{}, errA2AParams("message.contextId does not match the task's contextId")
		}
	}
	t, err := s.AnswerA2ATask(ctx, consumer, m.TaskID, m.MessageID, body, a2aFileNames(files), h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return agentstore.Handoff{}, h.a2aStoreError(err)
	}
	if e := h.storeA2AFiles(ctx, s, t, files); e != nil {
		return agentstore.Handoff{}, e
	}
	if p.Configuration != nil && p.Configuration.ReturnImmediately {
		return t, nil
	}
	return h.a2aWait(ctx, s, consumer, t), nil
}

func (h *Handler) a2aWait(ctx context.Context, s a2aStore, consumer string, t agentstore.Handoff) agentstore.Handoff {
	deadline := time.Now().Add(a2aWaitMax)
	for !a2aSettled(t) && time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return t
		case <-time.After(a2aPoll):
		}
		next, err := s.A2ATask(ctx, consumer, t.ID, h.now())
		if err != nil {
			return t
		}
		t = next
	}
	return t
}

func (h *Handler) a2aStoreError(err error) *a2aError {
	var limit *agentstore.LimitError
	var refusal *agentstore.MissionRefusal
	switch {
	case errors.As(err, &refusal):
		return &a2aError{-32004, http.StatusConflict, refusal.Error()}
	case errors.Is(err, agentstore.ErrNotFound):
		return errA2ATaskNotFound
	case errors.Is(err, agentstore.ErrHandoffConflict):
		return errA2AParams("this messageId was already used for a different message")
	case errors.Is(err, agentstore.ErrA2ANotCancelable):
		return errA2ANotCancelable
	case errors.As(err, &limit):
		return &a2aError{-32004, http.StatusTooManyRequests, limit.Error()}
	case errors.Is(err, agentstore.ErrA2AFileName):
		return errA2AParams(err.Error())
	case errors.Is(err, agentstore.ErrListingSkill), errors.Is(err, agentstore.ErrSkillRequired):
		return errA2AParams(err.Error() + "; name it in metadata.skill")
	case errors.Is(err, agentstore.ErrA2ANoQuestion), errors.Is(err, agentstore.ErrSoldSkill):
		return errA2AUnsupported(err.Error())
	}
	h.warn("a2a task", "err", err)
	return errA2AInternal
}

func (h *Handler) a2aConsumer(ctx context.Context, s a2aStore, c a2aCall) (string, *a2aError) {
	consumer, err := s.A2AConsumer(ctx, c.app, c.caller, false)
	if err != nil {
		return "", h.a2aStoreError(err)
	}
	return consumer, nil
}

func (h *Handler) a2aGet(ctx context.Context, s a2aStore, c a2aCall, id string) (agentstore.Handoff, *a2aError) {
	if _, err := uuid.Parse(id); err != nil {
		return agentstore.Handoff{}, errA2ATaskNotFound
	}
	consumer, e := h.a2aConsumer(ctx, s, c)
	if e != nil {
		return agentstore.Handoff{}, e
	}
	t, err := s.A2ATask(ctx, consumer, id, h.now())
	if err != nil || t.Recipient.App != c.app {
		return agentstore.Handoff{}, errA2ATaskNotFound
	}
	return t, nil
}

func (h *Handler) a2aCancel(ctx context.Context, s a2aStore, c a2aCall, id string) (agentstore.Handoff, *a2aError) {
	if _, e := h.a2aGet(ctx, s, c, id); e != nil {
		return agentstore.Handoff{}, e
	}
	consumer, e := h.a2aConsumer(ctx, s, c)
	if e != nil {
		return agentstore.Handoff{}, e
	}
	t, err := s.CancelA2ATask(ctx, consumer, id, h.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return agentstore.Handoff{}, h.a2aStoreError(err)
	}
	return t, nil
}

func (h *Handler) a2aList(ctx context.Context, s a2aStore, c a2aCall, contextID, status, token string, size *int32) (any, *a2aError) {
	n := int32(a2aPageSize)
	if size != nil {
		if *size < 1 || *size > a2aPageMax {
			return nil, errA2AParams(fmt.Sprintf("pageSize is 1 to %d", a2aPageMax))
		}
		n = *size
	}
	empty := map[string]any{"tasks": []a2aTask{}, "nextPageToken": "", "pageSize": n, "totalSize": 0}
	consumer, e := h.a2aConsumer(ctx, s, c)
	if e == errA2ATaskNotFound {
		return empty, nil
	}
	if e != nil {
		return nil, e
	}
	var before agentstore.Handoff
	if token != "" {
		if before, e = h.a2aGet(ctx, s, c, token); e != nil {
			return nil, errA2AParams("invalid pageToken")
		}
	}
	rows, err := s.ListA2ATasks(ctx, c.app, consumer, contextID, before, n+1, h.now())
	if err != nil {
		return nil, errA2AInternal
	}
	tasks := make([]a2aTask, 0, len(rows))
	next := ""
	for i, t := range rows {
		if int32(i) == n {
			next = rows[i-1].ID
			break
		}
		if task := a2aTaskOf(t, h.a2aBase(c.app)); status == "" || task.Status.State == status {
			tasks = append(tasks, task)
		}
	}
	return map[string]any{"tasks": tasks, "nextPageToken": next, "pageSize": n, "totalSize": len(tasks)}, nil
}

// a2aStream sends the task, then each change, as server-sent events until
// the task ends or the stream reaches its time limit; the caller can then
// resubscribe. With rpcID each event is a JSON-RPC response.
func (h *Handler) a2aStream(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall, t agentstore.Handoff, rpcID json.RawMessage) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		h.writeA2AError(w, rpcID, rpcID != nil, errA2AUnsupported("streaming is unavailable"))
		return
	}
	consumer, e := h.a2aConsumer(r.Context(), s, c)
	if e != nil {
		h.writeA2AError(w, rpcID, rpcID != nil, e)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	send := func(v any) bool {
		if rpcID != nil {
			v = map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": v}
		}
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	if !send(map[string]any{"task": a2aTaskOf(t, h.a2aBase(c.app))}) {
		return
	}
	deadline := time.Now().Add(a2aStreamMax)
	for !a2aSettled(t) && time.Now().Before(deadline) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(a2aPoll):
		}
		next, err := s.A2ATask(r.Context(), consumer, t.ID, h.now())
		if err != nil {
			return
		}
		if a2aState(next) == a2aState(t) && next.InputTurns == t.InputTurns {
			continue
		}
		t = next
		task := a2aTaskOf(t, h.a2aBase(c.app))
		for _, a := range task.Artifacts {
			if !send(map[string]any{"artifactUpdate": a2aArtifactUpdate{TaskID: t.ID, ContextID: t.ContextID, Artifact: a, LastChunk: true}}) {
				return
			}
		}
		if !send(map[string]any{"statusUpdate": a2aStatusUpdate{TaskID: t.ID, ContextID: t.ContextID, Status: task.Status}}) {
			return
		}
	}
}

// storeA2AFiles stores the bytes of a message's file parts in the
// receiving account and marks them ready. A resent message finds them
// ready already.
// The task or answer they came with is delivered only once all are stored;
// after a failure the caller resends the same message to finish it.
func (h *Handler) storeA2AFiles(ctx context.Context, s a2aStore, t agentstore.Handoff, files []a2aInFile) *a2aError {
	if len(files) == 0 {
		return nil
	}
	stored, err := s.A2AFiles(ctx, t.ID)
	if err != nil {
		return h.a2aStoreError(err)
	}
	for _, in := range files {
		i := slices.IndexFunc(stored, func(f agentstore.A2AFile) bool { return f.Name == in.Name })
		if i < 0 || stored[i].Ready {
			continue
		}
		if err := h.Files.Put(ctx, agentartifacts.Key(t.Recipient.AccountID, stored[i].ID), bytes.NewReader(in.Data)); err != nil {
			h.warn("a2a file part", "err", err)
			return errA2AInternal
		}
		receipt := api.AgentArtifactReceipt{Bytes: int64(len(in.Data)), SHA256: agentartifacts.Digest(in.Data)}
		if err := s.FinishA2AFile(ctx, t.ID, stored[i].ID, receipt); err != nil {
			return h.a2aStoreError(err)
		}
	}
	return nil
}

// a2aResultFile serves a file a completed task returned, to the caller
// that owns the task.
func (h *Handler) a2aResultFile(w http.ResponseWriter, r *http.Request, s a2aStore, c a2aCall, id, name string) {
	consumer, e := h.a2aConsumer(r.Context(), s, c)
	if e == nil && h.Files == nil {
		e = errA2ATaskNotFound
	}
	if e != nil {
		h.writeA2AError(w, nil, false, e)
		return
	}
	account, f, err := s.A2AResultFile(r.Context(), consumer, id, name, h.now())
	if err != nil {
		h.writeA2AError(w, nil, false, h.a2aStoreError(err))
		return
	}
	b, err := agentartifacts.Read(r.Context(), h.Files, account, f.ID, f.SHA256)
	if err != nil {
		h.warn("a2a result file", "err", err)
		h.writeA2AError(w, nil, false, errA2AInternal)
		return
	}
	kind := mime.TypeByExtension(path.Ext(f.Name))
	if kind == "" {
		kind = "application/octet-stream"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": f.Name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(b)
}
