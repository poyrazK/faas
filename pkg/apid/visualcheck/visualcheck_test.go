package visualcheck_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/apid/visualcheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storage"
)

type files struct {
	mu   sync.Mutex
	kept map[string][]byte
}

func (f *files) Put(_ context.Context, key string, r io.Reader) error {
	raw, err := io.ReadAll(r)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kept[key] = raw
	return err
}

func (f *files) Get(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	raw, ok := f.kept[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

func (f *files) Delete(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.kept, key)
	return nil
}

func page(t *testing.T, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 320, 400))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(40, 40, 200, 120), image.NewUniform(c), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// site answers each release's pages; its keys are a release's ID and path.
type site map[string]sandboxes.PageShot

type fixture struct {
	store   *state.MemStore
	files   *files
	worker  *visualcheck.Worker
	site    site
	app     state.App
	now     time.Time
	problem *api.Problem
	asked   [][]string
}

func setup(t *testing.T, paths ...string) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{store: state.NewMemStore(), files: &files{kept: map[string][]byte{}}, site: site{}, now: time.Now().UTC()}
	acct, err := f.store.CreateAccount(ctx, "visual@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if f.app, err = f.store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "shop", RAMMB: 128, MaxConcurrency: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetVisualCheck(ctx, state.VisualCheck{AppID: f.app.ID, AccountID: acct.ID, Paths: paths, Width: 320, MaxDifference: 2}, true,
		f.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	f.worker = &visualcheck.Worker{Store: f.store, Files: f.files, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return f.now },
		Account: func(context.Context, state.App) (state.Account, error) { return acct, nil },
		Allowed: func(state.Account, state.App) bool { return true },
		Origin: func(_ context.Context, _ state.App, d state.Deployment) (string, error) {
			return "https://" + d.ID + ".example", nil
		},
		Shoot: func(_ context.Context, _ state.Account, width int, urls []string) ([]sandboxes.PageShot, *api.Problem) {
			f.asked = append(f.asked, urls)
			if f.problem != nil {
				return nil, f.problem
			}
			var out []sandboxes.PageShot
			for _, u := range urls {
				id, path, _ := strings.Cut(strings.TrimPrefix(u, "https://"), ".example")
				shot := f.site[id+path]
				if shot.URL == "" {
					shot.URL = u
				}
				out = append(out, shot)
			}
			return out, nil
		}}
	return f
}

