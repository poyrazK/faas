// Package visualcheck pictures an app's pages in the serving release and in a
// new one, and says what differs (ADR-20261229210000).
package visualcheck

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/visualdiff"
)

// Store is what the worker reads and records.
type Store interface {
	state.VisualCheckStore
	AppByID(ctx context.Context, id string) (state.App, error)
	DeploymentByID(ctx context.Context, id string) (state.Deployment, error)
}

// Worker runs the checks releases wait for.
type Worker struct {
	Store Store
	Files storage.StorageBackend
	// Shoot pictures urls in a browser window width pixels wide.
	Shoot func(ctx context.Context, acct state.Account, width int, urls []string) ([]sandboxes.PageShot, *api.Problem)
	// Account is the app's owner, who pays for the browser.
	Account func(ctx context.Context, app state.App) (state.Account, error)
	// Origin is the release's own address, such as https://3-shop.example.
	Origin func(ctx context.Context, app state.App, d state.Deployment) (string, error)
	// Allowed says whether the owner's plan has visual checks now.
	Allowed func(acct state.Account, app state.App) bool
	Log     *slog.Logger
	Now     func() time.Time

	// comparing keeps the decoded pictures of one check in memory at a time.
	comparing sync.Mutex

	running sync.WaitGroup
	mu      sync.Mutex
	busy    map[string]bool // Accounts whose check runs here.
}

// Closed says why Gregale's browser cannot open the app's pages, or nothing
// when it can. It has no key and no fixed address.
func Closed(app state.App) string {
	switch {
	case api.NormalizeAppVisibility(app.Visibility) != api.AppVisibilityPublic:
		return app.Slug + " is not public"
	case app.RequireAuthn || app.PlatformTenantRequired || app.PublicAuthMode != "" && app.PublicAuthMode != api.AppPublicAuthModeOpen:
		return app.Slug + " answers only requests that sign in"
	}
	return ""
}

// PictureKey is where one picture of a page is kept; page counts from 1.
func PictureKey(accountID, deploymentID string, page int, picture string) string {
	return "visual-checks/" + accountID + "/" + deploymentID + "/" + strconv.Itoa(page) + "-" + picture + ".jpg"
}

// Tick records the releases to check, starts what is due and deletes old
// pictures. It does not wait for the checks, so slow pages delay only their
// own account's next check.
func (w *Worker) Tick(ctx context.Context) {
	now := w.Now()
	if _, err := w.Store.RecordReleaseVisualChecks(ctx, now, now.Add(-api.VisualCheckLookbackHours*time.Hour), api.VisualCheckBatch); err != nil {
		w.warn("record", "", err)
	}
	w.start(ctx, now)
	w.deleteOldPictures(ctx)
	w.deleteOrphanedPictures(ctx)
}

func (w *Worker) start(ctx context.Context, now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	free := api.VisualCheckBatch - len(w.busy)
	if free <= 0 {
		return
	}
	due, err := w.Store.ClaimReleaseVisualChecks(ctx, now, now.Add(api.VisualCheckLeaseSecs*time.Second), free, slices.Collect(maps.Keys(w.busy)))
	if err != nil {
		w.warn("claim", "", err)
	}
	if w.busy == nil {
		w.busy = map[string]bool{}
	}
	for _, c := range due {
		w.busy[c.AccountID] = true
		w.running.Go(func() {
			defer func() {
				w.mu.Lock()
				defer w.mu.Unlock()
				delete(w.busy, c.AccountID)
			}()
			w.run(ctx, c)
		})
	}
}

// Wait returns when no check runs.
func (w *Worker) Wait() { w.running.Wait() }

func (w *Worker) warn(operation, deploymentID string, err error) {
	w.Log.Warn("visual check: "+operation, "deployment", deploymentID, "err", err)
}

// errRetry wraps a reason that may pass.
type errRetry struct{ detail string }

func (e errRetry) Error() string { return e.detail }

// errFinal wraps a reason that does not pass; its text is for the customer.
type errFinal struct{ detail string }

func (e errFinal) Error() string { return e.detail }

