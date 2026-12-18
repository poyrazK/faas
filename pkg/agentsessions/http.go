package agentsessions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workflowstart"
)

// Zero in the stored limits means omitted. Never silently convert an
// explicitly zero (or null) spending limit into an unlimited session.
func sessionOptions(dec *json.Decoder) (Options, bool) {
	var body *struct {
		Lifetime int                        `json:"lifetimeSeconds"`
		Budget   map[string]json.RawMessage `json:"budget"`
	}
	if dec.Decode(&body) != nil || body == nil || dec.Decode(new(any)) != io.EOF {
		return Options{}, false
	}
	opts := Options{LifetimeSeconds: body.Lifetime}
	for name, raw := range body.Budget {
		var limit float64
		if json.Unmarshal(raw, &limit) != nil || limit <= 0 {
			return Options{}, false
		}
		var dst any
		switch name {
		case "maxRuns":
			dst = &opts.Budget.MaxRuns
		case "maxTokens":
			dst = &opts.Budget.MaxTokens
		case "maxCostUSD":
			dst = &opts.Budget.MaxCostUSD
		case "maxToolCalls":
			dst = &opts.Budget.MaxToolCalls
		case "maxSandboxJobs":
			dst = &opts.Budget.MaxSandboxJobs
		default:
			return Options{}, false
		}
		if json.Unmarshal(raw, dst) != nil {
			return Options{}, false
		}
	}
	return opts, true
}

// Handler receives an already authorized production app. The workflow owns
// repository access, model selection and credentials. Clients supply text.
type Handler struct {
	Sessions        Store
	Workflows       workflowstart.Store
	RuntimeDisabled bool
	StartStream     StartStream
}

func (h Handler) Serve(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	w.Header().Set("Cache-Control", "no-store")
	// A retried message gets its recorded turn before any plan, tenant,
	// deployment or runtime gate: those may have changed since it was admitted.
	msg, handled := h.replayMessage(w, r, Scope{acct.ID, app.ID, r.PathValue("name")})
	if handled {
		return
	}
	if app.PlatformTenantRequired {
		api.WriteProblem(w, api.ErrWorkflowTenantIdentityUnavailable())
		return
	}
	if !acct.Plan.WorkflowsAllowed() {
		api.WriteProblem(w, api.ErrPlanWorkflowsNotAllowed(acct.Plan))
		return
	}
	if r.URL.Query().Has("environment") {
		api.WriteProblem(w, api.ErrValidation("agent sessions require the production workflow"))
		return
	}
	scope := Scope{acct.ID, app.ID, r.PathValue("name")}
	ctx, id := r.Context(), r.PathValue("session")
	runID := r.PathValue("run")
	if runID != "" && r.Method == http.MethodPost && r.PathValue("approval") == "" && strings.HasSuffix(r.URL.Path, "/model-stream") {
		h.modelStream(w, r, scope, id, runID)
		return
	}
	if runID != "" && (r.PathValue("approval") != "" || !strings.HasSuffix(r.URL.Path, "/retry")) {
		h.control(w, r, scope, id, runID)
		return
	}
	var err error
	var replay bool
	var result any
	status := http.StatusOK
	switch r.Method {
	case http.MethodGet:
		switch {
		case scope.Workflow == "":
			if h.RuntimeDisabled {
				api.WriteProblem(w, api.ErrWorkflowDeploymentUnavailable())
				return
			}
			result, err = h.discover(ctx, scope)
		case id == "":
			result, err = h.Sessions.history(ctx, scope, r.URL.Query())
		default:
			result, err = h.Sessions.Get(ctx, scope, id)
		}
	case http.MethodDelete:
		result, err = h.Sessions.Close(ctx, scope, id)
	case http.MethodPost:
		keys := r.Header.Values("Idempotency-Key")
		if len(keys) != 1 || !validKey(keys[0]) {
			api.WriteProblem(w, api.ErrValidation("supply one Idempotency-Key of 1 to 128 bytes"))
			return
		}
		if id == "" {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
			dec.DisallowUnknownFields()
			opts, valid := sessionOptions(dec)
			if !valid {
				api.WriteProblem(w, api.ErrValidation("invalid session options"))
				return
			}
			// A replay returns the existing session even if the workflow has
			// since been redeployed away or disabled; only new sessions are gated.
			result, replay, err = h.Sessions.Create(ctx, scope, keys[0], opts, func() error {
				if problem := h.creatable(ctx, scope); problem != nil {
					return problem
				}
				return nil
			})
			var problem *api.Problem
			if errors.As(err, &problem) {
				api.WriteProblem(w, problem)
				return
			}
			var limit *LimitError
			if errors.As(err, &limit) {
				api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "AgentSessionsLivePerApp", limit.Max, limit.Observed+1))
				return
			}
			status = http.StatusCreated
		} else {
			body := struct{ Message string }{msg}
			started, startErr := workflowstart.Start(ctx, h.Workflows, workflowstart.Request{
				Plan: acct.Plan, App: app, Workflow: scope.Workflow, RuntimeDisabled: h.RuntimeDisabled,
				AdmitCode: func(run *state.WorkflowRun, maxActive, maxParked int) (int, bool, error) {
					var active int
					turn, duplicate, sendErr := h.Sessions.send(ctx, scope, id, keys[0], body.Message, runID, func(tx pgx.Tx, input []byte) (string, error) {
						run.Input = input
						var admitErr error
						active, admitErr = state.AdmitWorkflowRunTx(ctx, tx, run, maxActive, maxParked)
						return run.ID, admitErr
					})
					result = turn
					return active, duplicate, sendErr
				},
			})
			if started.Problem != nil {
				api.WriteProblem(w, started.Problem)
				return
			}
			err, replay, status = startErr, started.Replayed, http.StatusAccepted
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		sessionProblem(w, err)
		return
	}
	if replay {
		w.Header().Set("Idempotent-Replayed", "true")
	}
	httpkit.WriteJSON(w, status, result)
}

