package sandboxes

// The kinds of one-call run a batch or schedule starts: a browser run
// (ADR-20261226110000) and a desktop run (ADR-20261215080439 amendment 10).
// browser_run_batches.go has their routes, browser_run_batch_worker.go the
// worker.

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/desktoprun"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunKind is a kind of one-call run; its methods are the routes of its
// batches and schedules.
type RunKind struct {
	id string
	// path starts one run, and noun names it in a refusal.
	path, noun string
	on         func(*Handler) bool
	allowed    func(*Handler, state.Account) bool

	unavailable     func() *api.Problem
	batchMissing    func() *api.Problem
	scheduleMissing func(name string) *api.Problem
	// Why an item failed before it had a run.
	waitExpired, keyEnded, notStarted string

	decodeBatch    func(http.ResponseWriter, *http.Request) (laterRun, bool)
	decodeSchedule func(http.ResponseWriter, *http.Request) (laterRun, bool)
	// check refuses what the kind's own route would refuse for the run with
	// these inputs; start starts it.
	check func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string) *api.Problem
	start func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string,
		item *agentstore.BrowserRunItem) (retry bool, p *api.Problem)
}

// laterRun is a batch or schedule request: its run, and what a run takes
// that a stored one may not have.
type laterRun struct {
	run         any
	credentials []api.SandboxCredential
	// inputs and refusal are a batch's: refusal is why the inputs do not fit
	// the run, or "".
	inputs  []map[string]string
	refusal string
	// The rest are a schedule's.
	cron, timezone string
	paused         bool
}

// BrowserRunKind is browser runs.
var BrowserRunKind = RunKind{id: agentstore.RunKindBrowser, path: "/v1/browser-runs", noun: "browser runs",
	on: func(h *Handler) bool { return h.BrowserRuns && h.BrowserBatches },
	allowed: func(h *Handler, acct state.Account) bool {
		return h.BrowserRunsAllowed == nil || h.BrowserRunsAllowed(acct)
	},
	unavailable: api.ErrBrowserRunBatchUnavailable, batchMissing: api.ErrBrowserRunBatchNotFound, scheduleMissing: api.ErrBrowserRunScheduleNotFound,
	waitExpired: api.CodeBrowserRunItemWaitExpired, keyEnded: api.CodeBrowserRunItemKeyEnded, notStarted: api.CodeBrowserRunItemRunNotStarted,
	decodeBatch: func(w http.ResponseWriter, r *http.Request) (laterRun, bool) {
		var body api.SandboxBrowserRunBatchRequest
		ok := httpkit.DecodeJSONLimit(w, r, &body, api.SandboxBrowserRunBatchMaxBytes)
		return laterRun{run: body.Run, credentials: body.Run.Credentials, inputs: body.Inputs, refusal: browserBatchRefusal(body)}, ok
	},
	decodeSchedule: func(w http.ResponseWriter, r *http.Request) (laterRun, bool) {
		var body api.SandboxBrowserRunScheduleRequest
		ok := httpkit.DecodeJSONLimit(w, r, &body, runRequestMaxBytes)
		return laterRun{run: body.Run, credentials: body.Run.Credentials, cron: body.Cron, timezone: body.Timezone, paused: body.Paused}, ok
	},
	check: func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string) *api.Problem {
		body, p := browserRunFor(raw, inputs)
		if p == nil {
			_, p = h.prepareBrowserRun(r, runs, acct, &body)
		}
		return p
	},
	start: func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string,
		item *agentstore.BrowserRunItem) (bool, *api.Problem) {
		body, p := browserRunFor(raw, inputs)
		if p != nil {
			return false, p
		}
		_, _, retry, p := h.startBrowserRun(r, runs, acct, body, item)
		return retry, p
	},
}

