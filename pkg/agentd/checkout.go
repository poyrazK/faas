package agentd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// A run's checkout reaches its VM as an input drive (ADR-20261027090010 §3). agentd
// fetches the commit archive through githubd, which holds the installation
// tokens, and stores it as an input image keyed by the archive's digest. A
// small ref object maps (account, installation, repository, commit) to that
// digest, so later runs of the same commit skip GitHub, and each agent
// node's storage cache keeps the images it has used on local disk. No
// component outside the VM reads the archive's contents.

// SourceFetcher streams a commit archive; githubdgrpc.Client implements it.
type SourceFetcher interface {
	StreamSourceRef(ctx context.Context, accountID string, installationID int64, repoFullName, ref string, maxArchiveBytes int64) (*githubdgrpc.StreamSourceRefResult, error)
}

// BranchHeads reads a branch's newest commit; githubdgrpc.Client implements it.
type BranchHeads interface {
	GetBranchHead(ctx context.Context, accountID string, installationID int64, repoFullName, branch string) (sha string, found bool, err error)
}

// Checkouts prepares input drives.
type Checkouts struct {
	Source SourceFetcher
	// Branches finds the commit of a run that names a branch.
	Branches BranchHeads
	Storage  storage.StorageBackend
	// TempDir holds archives while they are fetched; empty: the OS default.
	TempDir string
}

// CheckoutError is a checkout that can never succeed for this run: the
// repository, commit or installation is wrong, or the archive is too large.
// Other errors are transient and requeue the run.
type CheckoutError struct {
	Code string
	Err  error
}

func (e *CheckoutError) Error() string { return "agentd: checkout: " + e.Err.Error() }
func (e *CheckoutError) Unwrap() error { return e.Err }

// Outcome codes of a failed checkout.
const (
	outcomeCheckoutFailed   = "checkout_failed"
	outcomeCheckoutTooLarge = "checkout_too_large"
)

// checkoutRef is what a ref object records.
type checkoutRef struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Prepare returns the input drive's storage key and the request's checkout.
func (c *Checkouts) Prepare(ctx context.Context, claim agentstore.Claim) (string, agentrunproto.Checkout, error) {
	co := claim.Checkout
	plan := api.Plan(claim.Plan)
	if co == nil && claim.Source == nil || !plan.Valid() {
		return "", agentrunproto.Checkout{}, errors.New("agentd: checkout: the run names none")
	}
	idx := plan.PlanIndex()
	limits := agentrunproto.Checkout{MaxExtractedBytes: api.AgentCheckoutExtractedMaxBytes[idx], MaxEntries: api.AgentCheckoutEntriesMax}
	if src := claim.Source; src != nil && co == nil {
		// apid stored a dev run's working files as an input image already
		// (ADR-20261223120000 §7).
		limits.SHA256, limits.Bytes = src.SHA256, src.Bytes
		return inputImageKey(claim.AccountID, src.SHA256), limits, nil
	}
	refKey := checkoutRefKey(claim.AccountID, co)
	ref, ok, err := c.readRef(ctx, refKey)
	if err == nil && ok {
		ok, err = c.stillStored(ctx, claim.AccountID, ref.SHA256)
	}
	if err != nil {
		return "", agentrunproto.Checkout{}, err
	}
	if ok {
		limits.SHA256, limits.Bytes = ref.SHA256, ref.Bytes
		return inputImageKey(claim.AccountID, ref.SHA256), limits, nil
	}
	ref, err = c.fetch(ctx, claim.AccountID, co, api.AgentCheckoutArchiveMaxBytes[idx])
	if err != nil {
		return "", agentrunproto.Checkout{}, err
	}
	body, err := json.Marshal(ref)
	if err != nil {
		return "", agentrunproto.Checkout{}, fmt.Errorf("agentd: checkout: encode ref: %w", err)
	}
	if err := c.Storage.Put(ctx, refKey, bytes.NewReader(body)); err != nil {
		return "", agentrunproto.Checkout{}, fmt.Errorf("agentd: checkout: store ref: %w", err)
	}
	limits.SHA256, limits.Bytes = ref.SHA256, ref.Bytes
	return inputImageKey(claim.AccountID, ref.SHA256), limits, nil
}

// head is the newest commit of the branch that co names.
func (c *Checkouts) head(ctx context.Context, accountID string, co *agentstore.Checkout) (string, error) {
	failed := func(why string) (string, error) {
		return "", &CheckoutError{Code: outcomeCheckoutFailed, Err: errors.New(why)}
	}
	if c == nil || c.Branches == nil {
		return failed("this agentd has no checkout source")
	}
	sha, found, err := c.Branches.GetBranchHead(ctx, accountID, co.InstallationID, co.Repository, co.Branch)
	if err != nil {
		return "", classifyFetch(err)
	}
	if !found {
		return failed(fmt.Sprintf("%s has no branch %s", co.Repository, co.Branch))
	}
	if sha = strings.ToLower(sha); !agentcontext.IsCommit(sha) {
		return "", errors.New("agentd: checkout: githubd named no commit for the branch")
	}
	return sha, nil
}

