package sandboxes

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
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
	result, prob := h.checkout(ctx, acct, id, req, CanAccessLinkedApp(r, acct))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if h.WorkspaceCaptures != nil {
		body, err := json.Marshal(result)
		if err == nil {
			source := api.SandboxJobWorkspaceSource{SandboxID: result.SandboxID, Workdir: result.Workdir}
			key := workspaceCheckoutKey(source)
			// Use a fingerprinted receipt so the expiry index also covers it.
			fingerprint := sha256.Sum256(body)
			_, err = h.WorkspaceCaptures.ReserveIdempotentRequest(ctx, acct.ID, key, fingerprint[:], time.Minute)
			if err == nil {
				err = h.WorkspaceCaptures.PutIdempotent(ctx, acct.ID, key, http.StatusOK, body)
			}
		}
		if err != nil {
			api.WriteProblem(w, h.problem(acct, "sandbox.checkout.record", err))
			return
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, result)
}

func workspaceCheckoutKey(source api.SandboxJobWorkspaceSource) string {
	return agentstore.SandboxCheckoutReceiptPrefix + source.SandboxID + "\n" + source.Workdir
}

func (h *Handler) checkout(ctx context.Context, acct state.Account, id string, req api.SandboxCheckoutRequest, appReadAllowed bool) (api.SandboxCheckout, *api.Problem) {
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
	return h.checkoutArchive(ctx, acct, sb, req)
}

func (h *Handler) checkoutArchive(ctx context.Context, acct state.Account, sb agentstore.Sandbox, req api.SandboxCheckoutRequest) (api.SandboxCheckout, *api.Problem) {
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
	source, prob := h.OpenCheckout(ctx, acct, req, limit)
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
	if canonicalSandboxSHA(req.Ref) && req.Ref != commit {
		return out, api.ErrSourceRefUnavailable("the checkout did not resolve to the requested commit")
	}
	directory := "checkout-" + uuid.NewString()
	if err := h.PublishCheckout(ctx, sb.ID, view.Token, directory, file); err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) {
			return out, &remote.Problem
		}
		return out, h.problem(acct, "sandbox.checkout.hydrate", err)
	}
	return api.SandboxCheckout{
		SandboxID: sb.ID, Repository: source.Repository, Ref: source.Ref, CommitSHA: commit,
		Workdir: path.Join("/workspace", directory, root),
	}, nil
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
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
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
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
				r == '-' || r == '_' || r == '.')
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
	stage := "." + directory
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