// DesktopRunKind is computer-use runs that open their own desktop.
var DesktopRunKind = RunKind{id: agentstore.RunKindDesktop, path: "/v1/desktop-runs", noun: "desktop runs",
	on: func(h *Handler) bool { return h.DesktopRuns && h.DesktopBatches },
	allowed: func(h *Handler, acct state.Account) bool {
		return h.DesktopRunsAllowed == nil || h.DesktopRunsAllowed(acct)
	},
	unavailable: api.ErrDesktopRunBatchUnavailable, batchMissing: api.ErrDesktopRunBatchNotFound, scheduleMissing: api.ErrDesktopRunScheduleNotFound,
	waitExpired: api.CodeDesktopRunItemWaitExpired, keyEnded: api.CodeDesktopRunItemKeyEnded, notStarted: api.CodeDesktopRunItemRunNotStarted,
	decodeBatch: func(w http.ResponseWriter, r *http.Request) (laterRun, bool) {
		var body api.SandboxDesktopRunBatchRequest
		ok := httpkit.DecodeJSONLimit(w, r, &body, api.SandboxBrowserRunBatchMaxBytes)
		out := laterRun{run: body.Run, credentials: body.Run.Credentials, inputs: body.Inputs}
		if len(body.Inputs) > 0 {
			out.refusal = placeholderRefusal(body.Inputs[0], desktoprun.Recipe{Goal: body.Run.Goal}, "goal")
		}
		return out, ok
	},
	decodeSchedule: func(w http.ResponseWriter, r *http.Request) (laterRun, bool) {
		var body api.SandboxDesktopRunScheduleRequest
		ok := httpkit.DecodeJSONLimit(w, r, &body, runRequestMaxBytes)
		return laterRun{run: body.Run, credentials: body.Run.Credentials, cron: body.Cron, timezone: body.Timezone, paused: body.Paused}, ok
	},
	check: func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string) *api.Problem {
		body, p := desktopRunFor(raw, inputs)
		if p == nil {
			_, p = h.prepareDesktopRun(r, runs, acct, &body)
		}
		return p
	},
	start: func(h *Handler, r *http.Request, runs RunStore, acct state.Account, raw json.RawMessage, inputs map[string]string,
		item *agentstore.BrowserRunItem) (bool, *api.Problem) {
		body, p := desktopRunFor(raw, inputs)
		if p != nil {
			return false, p
		}
		_, _, retry, p := h.startDesktopRun(r, runs, acct, body, item)
		return retry, p
	},
}

// runKindOf is the kind a row has, switched on or not.
func runKindOf(id string) RunKind {
	if id == DesktopRunKind.id {
		return DesktopRunKind
	}
	return BrowserRunKind
}

// runKinds are the kinds whose batches and schedules are switched on, as
// their rows name them.
func (h *Handler) runKinds() []string {
	var kinds []string
	for _, k := range []RunKind{BrowserRunKind, DesktopRunKind} {
		if k.on(h) {
			kinds = append(kinds, k.id)
		}
	}
	return kinds
}

// browserRunFor is a stored run with one item's inputs: the recipe's, or the
// values of the goal's and start_url's placeholders.
func browserRunFor(raw json.RawMessage, inputs map[string]string) (api.SandboxBrowserRunRequest, *api.Problem) {
	var body api.SandboxBrowserRunRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		return body, api.ErrInternal("the stored run could not be read")
	}
	switch {
	case len(inputs) == 0:
	case body.Recipe != "":
		body.Inputs = inputs
	default:
		run := desktoprun.Recipe{Goal: body.Goal, StartURL: body.StartURL}.Render(inputs)
		body.Goal, body.StartURL = run.Goal, run.StartURL
	}
	return body, nil
}

// desktopRunFor is a stored desktop run with one item's values in its goal.
func desktopRunFor(raw json.RawMessage, inputs map[string]string) (api.SandboxDesktopOneCallRunRequest, *api.Problem) {
	var body api.SandboxDesktopOneCallRunRequest
	if err := json.Unmarshal(raw, &body); err != nil {
		return body, api.ErrInternal("the stored run could not be read")
	}
	body.Goal = api.FillSandboxBrowserRunInputs(body.Goal, inputs)
	return body, nil
}

// browserBatchRefusal says why a batch's inputs do not fit its browser run,
// or "".
func browserBatchRefusal(body api.SandboxBrowserRunBatchRequest) string {
	if len(body.Run.Inputs) > 0 {
		return "a batch's inputs go beside run, one object for each run"
	}
	if body.Run.Recipe != "" || len(body.Inputs) == 0 {
		return "" // The recipe checks its own.
	}
	return placeholderRefusal(body.Inputs[0], desktoprun.Recipe{Goal: body.Run.Goal, StartURL: body.Run.StartURL}, "goal and start_url")
}

// placeholderRefusal says that inputs are not exactly run's placeholders,
// which are in where, or "".
func placeholderRefusal(inputs map[string]string, run desktoprun.Recipe, where string) string {
	given, used := slices.Sorted(maps.Keys(inputs)), run.Placeholders()
	if slices.Equal(given, used) {
		return ""
	}
	return fmt.Sprintf("inputs must name exactly the {{name}} placeholders of %s: they use [%s], inputs have [%s]",
		where, strings.Join(used, ", "), strings.Join(given, ", "))
}