func (w *Worker) run(ctx context.Context, c state.ReleaseVisualCheck) {
	ctx, cancel := context.WithTimeout(ctx, api.VisualCheckTimeoutSecs*time.Second)
	defer cancel()
	err := w.check(ctx, &c)
	// The outcome is recorded after the check's own time ran out too.
	record, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer stop()
	var final errFinal
	var retry errRetry
	switch {
	case err == nil:
	case errors.As(err, &final):
		c.State, c.Detail = api.VisualCheckFailed, final.detail
	default:
		detail := "Gregale could not finish the check"
		if errors.As(err, &retry) {
			detail = retry.detail
		} else {
			w.warn("run", c.DeploymentID, err)
		}
		if c.Attempts < api.VisualCheckAttemptsMax {
			w.recorded(c, w.Store.RetryReleaseVisualCheck(record, c, w.Now().Add(time.Duration(c.Attempts)*time.Minute), detail))
			return
		}
		c.State, c.Detail = api.VisualCheckFailed, detail
	}
	err = w.Store.FinishReleaseVisualCheck(record, c, w.Now())
	w.recorded(c, err)
	if errors.Is(err, state.ErrNotFound) {
		w.dropPicturesOfDeleted(record, c)
	}
}

// dropPicturesOfDeleted deletes what a check kept while its release was
// deleted. When another worker only took the check over, they are that one's.
func (w *Worker) dropPicturesOfDeleted(ctx context.Context, c state.ReleaseVisualCheck) {
	if _, err := w.Store.ReleaseVisualCheck(ctx, c.DeploymentID); !errors.Is(err, state.ErrNotFound) {
		return
	}
	if err := w.deletePictures(ctx, c); err != nil {
		w.warn("delete pictures of a deleted release", c.DeploymentID, err)
	}
}

// recorded logs a failed write. ErrNotFound means another worker took the
// check over, whose outcome counts.
func (w *Worker) recorded(c state.ReleaseVisualCheck, err error) {
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		w.warn("record outcome", c.DeploymentID, err)
	}
}

// check fills in c's State and Pages.
func (w *Worker) check(ctx context.Context, c *state.ReleaseVisualCheck) error {
	app, err := w.Store.AppByID(ctx, c.AppID)
	if err != nil {
		return fmt.Errorf("read app: %w", err)
	}
	acct, err := w.Account(ctx, app)
	if err != nil {
		return fmt.Errorf("read app owner: %w", err)
	}
	if _, err := w.Store.VisualCheck(ctx, c.AppID); errors.Is(err, state.ErrNotFound) || err == nil && !w.Allowed(acct, app) {
		return errFinal{"visual checks were turned off"}
	} else if err != nil {
		return fmt.Errorf("read settings: %w", err)
	}
	if closed := Closed(app); closed != "" {
		return errFinal{closed + ", so its pages cannot be opened"}
	}
	d, err := w.Store.DeploymentByID(ctx, c.DeploymentID)
	if err != nil {
		return fmt.Errorf("read release: %w", err)
	}
	if d.Status != state.DeployLive {
		return errFinal{"the release was replaced before its pages were opened"}
	}
	target, err := w.Origin(ctx, app, d)
	if err != nil {
		return fmt.Errorf("resolve release address: %w", err)
	}
	before, origin, err := w.base(ctx, app, *c)
	if err != nil {
		return err
	}
	shots, err := w.shoot(ctx, acct, *c, origin, target)
	if err != nil {
		return err
	}
	if origin != "" {
		before = make([]*view, len(c.Paths))
		for i := range c.Paths {
			before[i] = newView(shots[3*i], origin)
		}
	}
	views := make([][2]*view, len(c.Paths))
	for i := range c.Paths {
		at := i * len(shots) / len(c.Paths)
		if origin != "" {
			at++
		}
		views[i] = [2]*view{newView(shots[at], target), newView(shots[at+1], target)}
	}
	// A page may miss its first load because the release was still starting.
	if c.Attempts == 1 {
		for i, path := range c.Paths {
			for _, v := range []*view{before[i], views[i][0], views[i][1]} {
				if v != nil && v.problem != "" {
					return errRetry{path + ": " + v.problem}
				}
			}
		}
	}
	return w.compare(ctx, c, before, views)
}

// view is one page as a release showed it.
type view struct {
	path, problem string // path is empty when it was not kept.
	status        int
	picture       []byte
}

func newView(s sandboxes.PageShot, origin string) *view {
	path := s.URL
	if rest, ok := strings.CutPrefix(s.URL, origin); ok && (rest == "" || strings.ContainsAny(rest[:1], "/?#")) {
		path = rest
	}
	path, _, _ = strings.Cut(path, "#")
	return &view{path: path, problem: s.Problem, status: s.Status, picture: s.Picture}
}

