package agents

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tarball"
)

// Images built from the repository (ADR-20261223120000 §6). An image is the
// app that builds it: one platform-managed app per build context, whose
// deployment is the build. Deleting the app deletes the image.

// ImageStore is the store side of agent images; *agentstore.Store implements it.
type ImageStore interface {
	Image(ctx context.Context, accountID, digest string) (agentstore.Image, error)
	AddImage(ctx context.Context, accountID, digest, appID string) (bool, error)
	SetImageBuild(ctx context.Context, accountID, digest, deploymentID string) error
	SweepImages(ctx context.Context, cutoff time.Time, limit int, remove agentstore.ImageRemover) (int, error)
	EvictImage(ctx context.Context, accountID string, cutoff time.Time, remove agentstore.ImageRemover) (bool, error)
}

// ImageBuilds are the operations on build apps that the API server owns.
type ImageBuilds struct {
	// CreateApp makes a build app.
	CreateApp func(ctx context.Context, acct state.Account) (appID string, prob *api.Problem)
	// Build starts a build of the archive that pack writes to the path it is
	// given: a gzip-compressed tar with the Dockerfile at its root.
	Build     func(ctx context.Context, acct state.Account, appID string, pack func(path string) error) (deploymentID string, prob *api.Problem)
	DeleteApp func(ctx context.Context, accountID, appID string) error
	// Narrow writes the part of a source archive under dir to path. It
	// reports agentimage.ErrNoDockerfile, after writing, when dir has none.
	Narrow func(archive, dir, path string) error
}

func (b ImageBuilds) ready() bool {
	return b.CreateApp != nil && b.Build != nil && b.DeleteApp != nil && b.Narrow != nil
}

// BuildSourceImages starts a build of every image the agents of m need and
// the account does not have. The deployment waits for them (imaged).
func (h *Handler) BuildSourceImages(ctx context.Context, acct state.Account, m *gregalemanifest.Manifest) *api.Problem {
	if m == nil {
		return nil
	}
	started := map[string]bool{}
	for i := range m.Agents {
		a := &m.Agents[i]
		digest, dir := a.Harness.BuildDigest, a.BuildDir()
		pack := func(path string) error {
			return h.ImageBuilds.Narrow(m.AgentSource.Archive, m.AgentSource.Path(dir), path)
		}
		if a.Code != "" {
			digest = a.CodeSource.Digest
			pack = func(path string) error { return h.packCode(m.AgentSource.Archive, a.CodeSource, path) }
		} else if dir == "" {
			continue
		}
		if started[digest] {
			continue
		}
		started[digest] = true
		if _, prob := h.ensureImage(ctx, acct, digest, pack); prob != nil {
			prob.Detail = fmt.Sprintf("agents.%s: %s", a.Name, prob.Detail)
			return prob
		}
	}
	return nil
}

// ensureImage returns the image of a build context, starting its build when
// there is none that is ready or on its way. A nil pack only reads it.
func (h *Handler) ensureImage(ctx context.Context, acct state.Account, digest string, pack func(path string) error) (agentstore.Image, *api.Problem) {
	store, ok := h.Store.(ImageStore)
	if !ok || !h.ImageBuilds.ready() {
		return agentstore.Image{}, api.ErrCapacity("agent images cannot be built on this control-plane host")
	}
	image, err := store.Image(ctx, acct.ID, digest)
	if err != nil {
		return image, h.problem(acct, "agent.image", err)
	}
	if pack == nil || image.State == agentstore.ImageReady || image.State == agentstore.ImageBuilding {
		return image, nil
	}
	if image.AppID == "" {
		var prob *api.Problem
		if image, prob = h.addImage(ctx, acct, store, digest); prob != nil || image.State == agentstore.ImageReady || image.State == agentstore.ImageBuilding {
			return image, prob
		}
	}
	deployment, prob := h.ImageBuilds.Build(ctx, acct, image.AppID, pack)
	if prob != nil {
		return image, prob
	}
	if err := store.SetImageBuild(ctx, acct.ID, digest, deployment); err != nil {
		return image, h.problem(acct, "agent.image", err)
	}
	return agentstore.Image{AppID: image.AppID, State: agentstore.ImageBuilding}, nil
}

// addImage makes the build app of a new image. When another request made one
// first, that one is used.
func (h *Handler) addImage(ctx context.Context, acct state.Account, store ImageStore, digest string) (agentstore.Image, *api.Problem) {
	appID, prob := h.ImageBuilds.CreateApp(ctx, acct)
	if prob != nil && prob.Code == api.CodeAgentLimit {
		evicted, err := store.EvictImage(ctx, acct.ID, h.now().Add(-api.AgentImageEvictIdle), h.ImageBuilds.DeleteApp)
		if err != nil {
			return agentstore.Image{}, h.problem(acct, "agent.image", err)
		}
		if evicted {
			appID, prob = h.ImageBuilds.CreateApp(ctx, acct)
		}
	}
	if prob != nil {
		return agentstore.Image{}, prob
	}
	added, err := store.AddImage(ctx, acct.ID, digest, appID)
	if err == nil && added {
		return agentstore.Image{AppID: appID, State: agentstore.ImageMissing}, nil
	}
	if deleteErr := h.ImageBuilds.DeleteApp(context.WithoutCancel(ctx), acct.ID, appID); deleteErr != nil {
		h.Log.Warn("agents: delete an unused build app", "app_id", appID, "err", deleteErr)
	}
	if err != nil {
		return agentstore.Image{}, h.problem(acct, "agent.image", err)
	}
	image, err := store.Image(ctx, acct.ID, digest)
	if err != nil {
		return image, h.problem(acct, "agent.image", err)
	}
	if image.AppID == "" {
		return image, api.ErrCapacity("the agent's image is being removed; try again")
	}
	return image, nil
}

