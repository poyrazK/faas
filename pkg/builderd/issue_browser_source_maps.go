// adr: 20261230093736
package builderd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/issues"
	"github.com/onebox-faas/faas/pkg/state"
)

// browserMapPublishTimeout bounds the wait for the app's lock. The build has
// already succeeded.
const browserMapPublishTimeout = time.Minute

const browserMapByHand = "publish them with: gregale debug issue browser-map publish"

// splitSourceMapConfig separates the server's maps from the browser's. Browser
// maps are collected only for an app that has a browser key: without one no
// page can report an error.
func (b *Builderd) splitSourceMapConfig(ctx context.Context, buildID, appID string, cfg *api.IssueSourceMapBuildConfig) (*api.IssueSourceMapBuildConfig, []api.IssueBrowserSourceMapDirectory) {
	if cfg == nil || len(cfg.Browser) == 0 {
		return cfg, nil
	}
	browser := cfg.Browser
	if cfg.Directory == "" {
		cfg = nil
	} else {
		cfg = &api.IssueSourceMapBuildConfig{Version: cfg.Version, Directory: cfg.Directory}
	}
	store, ok := b.store.(interface {
		ListIssueBrowserKeys(ctx context.Context, appID string) ([]api.IssueBrowserKey, error)
	})
	if !ok {
		return cfg, nil
	}
	keys, err := store.ListIssueBrowserKeys(ctx, appID)
	if err != nil {
		b.log.Warn("builderd: read browser keys", "build", buildID, "err", err)
		b.emitBuildLog(ctx, buildID, "browser source maps skipped: could not check the app's browser keys; "+browserMapByHand+"\n")
		return cfg, nil
	}
	if len(keys) == 0 {
		b.emitBuildLog(ctx, buildID, "browser source maps skipped: the app has no browser key\n")
		return cfg, nil
	}
	return cfg, browser
}

type buildBrowserMaps struct {
	maps    []issues.PackedBrowserMap
	summary issues.BrowserMapSummary
	err     error
}

func readBuildBrowserMaps(image string, req VMRequest) (out buildBrowserMaps) {
	root, err := os.OpenRoot(filepath.Dir(image))
	if err != nil {
		out.err = err
		return out
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(api.BuildIssueBrowserSourceMapsFile, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		out.err = errors.New("the builder collected none")
		return out
	}
	defer func() { _ = f.Close() }()
	// The writer stops at the limit, give or take what gzip still holds.
	const limit = api.IssueBrowserSourceMapsBuildMaxBytes + 1<<20
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		out.err = errors.New("the builder's file is not valid")
		return out
	}
	out.maps, out.summary, out.err = issues.ReadBrowserMapHandoff(io.LimitReader(f, limit),
		issues.BrowserMapBuild{BuildID: req.BuildID, DeploymentID: req.DeploymentID, SourceSHA256: req.SourceSHA256})
	return out
}

// publishBuildBrowserMaps stores a build's maps and reports in its log what is
// missing. A problem never fails the deployment.
func (b *Builderd) publishBuildBrowserMaps(ctx context.Context, build state.Build, app state.App, set buildBrowserMaps) {
	err := set.err
	if err == nil && len(set.maps) > 0 {
		err = b.changeBrowserMaps(ctx, func(ctx context.Context, store state.IssueBrowserSourceMapStore) error {
			return store.PublishIssueBrowserSourceMaps(ctx, app.AccountID, app.ID, build.DeploymentID, set.maps)
		})
	}
	var log strings.Builder
	switch {
	case err != nil:
		b.log.Warn("builderd: browser source maps not published", "build", build.ID, "deployment", build.DeploymentID, "err", err)
		fmt.Fprintf(&log, "browser source maps not published: %s; %s\n", browserMapProblem(err), browserMapByHand)
	case len(set.maps) == 0:
		log.WriteString("no browser source maps found: turn source maps on in your bundler, and check the browser directories in " + api.IssueSourceMapBuildConfigFile + "\n")
	default:
		fmt.Fprintf(&log, "browser source maps published (%d maps)\n", len(set.maps))
	}
	if set.summary.Without > 0 {
		fmt.Fprintf(&log, "%d browser scripts have no source map; their errors keep minified names\n", set.summary.Without)
	}
	for _, p := range set.summary.Problems {
		log.WriteString("browser source map left out: " + p + "\n")
	}
	b.emitBuildLog(ctx, build.ID, log.String())
}

// copyBuildBrowserMaps gives a deployment that reuses an image the maps of the
// deployment that built it.
func (b *Builderd) copyBuildBrowserMaps(ctx context.Context, build state.Build, app state.App, origin string) {
	var copied int64
	err := b.changeBrowserMaps(ctx, func(ctx context.Context, store state.IssueBrowserSourceMapStore) (err error) {
		copied, err = store.CopyIssueBrowserSourceMaps(ctx, app.AccountID, app.ID, build.DeploymentID, origin)
		return err
	})
	switch {
	case err != nil:
		b.log.Warn("builderd: browser source maps not copied", "build", build.ID, "deployment", build.DeploymentID, "origin", origin, "err", err)
		b.emitBuildLog(ctx, build.ID, "browser source maps not published: "+browserMapProblem(err)+"; "+browserMapByHand+"\n")
	case copied == 0:
		b.emitBuildLog(ctx, build.ID, "the build this image comes from has no browser source maps; "+browserMapByHand+"\n")
	default:
		b.emitBuildLog(ctx, build.ID, fmt.Sprintf("browser source maps published (%d maps)\n", copied))
	}
}

func (b *Builderd) changeBrowserMaps(ctx context.Context, change func(context.Context, state.IssueBrowserSourceMapStore) error) error {
	store, ok := b.store.(state.IssueBrowserSourceMapStore)
	if !ok {
		return errors.New("browser source map store unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, browserMapPublishTimeout)
	defer cancel()
	return retryStateMutation(ctx, func() error { return change(ctx, store) })
}

// browserMapProblem is what a customer may read of an error.
func browserMapProblem(err error) string {
	var limit *state.IssueLimitError
	if errors.As(err, &limit) {
		return fmt.Sprintf("over the limit of %d %s", limit.Limit, strings.ReplaceAll(limit.Resource, "_", " "))
	}
	return "they could not be read or stored"
}
