package runfiles

import (
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reqbudget"
)

// BudgetedHandler gives binary transfers their central, bounded transfer
// budget and gives sandbox transfers the time allowed by their operation.
// All paths preserve caller cancellation and any earlier parent deadline.
func BudgetedHandler(next http.Handler, ordinary reqbudget.MiddlewareConfig) (http.Handler, error) {
	transfer := ordinary
	transfer.Default = api.ExecutionFileUploadTimeout
	transfer.Max = api.ExecutionFileUploadTimeout
	transfer.DefaultFor = nil
	transfer, err := reqbudget.NewMiddlewareConfig(transfer)
	if err != nil {
		return nil, err
	}
	normalHandler := ordinary.Middleware(next)
	transferHandler := transfer.Middleware(next)

	sandbox := ordinary
	sandbox.Default = api.SandboxSourceUploadTimeout + sandboxResponseHeadroom
	sandbox.Max = api.SandboxArchiveDownloadMaxTimeout
	sandbox.DefaultFor = sandboxRequestBudget
	sandboxHandler := sandbox.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadline, _ := r.Context().Deadline()
		controller := http.NewResponseController(w)
		_ = controller.SetWriteDeadline(deadline.Add(sandboxResponseHeadroom))
		if r.URL.Path == sandboxSourceUploadPath {
			_ = controller.SetReadDeadline(deadline)
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case isTransferRequest(r):
			transferHandler.ServeHTTP(w, r)
		case sandboxRequestBudget(r) > 0:
			sandboxHandler.ServeHTTP(w, r)
		default:
			normalHandler.ServeHTTP(w, r)
		}
	}), nil
}

const (
	sandboxSourceUploadPath = "/v1/sandbox-snapshots/source"
	sandboxResponseHeadroom = 5 * time.Second
)

func sandboxRequestBudget(r *http.Request) time.Duration {
	path := r.URL.Path
	switch r.Method {
	case http.MethodPost:
		switch {
		case path == sandboxSourceUploadPath:
			return api.SandboxSourceUploadTimeout + sandboxResponseHeadroom
		case sandboxOperationPath(path, "/v1/sandboxes/", "checkout"):
			return api.SandboxCheckoutTimeout + sandboxResponseHeadroom
		case sandboxOperationPath(path, "/v1/sandbox-jobs/", "workspace-source"):
			return api.SandboxDataTimeout
		}
	case http.MethodGet, http.MethodHead:
		switch {
		case sandboxOperationPath(path, "/v1/sandbox-snapshots/", "archive"):
			return api.SandboxArchiveDownloadMaxTimeout
		case r.Method == http.MethodGet && sandboxOperationPath(path, "/v1/sandbox-jobs/", "patch"):
			return api.SandboxCheckoutTimeout + sandboxResponseHeadroom
		}
	}
	return 0
}

func sandboxOperationPath(path, prefix, operation string) bool {
	rest, ok := strings.CutPrefix(path, prefix)
	id, suffix, found := strings.Cut(rest, "/")
	return ok && found && id != "" && suffix == operation
}

// isConversationFile: a file going to or from a conversation with a hosted
// agent, for its owner or for a web page (ADR-20261224213000 amendment 6).
func isConversationFile(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/agent-chat/")
	if !ok {
		if rest, ok = strings.CutPrefix(r.URL.Path, "/v1/agent-conversations/"); !ok {
			return false
		}
		if _, rest, ok = strings.Cut(rest, "/"); !ok {
			return false
		}
	}
	switch r.Method {
	case http.MethodPost:
		return rest == "files"
	case http.MethodGet, http.MethodHead:
		message, ok := strings.CutPrefix(rest, "messages/")
		seq, name, found := strings.Cut(message, "/files/")
		return ok && found && seq != "" && !strings.Contains(seq, "/") && name != ""
	}
	return false
}

func isTransferRequest(r *http.Request) bool {
	if isConversationFile(r) {
		return true
	}
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/apps/") && strings.Contains(r.URL.Path, "/run-artifact-deliveries/") {
		return len(strings.Split(strings.Trim(r.URL.Path, "/"), "/")) == 5
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		return false
	}
	id, ok := strings.CutPrefix(r.URL.Path, "/v1/execution-files/")
	if !ok {
		return false
	}
	id, ok = strings.CutSuffix(id, "/content")
	return ok && id != "" && !strings.Contains(id, "/")
}