func sessionProblem(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrMissing):
		api.WriteProblem(w, api.NewProblem(404, api.CodeNotFound, "Session not found", ErrMissing.Error()))
	case errors.Is(err, ErrInvalid):
		api.WriteProblem(w, api.ErrValidation("invalid agent session options, message or approval"))
	case errors.Is(err, ErrConflict), errors.Is(err, ErrBusy), errors.Is(err, ErrEnded), errors.Is(err, errRetry), errors.Is(err, errNotPending):
		api.WriteProblem(w, api.NewProblem(409, api.CodeConflict, "Agent session conflict", err.Error()))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not access agent session"))
	}
}

// replayMessage reads a message or retry POST, and answers it when its
// Idempotency-Key already admitted a turn. Otherwise it returns the message
// for the normal path. Requests it cannot parse are left to that path, which
// reports them after its gates.
func (h Handler) replayMessage(w http.ResponseWriter, r *http.Request, scope Scope) (string, bool) {
	id, runID := r.PathValue("session"), r.PathValue("run")
	retry := runID != "" && r.PathValue("approval") == "" && strings.HasSuffix(r.URL.Path, "/retry")
	if r.Method != http.MethodPost || id == "" || (runID != "" && !retry) {
		return "", false
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 || !validKey(keys[0]) {
		return "", false
	}
	var body struct {
		Message string `json:"message"`
	}
	if !retry {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
			api.WriteProblem(w, api.ErrValidation("expected a message"))
			return "", true
		}
	}
	turn, found, err := h.Sessions.Replayed(r.Context(), scope, id, keys[0], body.Message, runID)
	if errors.Is(err, ErrMissing) || (err == nil && !found) {
		// Unknown sessions are reported after the gates, as before.
		return body.Message, false
	}
	if err != nil {
		sessionProblem(w, err)
		return "", true
	}
	w.Header().Set("Idempotent-Replayed", "true")
	httpkit.WriteJSON(w, http.StatusAccepted, turn)
	return "", true
}

// creatable admits a new session only for an enabled, deployed code workflow
// that opted in as a session agent, the same rule the catalog shows.
func (h Handler) creatable(ctx context.Context, scope Scope) *api.Problem {
	if h.RuntimeDisabled {
		return api.ErrWorkflowDeploymentUnavailable()
	}
	agents, err := h.discover(ctx, scope)
	if err != nil {
		return api.ErrCapacity("could not check the workflow")
	}
	if !slices.Contains(agents.Items, scope.Workflow) {
		return api.ErrWorkflowDefinitionNotFound()
	}
	return nil
}