// devImage answers a dev run whose agent has an image of its own: nil when
// the image is ready.
func (h *Handler) devImage(ctx context.Context, acct state.Account, spec agentstore.VersionSpec, body api.CreateAgentDevRunRequest) *api.Problem {
	digest, built := agentimage.Digest(spec.Harness.Image)
	if !built {
		return nil
	}
	var pack func(string) error
	if source := body.BuildSourceSHA256; source != "" {
		if !validDigest(source) {
			return api.ErrValidation("build_source_sha256 must be a lowercase SHA-256")
		}
		pack = func(path string) error { return h.unpackDevSource(ctx, acct.ID, source, digest, path) }
		if body.CodeFile != "" {
			pack = func(path string) error { return h.unpackDevCode(ctx, acct.ID, source, digest, body.CodeFile, path) }
		}
	}
	image, prob := h.ensureImage(ctx, acct, digest, pack)
	if prob != nil {
		return prob
	}
	switch image.State {
	case agentstore.ImageReady:
		return nil
	case agentstore.ImageBuilding:
		return api.NewProblem(http.StatusConflict, api.CodeAgentImageBuilding, "Agent image is being built",
			"the agent's image is being built; start the run again when it is ready")
	case agentstore.ImageFailed:
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentImageFailed, "Agent image failed to build", image.Error)
	}
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeAgentImageMissing, "Agent image missing",
		"Gregale has no image of this build folder; upload the folder and name it in build_source_sha256")
}

// unpackDevSource writes an uploaded build folder to path after checking
// that it is the context digest names.
func (h *Handler) unpackDevSource(ctx context.Context, accountID, source, digest, path string) error {
	if err := h.fetchDevSource(ctx, accountID, source, path); err != nil {
		return err
	}
	return checkContext(path, digest)
}

// unpackDevCode writes the build context of an agent in code from its
// uploaded package folder.
func (h *Handler) unpackDevCode(ctx context.Context, accountID, source, digest, file, path string) error {
	folder := path + ".src"
	defer func() { _ = os.Remove(folder) }()
	if err := h.fetchDevSource(ctx, accountID, source, folder); err != nil {
		return err
	}
	f, err := os.Open(folder) //nolint:forbidigo // written above.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	codes, err := agentimage.Codes(f, ".", []string{file})
	if err != nil {
		return err
	}
	if codes[file].Digest != digest {
		return ErrImageContext
	}
	return writeCodeContext(folder, codes[file], path)
}

// fetchDevSource writes an uploaded folder to path as a gzip-compressed tar.
func (h *Handler) fetchDevSource(ctx context.Context, accountID, source, path string) error {
	if h.Files == nil {
		return errors.New("agents: no artifact storage")
	}
	object, err := h.Files.Get(ctx, agentrunproto.InputImageKey(accountID, source))
	if err != nil {
		return fmt.Errorf("%w: %w", agentstore.ErrDevSourceMissing, err)
	}
	defer func() { _ = object.Close() }()
	drive, err := os.CreateTemp("", "gregale-agent-build-*")
	if err != nil {
		return err
	}
	defer func() { _ = drive.Close(); _ = os.Remove(drive.Name()) }()
	if _, err := io.Copy(drive, object); err != nil {
		return err
	}
	size, _, ok, err := agentrunproto.ReadInputHeader(drive)
	if err != nil || !ok {
		return errors.Join(errors.New("agents: the uploaded build folder is damaged"), err)
	}
	archive, err := agentrunproto.OpenInputArchive(drive, agentrunproto.Checkout{SHA256: source, Bytes: size})
	if err != nil {
		return err
	}
	out, err := os.Create(path) //nolint:forbidigo // the API server chose the path in its own spool.
	if err != nil {
		return err
	}
	_, err = io.Copy(out, archive)
	if err := errors.Join(err, out.Close()); err != nil {
		return err
	}
	return checkUploaded(path)
}

// checkUploaded refuses an uploaded folder that a deploy would refuse. It
// runs before the folder is read, as a small upload can expand to a huge one.
func checkUploaded(path string) error {
	return tarball.ValidateShape(path, api.SourceArchiveMaxEntries, api.SourceArchiveMaxExpandedBytes)
}

// ErrImageContext is an uploaded build folder with other files than the
// digest names.
var ErrImageContext = errors.New("agents: the uploaded build folder does not match build_digest")

func checkContext(path, digest string) error {
	f, err := os.Open(path) //nolint:forbidigo // written above.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	got, err := agentimage.ContextDigests(f, []string{"."})
	if err != nil {
		return err
	}
	if got["."] != digest {
		return ErrImageContext
	}
	return nil
}

// RunImageSweeper removes images nothing uses until ctx ends. Replicas share
// the work: each skips rows another holds.
func (h *Handler) RunImageSweeper(ctx context.Context) {
	ticker := time.NewTicker(api.AgentImageSweepInterval)
	defer ticker.Stop()
	for {
		h.sweepImages(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) sweepImages(ctx context.Context, now time.Time) {
	store, ok := h.Store.(ImageStore)
	if !ok || !h.ImageBuilds.ready() {
		return
	}
	if _, err := store.SweepImages(ctx, now.Add(-api.AgentImageRetention), api.AgentImageSweepBatch, h.ImageBuilds.DeleteApp); err != nil && ctx.Err() == nil {
		h.Log.Warn("agents: remove unused images", slog.Any("err", err))
	}
}
