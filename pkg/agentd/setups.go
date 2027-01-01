package agentd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Agent setups (ADR-20261231150500 §4-§6): a run of an agent with a setup
// starts with what the setup command made for its commit. agentd names the
// setup by all that decides its content, asks builderd for one that is not
// there, and puts the run back in the queue until it is ready.

const (
	// outcomeSetupUnavailable: the run's setup is not stored any more, or this
	// deployment builds none.
	outcomeSetupUnavailable = "setup_unavailable"
	setupSweepInterval      = time.Minute
	setupSweepBatch         = 50
)

// SetupStore is the part of *agentsetups.Store that runs need.
type SetupStore interface {
	ForRun(ctx context.Context, run agentsetups.Run) (agentsetups.Setup, error)
	Inherit(ctx context.Context, run agentsetups.Run, fromRunID string) (agentsetups.Setup, error)
	Ask(ctx context.Context, run agentsetups.Run, a agentsetups.Ask) (agentsetups.Setup, error)
	HasReady(ctx context.Context, accountID, key string) (bool, error)
	Sweep(ctx context.Context, limit int, deleteObject func(ctx context.Context, storageKey string) error) (int, error)
}

// SetupSource reads a commit's lockfiles; *githubdgrpc.Client implements it.
type SetupSource = githubdgrpc.AgentSetupSourceService

// Setups gives runs their setups. With no BaseImage it asks for no new one:
// only the runs that go on from one that had a setup get theirs.
type Setups struct {
	Store  SetupStore
	Source SetupSource
	// BaseImage is the digest-pinned agent base image setups are built on.
	BaseImage string
	// Open opens the artifact store, to read uploads and delete setups.
	Open func(context.Context) (storage.StorageBackend, error)
}

// WithSetups lets the replica start runs with setups.
func (a *Agentd) WithSetups(s *Setups) *Agentd {
	a.setups = s
	return a
}

// setupError ends a run whose setup cannot be had.
type setupError struct{ code, message string }

func (e *setupError) Error() string { return e.code + ": " + e.message }

// errSetupBuilding puts the run back in the queue until its setup has ended.
var errSetupBuilding = errors.New("agentd: the run's setup is still building")

// wireSetup puts the run's setup into its request and returns the image's
// storage key, empty for a run without one. ok is false when the run ended or
// went back to the queue here.
func (a *Agentd) wireSetup(ctx context.Context, claim agentstore.Claim, inputKey string, req *agentrunproto.Request) (key string, ok bool) {
	if claim.Setup == nil && (a.setups == nil || claim.Continue == nil) || req.Checkout == nil && req.Restore == nil {
		return "", true
	}
	var setup agentsetups.Setup
	err := a.whileLeased(ctx, claim, func(ctx context.Context) (err error) {
		if a.setups == nil {
			return &setupError{outcomeSetupUnavailable, "agent setups are not available on this deployment"}
		}
		setup, err = a.setups.of(ctx, claim, inputKey, req.Checkout)
		return err
	})
	var final *setupError
	switch {
	case errors.Is(err, agentsetups.ErrNone):
		return "", true
	case errors.Is(err, errSetupBuilding):
		if err := a.store.Requeue(ctx, claim.RunID, claim.LeaseToken); err != nil {
			a.log.Warn("agentd: requeue for a setup", "run_id", claim.RunID, "err", err)
		}
		return "", false
	case errors.As(err, &final):
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: final.code, OutcomeMessage: final.message})
		return "", false
	case errors.Is(err, agentsetups.ErrLeaseLost):
		return "", false
	case err != nil:
		a.checkoutFailed(ctx, claim, err)
		return "", false
	}
	req.Setup = true
	if err := req.Validate(); err != nil {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_run", OutcomeMessage: err.Error()})
		return "", false
	}
	return setup.StorageKey, true
}

// of returns the run's ready setup, agentsetups.ErrNone, or why there is none
// yet or ever.
func (s *Setups) of(ctx context.Context, claim agentstore.Claim, inputKey string, checkout *agentrunproto.Checkout) (agentsetups.Setup, error) {
	run := agentsetups.Run{AccountID: claim.AccountID, ID: claim.RunID, LeaseToken: claim.LeaseToken}
	setup, err := s.Store.ForRun(ctx, run)
	if errors.Is(err, agentsetups.ErrNone) {
		switch {
		case claim.Continue != nil:
			// Its files were kept as changes to the setup they were made on, so
			// it needs that one, whatever its version says now.
			setup, err = s.Store.Inherit(ctx, run, claim.Continue.FromRunID)
		case claim.Setup != nil && checkout != nil && len(claim.CustomerFiles) == 0:
			var ask agentsetups.Ask
			if ask, err = s.ask(ctx, claim, inputKey, *checkout); err == nil {
				setup, err = s.Store.Ask(ctx, run, ask)
			}
		}
	}
	switch {
	case errors.Is(err, agentsetups.ErrGone):
		return setup, &setupError{outcomeSetupUnavailable, "the setup this run goes on from is not stored any more; start a new run instead"}
	case err != nil:
		return setup, err
	case setup.State == agentsetups.Building:
		return setup, errSetupBuilding
	case setup.State == agentsetups.Failed:
		return setup, &setupError{setup.ErrorCode, setupFailureMessage(claim, setup)}
	}
	return setup, nil
}

func setupFailureMessage(claim agentstore.Claim, s agentsetups.Setup) string {
	command := "the setup command"
	if claim.Setup != nil {
		command = strconv.Quote(firstLine(claim.Setup.Run))
	}
	switch s.ErrorCode {
	case agentsetups.CodeCommand:
		if s.ExitCode != nil {
			return fmt.Sprintf("%s failed with exit code %d; the end of its output is in the run's setup", command, *s.ExitCode)
		}
		return command + " did not finish: " + lastLine(s.LogTail)
	case agentsetups.CodeInterrupted:
		return "Gregale could not prepare the run's setup; start the run again"
	}
	return lastLine(s.LogTail)
}