// base is what c's release is compared with: the address of the release that
// still serves, or the pictures kept from one that does not. Each is empty
// when there is none.
func (w *Worker) base(ctx context.Context, app state.App, c state.ReleaseVisualCheck) ([]*view, string, error) {
	views := make([]*view, len(c.Paths))
	if c.BaseDeploymentID == "" {
		return views, "", nil
	}
	b, err := w.Store.DeploymentByID(ctx, c.BaseDeploymentID)
	if errors.Is(err, state.ErrNotFound) {
		return views, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read serving release: %w", err)
	}
	if b.Status == state.DeployLive {
		origin, err := w.Origin(ctx, app, b)
		if err != nil {
			return nil, "", fmt.Errorf("resolve serving release address: %w", err)
		}
		return views, origin, nil
	}
	kept, err := w.Store.ReleaseVisualCheck(ctx, b.ID)
	if errors.Is(err, state.ErrNotFound) {
		return views, "", nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("read earlier check: %w", err)
	}
	if kept.PicturesDeletedAt != nil || kept.Width != c.Width {
		return views, "", nil
	}
	for i, path := range c.Paths {
		at := slices.IndexFunc(kept.Pages, func(p api.VisualCheckPage) bool { return p.Path == path })
		if at < 0 || !slices.Contains(kept.Pages[at].Pictures, api.VisualPictureAfter) {
			continue
		}
		picture, err := w.read(ctx, PictureKey(kept.AccountID, kept.DeploymentID, at+1, api.VisualPictureAfter))
		if err != nil {
			return nil, "", err
		}
		views[i] = &view{status: kept.Pages[at].StatusAfter, picture: picture}
	}
	return views, "", nil
}

func (w *Worker) read(ctx context.Context, key string) ([]byte, error) {
	body, err := w.Files.Get(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read kept picture: %w", err)
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, int64(api.SandboxScreenshotMaxBytes)))
	if err != nil {
		return nil, fmt.Errorf("read kept picture: %w", err)
	}
	return raw, nil
}

// shoot pictures each page once in the serving release, when it has an
// address, and twice in the new one.
func (w *Worker) shoot(ctx context.Context, acct state.Account, c state.ReleaseVisualCheck, origin, target string) ([]sandboxes.PageShot, error) {
	var urls []string
	for _, path := range c.Paths {
		if origin != "" {
			urls = append(urls, origin+path)
		}
		urls = append(urls, target+path, target+path)
	}
	shots, p := w.Shoot(ctx, acct, c.Width, urls)
	switch {
	case p == nil && len(shots) == len(urls):
		return shots, nil
	case p == nil:
		return nil, fmt.Errorf("pictured %d of %d pages", len(shots), len(urls))
	case p.Status == http.StatusTooManyRequests || p.Status >= http.StatusInternalServerError:
		return nil, errRetry{p.Detail}
	default:
		return nil, errFinal{p.Detail}
	}
}

func (w *Worker) compare(ctx context.Context, c *state.ReleaseVisualCheck, before []*view, after [][2]*view) error {
	w.comparing.Lock()
	defer w.comparing.Unlock()
	c.Pages = make([]api.VisualCheckPage, len(c.Paths))
	for i, path := range c.Paths {
		page, difference, err := comparePage(path, before[i], after[i][0], after[i][1], c.MaxDifference)
		if err != nil {
			return err
		}
		pictures := map[string][]byte{api.VisualPictureAfter: after[i][0].picture, api.VisualPictureDifference: difference}
		if before[i] != nil {
			pictures[api.VisualPictureBefore] = before[i].picture
		}
		for _, name := range []string{api.VisualPictureBefore, api.VisualPictureAfter, api.VisualPictureDifference} {
			if len(pictures[name]) == 0 {
				continue
			}
			if err := w.Files.Put(ctx, PictureKey(c.AccountID, c.DeploymentID, i+1, name), bytes.NewReader(pictures[name])); err != nil {
				return fmt.Errorf("keep picture: %w", err)
			}
			page.Pictures = append(page.Pictures, name)
		}
		c.Pages[i] = page
	}
	c.State, c.Detail = overall(c.Pages)
	return nil
}

// overall is the worst page's state: a page that looks different counts more
// than one that could not be compared.
func overall(pages []api.VisualCheckPage) (string, string) {
	first := true
	for _, want := range []string{api.VisualCheckChanged, api.VisualCheckFailed} {
		for _, p := range pages {
			if p.State != want {
				continue
			}
			if want == api.VisualCheckFailed {
				return want, p.Path + ": " + p.Note
			}
			return want, ""
		}
	}
	for _, p := range pages {
		first = first && p.State == api.VisualCheckFirst
	}
	if first {
		return api.VisualCheckFirst, ""
	}
	return api.VisualCheckUnchanged, ""
}

