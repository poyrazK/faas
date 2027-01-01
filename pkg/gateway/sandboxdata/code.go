package sandboxdata

import (
	"cmp"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// The code interpreter's routes (ADR-20261027090013 step 14). They need a
// session booted from an image with the driver, the code-interpreter
// preset; any other session answers 422 sandbox_unsupported.

// codeLanguage is a kernel's language and the default context it has.
type codeLanguage struct{ name, context string }

// codeLanguages are the languages a code context can run, by every name a
// caller may use: the driver's name, and the default context a run without
// one goes to. JavaScript and TypeScript share a kernel, so they share a
// default context too. The empty ID is the driver's own default, Python's.
var codeLanguages = map[string]codeLanguage{
	"":           {"", ""},
	"python":     {"python", ""},
	"javascript": {"javascript", "defaultjs"},
	"js":         {"javascript", "defaultjs"},
	"typescript": {"typescript", "defaultjs"},
	"ts":         {"typescript", "defaultjs"},
	"bash":       {"bash", "defaultbash"},
}

// codeLanguageProblem refuses a language no kernel runs.
func codeLanguageProblem() *api.Problem {
	return api.ErrSandboxUnsupported("language", "code contexts run python, javascript, typescript and bash")
}

// runLanguage is the language a run asks for. A context has its own, so a
// run names one or the other: code must never run in a language it was not
// written for.
func runLanguage(body codeRunBody) (codeLanguage, *api.Problem) {
	if body.Context != "" && body.Language != "" {
		return codeLanguage{}, api.ErrValidation("context and language cannot both be set: a context runs code in the language it was created with")
	}
	language, ok := codeLanguages[body.Language]
	if !ok {
		return codeLanguage{}, codeLanguageProblem()
	}
	return language, nil
}

// codeDefaultContextProblem names what a session's image lacks. Its driver
// makes a language's default context on first use; one from before the
// language does not know the context.
func codeDefaultContextProblem(prob *api.Problem, asked, language string) *api.Problem {
	if prob == nil || asked != "" || codeLanguages[language].context == "" || prob.Code != api.CodeSandboxEntryNotFound {
		return prob
	}
	return api.ErrSandboxUnsupported("language "+language, "this session's image runs python only. Start a new session")
}

// codeRunBody is POST /v1/sandboxes/{id}/code.
type codeRunBody struct {
	Code          string `json:"code"`
	Context       string `json:"context,omitempty"`
	Language      string `json:"language,omitempty"`
	TimeoutMillis int64  `json:"timeout_ms,omitempty"`
	// Envs are this run's own variables, over the session's.
	Envs map[string]string `json:"envs,omitempty"`
}

// CodeLogs are a run's stdout and stderr, in the chunks they came in.
type CodeLogs struct {
	Stdout []string `json:"stdout"`
	Stderr []string `json:"stderr"`
}

// CodeExecution answers a run: its rich results, its logs, the error it
// raised, and its execution count.
type CodeExecution struct {
	Results         []sandboxproto.CodeOutput `json:"results"`
	Logs            CodeLogs                  `json:"logs"`
	Error           *sandboxproto.CodeError   `json:"error,omitempty"`
	ExecutionCount  *int                      `json:"execution_count,omitempty"`
	TimedOut        bool                      `json:"timed_out,omitempty"`
	OutputTruncated bool                      `json:"output_truncated,omitempty"`
}

func codeExecution(raw json.RawMessage, logs CodeLogs) CodeExecution {
	var res sandboxproto.CodeRunResult
	_ = json.Unmarshal(raw, &res)
	if res.Results == nil {
		res.Results = []sandboxproto.CodeOutput{}
	}
	if logs.Stdout == nil {
		logs.Stdout = []string{}
	}
	if logs.Stderr == nil {
		logs.Stderr = []string{}
	}
	return CodeExecution{Results: res.Results, Logs: logs, Error: res.Error, ExecutionCount: res.ExecutionCount,
		TimedOut: res.TimedOut, OutputTruncated: res.OutputTruncated}
}

// codeRun runs code in a context; with Accept: text/event-stream its stdout,
// stderr and rich outputs stream before the execution.
func (h *Handler) codeRun(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body codeRunBody
	if !httpkit.DecodeJSONLimit(w, r, &body, inputRequestMaxBytes) {
		return
	}
	language, prob := runLanguage(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	req := sandboxproto.Request{Op: sandboxproto.OpCodeRun, Code: body.Code, Context: cmp.Or(body.Context, language.context), CodeEnv: body.Envs,
		TimeoutMillis: min(defaultExecTimeoutMillis, c.ExecTimeoutMaxMillis), MaxOutputBytes: c.ExecOutputMaxBytes}
	if body.TimeoutMillis > 0 {
		req.TimeoutMillis = body.TimeoutMillis
	}
	if req.TimeoutMillis > c.ExecTimeoutMaxMillis {
		api.WriteProblem(w, limitProblem("timeout_ms", c.ExecTimeoutMaxMillis, req.TimeoutMillis))
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		h.codeRunStream(w, r, c, req, func(p *api.Problem) *api.Problem { return codeDefaultContextProblem(p, body.Context, body.Language) })
		return
	}
	var logs CodeLogs
	// Counted only: the logs keep each chunk as its own entry.
	stdout, stderr := newCappedOutput(req.MaxOutputBytes), newCappedOutput(req.MaxOutputBytes)
	raw, prob := h.call(r.Context(), c, req, nil, func(frameType uint32, chunk []byte) error {
		if frameType == sandboxproto.FrameStderr {
			if n := stderr.count(len(chunk)); n > 0 {
				logs.Stderr = append(logs.Stderr, text(chunk[:n]))
			}
		} else if n := stdout.count(len(chunk)); n > 0 {
			logs.Stdout = append(logs.Stdout, text(chunk[:n]))
		}
		return nil
	})
	if prob != nil {
		api.WriteProblem(w, codeDefaultContextProblem(prob, body.Context, body.Language))
		return
	}
	res := codeExecution(raw, logs)
	res.OutputTruncated = res.OutputTruncated || stdout.truncated || stderr.truncated
	httpkit.WriteJSON(w, http.StatusOK, res)
}

// codeRunStream streams a run: stdout and stderr, then each rich output as
// an "output" event as the kernel sends it, then the execution, which lists
// those outputs again. A session image from before code_run_stream answers
// "unknown op"; nothing ran, so the run goes as code_run, whose outputs come
// only in the execution.
func (h *Handler) codeRunStream(w http.ResponseWriter, r *http.Request, c sandboxtoken.Claims, req sandboxproto.Request,
	explain func(*api.Problem) *api.Problem) {
	plain := req
	req.Op = sandboxproto.OpCodeRunStream
	h.streamCallWith(w, r, c, req, func(raw json.RawMessage) any { return codeExecution(raw, CodeLogs{}) }, streamOpts{
		events: func(body []byte) (string, any, error) {
			var out sandboxproto.CodeOutput
			if err := json.Unmarshal(body, &out); err != nil {
				return "", nil, err
			}
			return "output", out, nil
		},
		explain: explain,
		fallback: func(p *api.Problem) (sandboxproto.Request, bool) {
			return plain, p.Code == api.CodeValidation && strings.Contains(p.Detail, "unknown op")
		},
	})
}

// codeContextBody is POST /v1/sandboxes/{id}/code/contexts.
type codeContextBody struct {
	Language string `json:"language,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
}

func (h *Handler) codeContextCreate(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	var body codeContextBody
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	language, ok := codeLanguages[body.Language]
	if !ok {
		api.WriteProblem(w, codeLanguageProblem())
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpCodeContext, Action: sandboxproto.CodeActionCreate,
		Language: language.name, Workdir: body.Cwd}, nil, nil)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var res sandboxproto.CodeContextResult
	_ = json.Unmarshal(raw, &res)
	httpkit.WriteJSON(w, http.StatusCreated, res.Context)
}

func (h *Handler) codeContextList(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	raw, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpCodeContext, Action: sandboxproto.CodeActionList}, nil, nil)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var res sandboxproto.CodeContextResult
	_ = json.Unmarshal(raw, &res)
	if res.Contexts == nil {
		res.Contexts = []sandboxproto.CodeContext{}
	}
	httpkit.WriteJSON(w, http.StatusOK, map[string]any{"contexts": res.Contexts})
}

// codeContextAction restarts or removes a context.
func (h *Handler) codeContextAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := h.claims(w, r)
		if !ok {
			return
		}
		if _, prob := h.call(r.Context(), c, sandboxproto.Request{Op: sandboxproto.OpCodeContext, Action: action,
			Context: r.PathValue("context")}, nil, nil); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		httpkit.WriteJSON(w, http.StatusOK, struct{}{})
	}
}
