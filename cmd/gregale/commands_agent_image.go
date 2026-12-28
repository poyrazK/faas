package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// agentImagePoll is how often the CLI asks for an image that is being built.
var agentImagePoll = 5 * time.Second

// agentDevRunner starts dev runs of one agent. An agent with harness.build
// gets its image built first, from the local folder (ADR-20261223120000 §6).
type agentDevRunner struct {
	client *Client
	agent  string
	// archive is the packed build folder, "" for a preset; digest names its
	// content and sha256 and size the archive itself.
	archive, digest, sha256 string
	size                    int64
}

func newAgentDevRunner(client *Client, dir, agent string) (*agentDevRunner, error) {
	r := &agentDevRunner{client: client, agent: agent}
	m, ok, err := gregalemanifest.Load(dir)
	if err != nil || !ok {
		return nil, errors.Join(errors.New("read the manifest"), err)
	}
	i := slices.IndexFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return a.Name == agent })
	if i < 0 || m.Agents[i].BuildDir() == "" {
		return r, nil
	}
	build := filepath.Join(dir, filepath.FromSlash(m.Agents[i].BuildDir()))
	if r.archive, _, err = packAgentDevSource(build, ""); err != nil {
		return nil, fmt.Errorf("pack %s: %w", build, err)
	}
	if r.digest, err = agentBuildDigest(r.archive); err == nil {
		r.sha256, r.size, err = archiveDigest(r.archive)
	}
	if err != nil {
		r.close()
		return nil, fmt.Errorf("harness.build %s: %w", m.Agents[i].Harness.Build, err)
	}
	return r, nil
}

func agentBuildDigest(archive string) (string, error) {
	f, err := os.Open(archive) //nolint:forbidigo // the archive this command just wrote.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	digests, err := agentimage.ContextDigests(f, []string{"."})
	return digests["."], err
}

func (r *agentDevRunner) close() {
	if r.archive != "" {
		_ = os.Remove(r.archive)
	}
}

// start creates a dev run, first building the agent's image if Gregale has
// none of this content. A build that failed before is tried once more.
func (r *agentDevRunner) start(ctx context.Context, req api.CreateAgentDevRunRequest) (api.AgentRun, error) {
	req.BuildDigest = r.digest
	uploaded := false
	for {
		run, err := r.client.CreateAgentDevRun(ctx, r.agent, req)
		var apiErr *APIError
		if r.archive == "" || !errors.As(err, &apiErr) {
			return run, err
		}
		switch code := apiErr.Problem.Code; {
		case !uploaded && (code == api.CodeAgentImageMissing || code == api.CodeAgentImageFailed):
			if err := r.upload(ctx); err != nil {
				return api.AgentRun{}, err
			}
			uploaded, req.BuildSourceSHA256 = true, r.sha256
		case code == api.CodeAgentImageBuilding:
			if req.BuildSourceSHA256 != "" && !jsonOutput {
				PrintProgress(osStdout, "Building the agent's image")
			}
			// Only the first request starts a build: a later failure ends here.
			uploaded, req.BuildSourceSHA256 = true, ""
			select {
			case <-ctx.Done():
				return api.AgentRun{}, ctx.Err()
			case <-time.After(agentImagePoll):
			}
		default:
			return run, err
		}
	}
}

func (r *agentDevRunner) upload(ctx context.Context) error {
	f, err := os.Open(r.archive) //nolint:forbidigo // the archive this command just wrote.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = r.client.UploadAgentDevSource(ctx, r.agent, f, r.size, r.sha256)
	return err
}