func (f *fixture) release(t *testing.T, traffic int, shots map[string]sandboxes.PageShot) state.Deployment {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	d, err := f.store.CreateDeployment(context.Background(), state.Deployment{AppID: f.app.ID, ImageDigest: "sha256:x", CreatedAt: f.now, TrafficPercent: traffic,
		CanaryPreset: "balanced", CanaryTotalSteps: 4, RolloutState: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDeploymentLive(context.Background(), d.ID); err != nil {
		t.Fatal(err)
	}
	for path, shot := range shots {
		f.site[d.ID+path] = shot
	}
	return d
}

func (f *fixture) tick() {
	f.worker.Tick(context.Background())
	f.worker.Wait()
}

func (f *fixture) check(t *testing.T, d state.Deployment) state.ReleaseVisualCheck {
	t.Helper()
	f.tick()
	c, err := f.store.ReleaseVisualCheck(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// adr: 20261229210000
func TestCheckComparesWithTheServingRelease(t *testing.T) {
	blue, red := page(t, color.RGBA{B: 255, A: 255}), page(t, color.RGBA{R: 255, A: 255})
	ok := func(picture []byte) sandboxes.PageShot { return sandboxes.PageShot{Status: 200, Picture: picture} }
	f := setup(t, "/", "/pricing")
	first := f.release(t, 100, map[string]sandboxes.PageShot{"/": ok(blue), "/pricing": ok(blue)})
	if c := f.check(t, first); c.State != api.VisualCheckFirst || len(c.Pages) != 2 || !slices.Equal(c.Pages[0].Pictures, []string{"after"}) {
		t.Fatalf("first release = %+v", c)
	}

	same := f.release(t, 1, map[string]sandboxes.PageShot{"/": ok(blue), "/pricing": ok(blue)})
	if c := f.check(t, same); c.State != api.VisualCheckUnchanged || c.BaseDeploymentID != first.ID || *c.Pages[0].ChangedPercent != 0 {
		t.Fatalf("same pages = %+v", c)
	}
	last := f.asked[len(f.asked)-1]
	if len(last) != 6 || !strings.Contains(last[0], first.ID) || !strings.Contains(last[1], same.ID) || last[1] != last[2] {
		t.Fatalf("opened %v; want each page once in the serving release and twice in the new one", last)
	}

	changed := f.release(t, 1, map[string]sandboxes.PageShot{"/": ok(blue), "/pricing": ok(red)})
	c := f.check(t, changed)
	if c.State != api.VisualCheckChanged || c.Pages[0].State != api.VisualCheckUnchanged || c.Pages[1].State != api.VisualCheckChanged ||
		*c.Pages[1].ChangedPercent < 5 || !slices.Equal(c.Pages[1].Pictures, []string{"before", "after", "difference"}) {
		t.Fatalf("changed page = %+v", c)
	}
	if raw := f.files.kept[visualcheck.PictureKey(c.AccountID, c.DeploymentID, 2, "difference")]; len(raw) == 0 {
		t.Fatal("the difference was not kept")
	}

	gone := f.release(t, 1, map[string]sandboxes.PageShot{"/": {Status: 500, Picture: blue},
		"/pricing": {Status: 200, Picture: blue, URL: "https://login.example/"}})
	c = f.check(t, gone)
	if c.State != api.VisualCheckChanged || !strings.Contains(c.Pages[0].Note, "answers 500") || !strings.Contains(c.Pages[1].Note, "login.example") {
		t.Fatalf("another status and redirect = %+v", c)
	}
}

func TestCheckUsesKeptPicturesWhenTheOldReleaseIsGone(t *testing.T) {
	blue, red := page(t, color.RGBA{B: 255, A: 255}), page(t, color.RGBA{R: 255, A: 255})
	f := setup(t, "/")
	first := f.release(t, 100, map[string]sandboxes.PageShot{"/": {Status: 200, Picture: blue}})
	f.check(t, first)
	next := f.release(t, 100, map[string]sandboxes.PageShot{"/": {Status: 200, Picture: red}})
	if err := f.store.MarkDeploymentSuperseded(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	c := f.check(t, next)
	if c.State != api.VisualCheckChanged || c.BaseDeploymentID != first.ID || len(f.asked[len(f.asked)-1]) != 2 {
		t.Fatalf("against kept pictures = %+v, opened %v", c, f.asked)
	}
	// The pictures of the release that is gone are deleted after a while.
	f.now = f.now.AddDate(0, 0, api.VisualCheckPictureDays+1)
	f.tick()
	if _, kept := f.files.kept[visualcheck.PictureKey(c.AccountID, first.ID, 1, "after")]; kept {
		t.Error("the old release's pictures are still kept")
	}
	if _, kept := f.files.kept[visualcheck.PictureKey(c.AccountID, next.ID, 1, "after")]; !kept {
		t.Error("the serving release's pictures were deleted")
	}
}

func TestCheckRetriesAndGivesUp(t *testing.T) {
	f := setup(t, "/")
	d := f.release(t, 100, nil)
	f.problem = api.ErrCapacity("no browser is free")
	for attempt := 1; attempt <= api.VisualCheckAttemptsMax; attempt++ {
		c := f.check(t, d)
		if want := map[bool]string{true: api.VisualCheckFailed, false: api.VisualCheckPending}[attempt == api.VisualCheckAttemptsMax]; c.State != want ||
			c.Attempts != attempt || c.Detail != "no browser is free" {
			t.Fatalf("attempt %d = %+v", attempt, c)
		}
		f.now = f.now.Add(time.Hour)
	}
	// A refusal that will not pass is final at once.
	f.problem = api.NewProblem(http.StatusPaymentRequired, "x", "x", "over the spend cap")
	if c := f.check(t, f.release(t, 1, nil)); c.State != api.VisualCheckFailed || c.Attempts != 1 || c.Detail != "over the spend cap" {
		t.Fatalf("refused = %+v", c)
	}
	// So is a check the account may no longer run.
	f.worker.Allowed = func(state.Account, state.App) bool { return false }
	if c := f.check(t, f.release(t, 1, nil)); c.State != api.VisualCheckFailed || !strings.Contains(c.Detail, "turned off") {
		t.Fatalf("not allowed = %+v", c)
	}
}

func TestCheckFailsAPageThatDoesNotOpen(t *testing.T) {
	blue := page(t, color.RGBA{B: 255, A: 255})
	f := setup(t, "/")
	f.check(t, f.release(t, 100, map[string]sandboxes.PageShot{"/": {Status: 200, Picture: blue}}))
	d := f.release(t, 1, map[string]sandboxes.PageShot{"/": {Problem: "the page did not open"}})
	if c := f.check(t, d); c.State != api.VisualCheckPending {
		t.Fatalf("the first miss must be tried again: %+v", c)
	}
	f.now = f.now.Add(time.Hour)
	if c := f.check(t, d); c.State != api.VisualCheckFailed || !strings.Contains(c.Detail, "/: in the new release, the page did not open") {
		t.Fatalf("second miss = %+v", c)
	}
}

// A release with nothing to compare with does not pass with an error page.
func TestFirstCheckFailsOnAnErrorPage(t *testing.T) {
	f := setup(t, "/")
	d := f.release(t, 100, map[string]sandboxes.PageShot{"/": {Status: 500, Picture: page(t, color.Black)}})
	if c := f.check(t, d); c.State != api.VisualCheckFailed || c.Detail != "/: answers 500" {
		t.Fatalf("first release with an error page = %+v", c)
	}
}

func TestCheckOpensNoPagesOfAClosedApp(t *testing.T) {
	ctx := context.Background()
	f := setup(t, "/")
	require := true
	if _, err := f.store.UpdateApp(ctx, f.app.ID, state.UpdateAppParams{RequireAuthn: &require, SetRequireAuthn: true}); err != nil {
		t.Fatal(err)
	}
	if c := f.check(t, f.release(t, 100, nil)); c.State != api.VisualCheckFailed || c.Attempts != 1 || !strings.Contains(c.Detail, "sign in") || len(f.asked) != 0 {
		t.Fatalf("app that needs a key = %+v, opened %v", c, f.asked)
	}
	for name, app := range map[string]state.App{"key": {RequireAuthn: true}, "tenant": {PlatformTenantRequired: true}, "bearer": {PublicAuthMode: api.AppPublicAuthModeBearer},
		"addresses": {PublicAuthMode: api.AppPublicAuthModeIPAllowlist}, "internal": {Visibility: api.AppVisibilityInternal}} {
		if visualcheck.Closed(app) == "" {
			t.Errorf("%s: want closed", name)
		}
	}
	if why := visualcheck.Closed(state.App{PublicAuthMode: api.AppPublicAuthModeOpen}); why != "" {
		t.Errorf("open app: %s", why)
	}
}

// One account's slow pages must not delay another account's releases.
func TestSlowChecksDelayOnlyTheirAccount(t *testing.T) {
	ctx := context.Background()
	f := setup(t, "/")
	slow := f.release(t, 100, nil)
	other, err := f.store.CreateAccount(ctx, "other@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	blue, first := page(t, color.RGBA{B: 255, A: 255}), f.app
	started, release := make(chan string, 10), make(chan struct{})
	f.worker.Account = func(_ context.Context, app state.App) (state.Account, error) {
		return f.store.AccountByID(ctx, app.AccountID)
	}
	f.worker.Shoot = func(_ context.Context, acct state.Account, _ int, urls []string) ([]sandboxes.PageShot, *api.Problem) {
		started <- acct.ID
		if acct.ID == first.AccountID {
			<-release
		}
		shots := make([]sandboxes.PageShot, len(urls))
		for i := range shots {
			shots[i] = sandboxes.PageShot{URL: urls[i], Status: 200, Picture: blue}
		}
		return shots, nil
	}
	f.worker.Tick(ctx)
	if id := <-started; id != first.AccountID {
		t.Fatalf("started %s first", id)
	}
	waiting := f.release(t, 100, nil) // Of the busy account.
	if f.app, err = f.store.CreateApp(ctx, state.App{AccountID: other.ID, Slug: "cafe", RAMMB: 128, MaxConcurrency: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetVisualCheck(ctx, state.VisualCheck{AppID: f.app.ID, AccountID: other.ID, Paths: []string{"/"}, Width: 320}, true, f.now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	quick := f.release(t, 100, nil)
	f.worker.Tick(ctx)
	if id := <-started; id != other.ID {
		t.Fatalf("started %s next, want the other account", id)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		c, err := f.store.ReleaseVisualCheck(ctx, quick.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.State == api.VisualCheckFirst {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the other account still waits: %+v", c)
		}
	}
	if c, err := f.store.ReleaseVisualCheck(ctx, waiting.ID); err != nil || c.Attempts != 0 {
		t.Fatalf("the busy account's next check = %+v, %v", c, err)
	}
	close(release)
	f.worker.Wait()
	if c, err := f.store.ReleaseVisualCheck(ctx, slow.ID); err != nil || c.State != api.VisualCheckFirst {
		t.Fatalf("slow check = %+v, %v", c, err)
	}
	if c := f.check(t, waiting); c.Attempts != 1 {
		t.Fatalf("the check after it = %+v", c)
	}
}

// orphans is a store whose cascade deleted a check.
type orphans struct {
	visualcheck.Store
	left map[string]state.ReleaseVisualCheck
}

func (o orphans) OrphanedVisualCheckPictures(context.Context, int) ([]state.ReleaseVisualCheck, error) {
	return slices.Collect(maps.Values(o.left)), nil
}

func (o orphans) ForgetOrphanedVisualCheckPictures(_ context.Context, id string) error {
	delete(o.left, id)
	return nil
}

func TestPicturesOfDeletedReleasesAreDeleted(t *testing.T) {
	f := setup(t, "/")
	c := state.ReleaseVisualCheck{DeploymentID: "d", AccountID: "a", Pages: []api.VisualCheckPage{{Path: "/", Pictures: []string{"before", "after"}}}}
	for _, picture := range c.Pages[0].Pictures {
		f.files.kept[visualcheck.PictureKey("a", "d", 1, picture)] = []byte("jpeg")
	}
	left := map[string]state.ReleaseVisualCheck{"d": c}
	f.worker.Store = orphans{f.store, left}
	f.tick()
	if len(f.files.kept) != 0 || len(left) != 0 {
		t.Fatalf("kept %v, rows %v", f.files.kept, left)
	}
}