func firstLine(s string) string {
	line, rest, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if rest != "" {
		line += " ..."
	}
	return line
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndexByte(s, '\n')+1:]
}

// ask names the setup of a new run.
func (s *Setups) ask(ctx context.Context, claim agentstore.Claim, inputKey string, checkout agentrunproto.Checkout) (agentsetups.Ask, error) {
	if s.BaseImage == "" {
		return agentsetups.Ask{}, &setupError{outcomeSetupUnavailable, "agent setups are not available on this deployment"}
	}
	spec := agentsetups.Spec{Command: claim.Setup.Run, BaseImage: s.BaseImage,
		InputKey: inputKey, InputSHA256: checkout.SHA256, InputBytes: checkout.Bytes}
	wanted := claim.Setup.Lockfiles
	if len(wanted) == 0 {
		wanted = api.AgentSetupKnownLockfiles
	}
	var objects map[string]string
	var scope string
	var trusted bool
	var err error
	if co := claim.Checkout; co != nil {
		spec.Repository, spec.Commit = co.Repository, co.Commit
		objects, trusted, err = s.Source.AgentSetupSource(ctx, githubdgrpc.AgentTarget{AccountID: claim.AccountID, InstallationID: co.InstallationID,
			Repository: co.Repository, Commit: co.Commit, Marker: "setup-" + claim.RunID}, wanted)
		if err != nil {
			return agentsetups.Ask{}, classifySetupSource(err)
		}
		scope = "commit:" + co.Commit
		if claim.GitHub != nil && claim.GitHub.Number > 0 {
			scope = "pr:" + strconv.FormatInt(claim.GitHub.Number, 10)
		}
	} else {
		// The files of `agent dev`. Its version's agent is its own, so the
		// scope is too.
		scope = agentsetups.ScopeDev + claim.AgentID
		if objects, err = s.uploadedLockfiles(ctx, inputKey, checkout, wanted); err != nil {
			return agentsetups.Ask{}, err
		}
	}
	for _, name := range wanted {
		if objects[name] != "" {
			spec.Lockfiles = append(spec.Lockfiles, name)
		} else if len(claim.Setup.Lockfiles) > 0 {
			return agentsetups.Ask{}, &setupError{agentsetups.CodeLockfileMissing, fmt.Sprintf("the commit has no %s, which setup.lockfiles names", name)}
		}
	}
	if len(spec.Lockfiles) == 0 {
		return agentsetups.Ask{}, &setupError{agentsetups.CodeLockfileMissing, "the repository's top folder has no lockfile that Gregale knows; name yours in setup.lockfiles"}
	}
	key := func(scope string) string { return setupKey(claim.AccountID, spec, objects, scope) }
	if !trusted && claim.Checkout != nil {
		// One that the default branch built is as good, and its content is
		// not an outsider's.
		if trusted, err = s.Store.HasReady(ctx, claim.AccountID, key(agentsetups.ScopeTrusted)); err != nil {
			return agentsetups.Ask{}, err
		}
	}
	if trusted {
		scope = agentsetups.ScopeTrusted
	}
	return agentsetups.Ask{Key: key(scope), Scope: scope, Spec: spec}, nil
}

// setupKey is a digest of all that decides what a setup holds and who may use
// it. The version in it changes with what Gregale keeps of a setup.
func setupKey(accountID string, spec agentsetups.Spec, objects map[string]string, scope string) string {
	h := sha256.New()
	add := func(parts ...string) {
		for _, p := range parts {
			_, _ = fmt.Fprintf(h, "%d:%s\n", len(p), p)
		}
	}
	add("setup/v1", accountID, strings.ToLower(spec.Repository), spec.BaseImage, spec.Command, scope)
	names := slices.Clone(spec.Lockfiles)
	slices.Sort(names)
	for _, name := range names {
		add(name, objects[name])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// classifySetupSource makes githubd's refusals final and leaves the rest
// transient, as for a checkout.
func classifySetupSource(err error) error {
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		return &CheckoutError{Code: outcomeCheckoutFailed, Err: err}
	}
	return fmt.Errorf("agentd: setup: read the commit's lockfiles: %w", err)
}

// uploadedLockfiles reads the digests of an upload's lockfiles.
func (s *Setups) uploadedLockfiles(ctx context.Context, inputKey string, checkout agentrunproto.Checkout, names []string) (map[string]string, error) {
	backend, err := s.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("agentd: setup: open the artifact store: %w", err)
	}
	image, err := backend.Get(ctx, inputKey)
	if err != nil {
		return nil, fmt.Errorf("agentd: setup: read the uploaded files: %w", err)
	}
	defer func() { _ = image.Close() }()
	return agentrunproto.InputFileSums(image, checkout, names)
}

// sweepSetups ends builds that were lost and deletes setups past their
// account's number. It also runs on a replica that asks for none, so no run
// waits for ever.
func (a *Agentd) sweepSetups(ctx context.Context) {
	for a.setups != nil && sleep(ctx, setupSweepInterval) {
		n, err := a.setups.Store.Sweep(ctx, setupSweepBatch, a.setups.deleteImage)
		if err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: sweep agent setups", "deleted", n, "err", err)
		} else if n > 0 {
			a.log.Info("agentd: deleted unused agent setups", "count", n)
		}
	}
}

func (s *Setups) deleteImage(ctx context.Context, key string) error {
	backend, err := s.Open(ctx)
	if err != nil {
		return fmt.Errorf("open the artifact store: %w", err)
	}
	if err := backend.Delete(ctx, key); err != nil && !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
