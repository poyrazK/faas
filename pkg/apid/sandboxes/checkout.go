package sandboxes

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// CheckoutArchive is a GitHub source stream. Receipt becomes available once
// the stream has been read to EOF.
type CheckoutArchive struct {
	Body       io.ReadCloser
	Repository string
	Ref        string
	Receipt    func() (commit string, truncated bool)
}

var errCheckoutTooLarge = errors.New("repository archive exceeds its size limit")

// Checkout imports one connected GitHub repository into a new directory in a
// ready sandbox. Existing workspace files are left in place.
func (h *Handler) Checkout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	var req api.SandboxCheckoutRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, requestMaxBytes) {
		return
	}
	if prob := req.Validate(); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), api.SandboxCheckoutTimeout)
	defer cancel()
	id := r.PathValue("id")
	// A checkout puts code where the session's processes run it.
	if _, ok := h.executionSandbox(w, r, acct, "sandbox.checkout"); !ok {
		return
	}
	result, prob := h.checkout(ctx, acct, id, req, CanAccessLinkedApp(r, acct), r.Header.Get("Idempotency-Key"))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.WorkspaceCaptures != nil {
		body, err := json.Marshal(result)
		if err == nil {
			source := api.SandboxJobWorkspaceSource{SandboxID: result.SandboxID, Workdir: result.Workdir}
			record, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			err = h.WorkspaceCaptures.PutIdempotent(record, acct.ID, workspaceCheckoutKey(source), http.StatusOK, body)
		}
		if err != nil {
			api.WriteProblem(w, httpkit.CustomerCapacityProblem(h.Log, "sandbox.checkout.record",
				"Checkout receipt unavailable", "could not record the published checkout", "retry with the same idempotency key", err))
			return
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, result)
}

func workspaceCheckoutKey(source api.SandboxJobWorkspaceSource) string {
	return agentstore.SandboxCheckoutReceiptPrefix + source.SandboxID + "\n" + source.Workdir
}

func (h *Handler) checkout(ctx context.Context, acct state.Account, id string, req api.SandboxCheckoutRequest, appReadAllowed bool, key string) (api.SandboxCheckout, *api.Problem) {
	var out api.SandboxCheckout
	if h.OpenCheckout == nil || h.PublishCheckout == nil {
		return out, api.ErrCapacity("connected repository checkout is unavailable on this control-plane host")
	}
	sb, err := h.Store.Sandbox(ctx, acct.ID, id)
	if err != nil {
		return out, h.problem(acct, "sandbox.checkout", err)
	}
	if sb.RequiresAppRead && !appReadAllowed {
		return out, linkedAppAccessDenied()
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		return out, h.problem(acct, "sandbox.checkout", agentstore.ErrSandboxNotLive)
	}
	if sb.TenantID != "" {
		return out, api.ErrSandboxUnsupported("checkout", "connected repository checkout requires an account sandbox")
	}
	if sb.State != agentstore.SandboxReady && sb.State != agentstore.SandboxFrozen {
		return out, api.NewProblem(http.StatusConflict, api.CodeSandboxNotReady, "Sandbox not ready",
			"wait until the sandbox is ready before checking out a repository")
	}
	return h.checkoutArchive(ctx, acct, sb, req, key)
}