// readRef reads a ref object; ok is false when there is none.
func (c *Checkouts) readRef(ctx context.Context, key string) (checkoutRef, bool, error) {
	r, err := c.Storage.Get(ctx, key)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, storage.ErrNotFound) {
		return checkoutRef{}, false, nil
	}
	if err != nil {
		return checkoutRef{}, false, fmt.Errorf("agentd: checkout: read ref: %w", err)
	}
	defer func() { _ = r.Close() }()
	var ref checkoutRef
	if err := json.NewDecoder(io.LimitReader(r, 4096)).Decode(&ref); err != nil {
		return checkoutRef{}, false, fmt.Errorf("agentd: checkout: decode ref: %w", err)
	}
	if raw, err := hex.DecodeString(ref.SHA256); err != nil || len(raw) != sha256.Size || ref.Bytes < 1 {
		return checkoutRef{}, false, errors.New("agentd: checkout: ref is malformed")
	}
	return ref, true, nil
}

// fetch streams the archive into a temporary file, then stores its input
// image. The image is written before the ref, so a ref always names a
// stored image.
func (c *Checkouts) fetch(ctx context.Context, accountID string, co *agentstore.Checkout, maxBytes int64) (checkoutRef, error) {
	res, err := c.Source.StreamSourceRef(ctx, accountID, co.InstallationID, co.Repository, co.Commit, maxBytes)
	if err != nil {
		return checkoutRef{}, classifyFetch(err)
	}
	tmp, err := os.CreateTemp(c.TempDir, "agent-checkout-*.tar.gz")
	if err != nil {
		_ = res.Body.Close()
		return checkoutRef{}, fmt.Errorf("agentd: checkout: temp file: %w", err)
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(tmp, h), res.Body)
	if err := errors.Join(copyErr, res.Body.Close()); err != nil {
		return checkoutRef{}, classifyFetch(err)
	}
	switch {
	case res.Stats.Truncated || n > maxBytes:
		return checkoutRef{}, &CheckoutError{Code: outcomeCheckoutTooLarge, Err: fmt.Errorf("the archive exceeds %d bytes", maxBytes)}
	case n == 0:
		return checkoutRef{}, &CheckoutError{Code: outcomeCheckoutFailed, Err: errors.New("the archive is empty")}
	case res.Stats.ResolvedCommitSHA != "" && res.Stats.ResolvedCommitSHA != co.Commit:
		return checkoutRef{}, &CheckoutError{Code: outcomeCheckoutFailed, Err: fmt.Errorf("githubd resolved commit %s, not %s", res.Stats.ResolvedCommitSHA, co.Commit)}
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	ref := checkoutRef{SHA256: hex.EncodeToString(sum[:]), Bytes: n}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return checkoutRef{}, fmt.Errorf("agentd: checkout: rewind archive: %w", err)
	}
	if err := c.markCommit(ctx, accountID, ref.SHA256); err != nil {
		return checkoutRef{}, err
	}
	if err := putInputImage(ctx, c.Storage, inputImageKey(accountID, ref.SHA256), tmp, n, sum); err != nil {
		return checkoutRef{}, fmt.Errorf("agentd: checkout: %w", err)
	}
	return ref, nil
}

// markCommit keeps the image of a commit's archive from being deleted with an
// upload of the same bytes: what later runs on the commit, and runs that go on
// from one, need.
func (c *Checkouts) markCommit(ctx context.Context, accountID, digest string) error {
	if err := c.Storage.Put(ctx, agentrunproto.CommitMarkKey(accountID, digest), strings.NewReader("1")); err != nil {
		return fmt.Errorf("agentd: checkout: mark the commit's archive: %w", err)
	}
	return nil
}

// stillStored reports whether a commit's archive is still there, and marks one
// stored before there were marks: until then an upload could take it along.
// The mark alone does not say so: fetch writes it before the archive.
func (c *Checkouts) stillStored(ctx context.Context, accountID, digest string) (bool, error) {
	mark, err := c.Storage.Get(ctx, agentrunproto.CommitMarkKey(accountID, digest))
	if err == nil {
		_ = mark.Close()
	} else if !storage.IsNotFound(err) {
		return false, fmt.Errorf("agentd: checkout: read the mark: %w", err)
	} else if err := c.markCommit(ctx, accountID, digest); err != nil {
		return false, err
	}
	image, err := storage.GetRange(ctx, c.Storage, inputImageKey(accountID, digest), 0, 1)
	if storage.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("agentd: checkout: read the archive: %w", err)
	}
	_ = image.Close()
	return true, nil
}

// classifyFetch makes githubd's refusals final and leaves the rest
// transient.
func classifyFetch(err error) error {
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		return &CheckoutError{Code: outcomeCheckoutFailed, Err: err}
	}
	var problem *api.Problem
	if errors.As(err, &problem) && problem.Status >= 400 && problem.Status < 500 && problem.Status != 429 {
		return &CheckoutError{Code: outcomeCheckoutFailed, Err: err}
	}
	return fmt.Errorf("agentd: checkout: fetch: %w", err)
}

func checkoutRefKey(accountID string, co *agentstore.Checkout) string {
	repo := sha256.Sum256([]byte(co.Repository))
	return agentrunproto.InputKeyPrefix + "refs/" + accountID + "/" + strconv.FormatInt(co.InstallationID, 10) + "/" +
		hex.EncodeToString(repo[:]) + "/" + co.Commit + ".json"
}

func inputImageKey(accountID, digest string) string {
	return agentrunproto.InputImageKey(accountID, digest)
}