// comparePage says what differs from before to after. before is nil when
// there is nothing to compare with.
func comparePage(path string, before, after, again *view, maxDifference int) (api.VisualCheckPage, []byte, error) {
	page := api.VisualCheckPage{Path: path, StatusAfter: after.status, Pictures: []string{}}
	failed := func(note string) (api.VisualCheckPage, []byte, error) {
		page.State, page.Note = api.VisualCheckFailed, note
		return page, nil, nil
	}
	if after.problem != "" {
		return failed("in the new release, " + after.problem)
	}
	if before == nil {
		// Nothing shows whether an error is new, so somebody has to look.
		if after.status >= http.StatusBadRequest {
			return failed(fmt.Sprintf("answers %d", after.status))
		}
		page.State = api.VisualCheckFirst
		return page, nil, nil
	}
	page.StatusBefore = before.status
	switch {
	case before.problem != "":
		return failed("in the serving release, " + before.problem)
	case again.problem != "":
		return failed("in the new release, the second time, " + again.problem)
	case after.status == before.status && after.status >= http.StatusBadRequest:
		return failed(fmt.Sprintf("answers %d in both releases", after.status))
	}
	result, difference, err := comparePictures(before.picture, after.picture, again.picture)
	if errors.Is(err, visualdiff.ErrTooLarge) {
		return failed("the page is too large to compare")
	}
	if err != nil {
		return page, nil, err
	}
	percent := result.Percent()
	page.ChangedPercent = &percent
	page.State = api.VisualCheckUnchanged
	if result.Over(maxDifference) {
		page.State = api.VisualCheckChanged
	}
	switch {
	case after.status != before.status:
		page.State, page.Note = api.VisualCheckChanged, fmt.Sprintf("answers %d, before it was %d", after.status, before.status)
	case before.path != "" && after.path != before.path:
		page.State, page.Note = api.VisualCheckChanged, fmt.Sprintf("opens %s, before it was %s", after.path, before.path)
	}
	if page.State == api.VisualCheckUnchanged {
		difference = nil
	}
	return page, difference, nil
}

func comparePictures(before, after, again []byte) (visualdiff.Result, []byte, error) {
	var grids [3]visualdiff.Grid
	for i, raw := range [][]byte{before, after, again} {
		g, err := visualdiff.Read(raw, api.VisualCheckPixelsMax)
		if err != nil {
			return visualdiff.Result{}, nil, fmt.Errorf("compare pictures: %w", err)
		}
		grids[i] = g
	}
	result := visualdiff.Compare(grids[0], grids[1], grids[2])
	if result.Changed == 0 {
		return result, nil, nil
	}
	overlay, err := visualdiff.Overlay(after, result, api.VisualCheckPixelsMax)
	if err != nil {
		return result, nil, fmt.Errorf("draw difference: %w", err)
	}
	return result, overlay, nil
}

func (w *Worker) deleteOldPictures(ctx context.Context) {
	now := w.Now()
	old, err := w.Store.ReleaseVisualChecksWithOldPictures(ctx, now.AddDate(0, 0, -api.VisualCheckPictureDays), api.VisualCheckBatch)
	if err != nil {
		w.warn("list old pictures", "", err)
		return
	}
	for _, c := range old {
		if err := w.deletePictures(ctx, c); err != nil {
			w.warn("delete old pictures", c.DeploymentID, err)
			continue
		}
		if err := w.Store.MarkVisualCheckPicturesDeleted(ctx, c.DeploymentID, now); err != nil {
			w.warn("record deleted pictures", c.DeploymentID, err)
		}
	}
}

// deleteOrphanedPictures deletes the pictures of releases, apps and accounts
// that were deleted.
func (w *Worker) deleteOrphanedPictures(ctx context.Context) {
	orphaned, err := w.Store.OrphanedVisualCheckPictures(ctx, api.VisualCheckBatch)
	if err != nil {
		w.warn("list orphaned pictures", "", err)
		return
	}
	for _, c := range orphaned {
		if err := w.deletePictures(ctx, c); err != nil {
			w.warn("delete orphaned pictures", c.DeploymentID, err)
			continue
		}
		if err := w.Store.ForgetOrphanedVisualCheckPictures(ctx, c.DeploymentID); err != nil && !errors.Is(err, state.ErrNotFound) {
			w.warn("forget orphaned pictures", c.DeploymentID, err)
		}
	}
}

func (w *Worker) deletePictures(ctx context.Context, c state.ReleaseVisualCheck) error {
	for i, p := range c.Pages {
		for _, picture := range p.Pictures {
			if err := w.Files.Delete(ctx, PictureKey(c.AccountID, c.DeploymentID, i+1, picture)); err != nil && !storage.IsNotFound(err) {
				return err
			}
		}
	}
	return nil
}