func (h *Handler) checkoutArchive(ctx context.Context, acct state.Account, sb agentstore.Sandbox, req api.SandboxCheckoutRequest, key string) (api.SandboxCheckout, *api.Problem) {
	var out api.SandboxCheckout
	idx := acct.Plan.PlanIndex()
	limit := api.AgentCheckoutArchiveMaxBytes[idx]
	if limit <= 0 {
		return out, api.ErrSandboxUnsupported("checkout", "connected repo checkout is unavailable on this plan")
	}
	view := h.view(acct, sb, true)
	if view.Token == "" {
		return out, api.ErrCapacity("could not authorize the sandbox workspace")
	}
	attemptKey := ""
	if key != "" && h.WorkspaceCaptures != nil {
		attemptKey = agentstore.SandboxCheckoutReceiptPrefix + sb.ID + "\nrequest\n" + key
	}
	attempt, err := h.readCheckoutAttempt(ctx, acct.ID, attemptKey, req)
	if err != nil {
		return out, h.problem(acct, "sandbox.checkout.attempt", err)
	}
	directory := "checkout-" + uuid.NewString()
	checkoutReq := req
	if attempt.Result.CommitSHA != "" {
		directory = path.Base(path.Dir(attempt.Result.Workdir))
		ready, err := h.checkoutPublished(ctx, sb.ID, view.Token, attempt.Result.Workdir)
		if err != nil {
			return out, h.problem(acct, "sandbox.checkout.recover", err)
		}
		if ready {
			return attempt.Result, nil
		}
		checkoutReq.Ref = attempt.Result.CommitSHA
	}
	source, prob := h.OpenCheckout(ctx, acct, checkoutReq, limit)
	if prob != nil {
		return out, prob
	}
	file, root, commit, prob := spoolCheckout(ctx, source, limit, api.AgentCheckoutExtractedMaxBytes[idx])
	if prob != nil {
		return out, prob
	}
	defer func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}()
	if canonicalSandboxSHA(checkoutReq.Ref) && checkoutReq.Ref != commit {
		return out, api.ErrSourceRefUnavailable("the checkout did not resolve to the requested commit")
	}
	workdir := path.Join("/workspace", directory, root)
	out = api.SandboxCheckout{
		SandboxID: sb.ID, Repository: source.Repository, Ref: source.Ref, CommitSHA: commit,
		Workdir: workdir,
	}
	if attempt.Result.CommitSHA != "" {
		if workdir != attempt.Result.Workdir {
			return out, api.ErrSourceRefUnavailable("the checkout did not match its recorded workspace directory")
		}
		out = attempt.Result
	} else if attemptKey != "" {
		if err := h.recordCheckoutAttempt(ctx, acct.ID, attemptKey, checkoutAttempt{Request: req, Result: out}); err != nil {
			return out, h.problem(acct, "sandbox.checkout.attempt", err)
		}
	}
	if err := h.PublishCheckout(ctx, sb.ID, view.Token, directory, file); err != nil {
		if attemptKey != "" {
			check, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			published, _ := h.checkoutPublished(check, sb.ID, view.Token, out.Workdir)
			stop()
			if published {
				return out, nil
			}
		}
		var remote *api.APIError
		if errors.As(err, &remote) && (attemptKey == "" ||
			remote.Problem.Status < 500 && remote.Problem.Code != api.CodeSandboxPathExists &&
				remote.Problem.Code != api.CodeSandboxDirectoryNotEmpty) {
			return out, &remote.Problem
		}
		if attemptKey != "" {
			return out, httpkit.CustomerCapacityProblem(h.Log, "sandbox.checkout.hydrate",
				"Checkout publication unavailable", "could not confirm the published checkout", "retry with the same idempotency key", err)
		}
		return out, h.problem(acct, "sandbox.checkout.hydrate", err)
	}
	return out, nil
}

// A pending attempt records the exact commit and destination before the guest
// publishes its directory. The directory only appears after the atomic rename.
type checkoutAttempt struct {
	Request api.SandboxCheckoutRequest
	Result  api.SandboxCheckout
}

func (h *Handler) readCheckoutAttempt(ctx context.Context, account, key string, req api.SandboxCheckoutRequest) (checkoutAttempt, error) {
	var attempt checkoutAttempt
	if key == "" {
		return attempt, nil
	}
	status, body, err := h.WorkspaceCaptures.GetIdempotent(ctx, account, key)
	if errors.Is(err, state.ErrNotFound) {
		return attempt, nil
	}
	if err != nil {
		return attempt, httpkit.CustomerCapacityProblem(h.Log, "sandbox.checkout.attempt",
			"Checkout attempt unavailable", "could not check the previous checkout attempt", "retry with the same idempotency key", err)
	}
	if status != http.StatusAccepted || json.Unmarshal(body, &attempt) != nil || !canonicalSandboxSHA(attempt.Result.CommitSHA) {
		return attempt, api.ErrCapacity("the checkout attempt could not be read")
	}
	if attempt.Request != req {
		return attempt, api.ErrIdempotencyKeyReused()
	}
	return attempt, nil
}

func (h *Handler) recordCheckoutAttempt(ctx context.Context, account, key string, attempt checkoutAttempt) error {
	body, err := json.Marshal(attempt)
	if err != nil {
		return err
	}
	reservation, err := h.WorkspaceCaptures.ReserveIdempotentRequest(ctx, account, key, nil, api.SandboxCheckoutTimeout)
	if err != nil {
		return api.ErrCapacity("could not reserve the checkout attempt")
	}
	if !reservation.Reserved {
		return api.ErrCapacity("another request is preparing this checkout; retry with the same key")
	}
	if err := h.WorkspaceCaptures.PutIdempotent(ctx, account, key, http.StatusAccepted, body); err != nil {
		h.releaseWorkspaceCapture(ctx, account, key)
		return api.ErrCapacity("could not record the checkout attempt")
	}
	return nil
}

func (h *Handler) checkoutPublished(ctx context.Context, id, token, workdir string) (bool, error) {
	if h.JobClient == nil {
		return false, api.ErrCapacity("could not check the existing sandbox workspace")
	}
	raw, err := h.JobClient.SandboxData(ctx, id, token, http.MethodGet, "/files:stat", url.Values{"path": {workdir}}, nil)
	var remote *api.APIError
	if err != nil {
		if errors.As(err, &remote) {
			if remote.Problem.Code == api.CodeSandboxEntryNotFound {
				return false, nil
			}
			if remote.Problem.Status < 500 {
				return false, &remote.Problem
			}
		}
		return false, httpkit.CustomerCapacityProblem(h.Log, "sandbox.checkout.recover",
			"Checkout recovery unavailable", "could not check the existing sandbox workspace", "retry with the same idempotency key", err)
	}
	var info sandboxproto.FileInfo
	if json.Unmarshal(raw, &info) != nil || info.Type != sandboxproto.TypeDir {
		return false, api.ErrValidation("the recorded checkout path is no longer a directory")
	}
	return true, nil
}

func spoolCheckout(ctx context.Context, source CheckoutArchive, maxArchive, maxExtracted int64) (*os.File, string, string, *api.Problem) {
	file, err := os.CreateTemp("", "gregale-sandbox-checkout-*")
	if err != nil {
		_ = source.Body.Close()
		return nil, "", "", api.ErrCapacity("could not stage the repository archive")
	}
	root, commit, err := prepareCheckout(ctx, file, source, maxArchive, maxExtracted)
	if err == nil {
		return file, root, commit, nil
	}
	_ = file.Close()
	_ = os.Remove(file.Name())
	if errors.Is(err, errCheckoutTooLarge) {
		return nil, "", "", api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation,
			"Repository archive too large", "the repository exceeds the sandbox checkout limits")
	}
	if prob := api.AsProblem(err); prob != nil {
		return nil, "", "", prob
	}
	return nil, "", "", api.ErrSourceRefUnavailable("could not read a complete GitHub archive at the resolved commit")
}

func canonicalSandboxSHA(sha string) bool {
	return len(sha) == 40 && strings.IndexFunc(sha, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	}) == -1
}

func prepareCheckout(ctx context.Context, file *os.File, source CheckoutArchive, maxArchive, maxExtracted int64) (string, string, error) {
	n, err := io.Copy(file, io.LimitReader(source.Body, maxArchive+1))
	closeErr := source.Body.Close()
	commit, truncated := source.Receipt()
	switch {
	case truncated || n > maxArchive:
		return "", "", errCheckoutTooLarge
	case err != nil || closeErr != nil:
		return "", "", errors.Join(err, closeErr)
	case !canonicalSandboxSHA(commit):
		return "", "", errors.New("invalid resolved commit")
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	root, err := checkoutArchiveRoot(ctx, file, maxExtracted)
	if err != nil {
		return "", "", err
	}
	_, err = file.Seek(0, io.SeekStart)
	return root, commit, err
}

// checkoutArchiveRoot verifies the GitHub wrapper directory and size without
// extracting anything on the control-plane host.
func checkoutArchiveRoot(ctx context.Context, archive io.Reader, maxExtracted int64) (string, error) {
	gzipReader, err := gzip.NewReader(archive)
	if err != nil {
		return "", err
	}
	defer func() { _ = gzipReader.Close() }()
	unpacked := &io.LimitedReader{R: gzipReader, N: maxExtracted + int64(api.AgentCheckoutEntriesMax)*4096 + 1}
	tarReader := tar.NewReader(unpacked)
	var root string
	var entries int
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		entries++
		if entries > api.AgentCheckoutEntriesMax || header.Size > maxExtracted {
			return "", errCheckoutTooLarge
		}
		maxExtracted -= header.Size
		root, err = checkoutEntryRoot(root, header)
		if err != nil {
			return "", err
		}
	}
	if _, err := io.Copy(io.Discard, unpacked); err != nil {
		return "", err
	}
	if unpacked.N == 0 {
		return "", errCheckoutTooLarge
	}
	if root == "" {
		return "", errors.New("archive has no repository directory")
	}
	return root, nil
}

func checkoutEntryRoot(root string, header *tar.Header) (string, error) {
	name := strings.TrimSuffix(strings.TrimPrefix(header.Name, "./"), "/")
	entryRoot, _, child := strings.Cut(name, "/")
	if !fs.ValidPath(name) || name == "." || (!child && header.Typeflag != tar.TypeDir) ||
		strings.IndexFunc(entryRoot, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') &&
				r != '-' && r != '_' && r != '.'
		}) != -1 ||
		(root != "" && root != entryRoot) {
		return "", errors.New("invalid repository archive path")
	}
	switch header.Typeflag {
	case tar.TypeDir, tar.TypeReg, tar.TypeSymlink:
		return entryRoot, nil
	default:
		return "", errors.New("unsupported repository archive entry")
	}
}

// PublishCheckout uses a distinct staging directory, so source files
// become visible at the returned path only after extraction succeeds.
func PublishCheckout(ctx context.Context, client *api.Client, id, token, directory string, archive io.Reader) error {
	stage := "." + directory + "-" + uuid.NewString()
	published := false
	defer func() {
		if !published {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_, _ = client.SandboxData(cleanup, id, token, http.MethodPost, "/files:remove", nil,
				map[string]any{"path": stage, "recursive": true})
		}
	}()
	if err := client.HydrateSandboxWorkspace(ctx, id, token, stage, archive); err != nil {
		return err
	}
	_, err := client.SandboxData(ctx, id, token, http.MethodPost, "/files:rename", nil,
		map[string]string{"from": stage, "to": directory})
	published = err == nil
	return err
}
