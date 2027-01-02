package agents_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/tarball"
)

const buildYAML = `agents:
  - name: triage
    harness: { build: ./agents/triage, run: [node, agent.mjs] }
    prompt: agents/triage.md
  - name: review
    harness: { build: agents/triage, run: [node, review.mjs] }
    prompt: agents/review.md
`

type fakeImageStore struct {
	fakeDevStore
	images map[string]agentstore.Image
	taken  bool // another request records the image first
	builds []string
	// evictable is how many images can make room, and evicted how many did.
	evictable, evicted int
}

func (f *fakeImageStore) EvictImage(ctx context.Context, accountID string, _ time.Time, remove agentstore.ImageRemover) (bool, error) {
	if f.evicted == f.evictable {
		return false, nil
	}
	f.evicted++
	return true, remove(ctx, accountID, "app-old")
}

func (f *fakeImageStore) Image(_ context.Context, _, digest string) (agentstore.Image, error) {
	if image, ok := f.images[digest]; ok {
		return image, nil
	}
	return agentstore.Image{State: agentstore.ImageMissing}, nil
}

func (f *fakeImageStore) AddImage(_ context.Context, _, digest, appID string) (bool, error) {
	if f.taken {
		f.images[digest] = agentstore.Image{AppID: "theirs", State: agentstore.ImageBuilding}
		return false, nil
	}
	f.images[digest] = agentstore.Image{AppID: appID, State: agentstore.ImageMissing}
	return true, nil
}

func (f *fakeImageStore) SetImageBuild(_ context.Context, _, digest, deploymentID string) error {
	f.builds = append(f.builds, deploymentID)
	f.images[digest] = agentstore.Image{AppID: f.images[digest].AppID, State: agentstore.ImageBuilding}
	return nil
}

func (f *fakeImageStore) SweepImages(context.Context, time.Time, int, agentstore.ImageRemover) (int, error) {
	return 0, nil
}

// buildApps records what the handler asks of the build apps.
type buildApps struct {
	created, built, deleted, narrowed []string
	// full refuses a new app until one is deleted.
	full bool
}

// agentPackage is the archive of an agent's package folder.
func agentPackage(t *testing.T) string {
	t.Helper()
	name := filepath.Join(t.TempDir(), "package.tar.gz")
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, file := range []string{"package.json", "package-lock.json", "agent.ts"} {
		if err := tw.WriteHeader(&tar.Header{Name: file, Mode: 0o644, Size: 2}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("{}")); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), os.WriteFile(name, buf.Bytes(), 0o600)); err != nil {
		t.Fatal(err)
	}
	return name
}

func (b *buildApps) handler(t *testing.T, store *fakeImageStore) *agents.Handler {
	t.Helper()
	h := newHandler(&store.fakeStore)
	h.Store = store
	h.ImageBuilds = agents.ImageBuilds{
		CreateApp: func(_ context.Context, acct state.Account) (string, *api.Problem) {
			if b.full {
				return "", api.ErrAgentLimit(acct.Plan, "AgentImagesPerAccount", 1, 2)
			}
			b.created = append(b.created, "app-new")
			return "app-new", nil
		},
		Build: func(_ context.Context, _ state.Account, appID string, pack func(string) error) (string, *api.Problem) {
			if err := pack(filepath.Join(t.TempDir(), "context.tar.gz")); err != nil {
				return "", api.ErrValidation(err.Error())
			}
			b.built = append(b.built, appID)
			return "dep-1", nil
		},
		DeleteApp: func(_ context.Context, _, appID string) error {
			b.deleted, b.full = append(b.deleted, appID), false
			return nil
		},
		Narrow: func(archive, dir, _ string) error {
			b.narrowed = append(b.narrowed, archive+":"+dir)
			return nil
		},
	}
	return h
}

// adr: 20261223120000 §6 — a deploy builds each image once, and only when the
// account does not have it.
func TestBuildSourceImages(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for name, tc := range map[string]struct {
		have    *agentstore.Image
		taken   bool
		created int
		built   string
		deleted int
	}{
		"new image":            {created: 1, built: "app-new"},
		"ready":                {have: &agentstore.Image{AppID: "app-1", State: agentstore.ImageReady}},
		"being built":          {have: &agentstore.Image{AppID: "app-1", State: agentstore.ImageBuilding}},
		"failed before":        {have: &agentstore.Image{AppID: "app-1", State: agentstore.ImageFailed}, built: "app-1"},
		"files gone":           {have: &agentstore.Image{AppID: "app-1", State: agentstore.ImageMissing}, built: "app-1"},
		"another deploy first": {taken: true, created: 1, deleted: 1},
	} {
		t.Run(name, func(t *testing.T) {
			m, err := gregalemanifest.ParseBytes([]byte(buildYAML))
			if err != nil {
				t.Fatal(err)
			}
			m.AgentSource = gregalemanifest.AgentSource{Archive: "src.tar.gz", Dir: "shop"}
			if err := m.ResolveAgentBuilds(map[string]string{"agents/triage": digest}); err != nil {
				t.Fatal(err)
			}
			store, apps := &fakeImageStore{images: map[string]agentstore.Image{}, taken: tc.taken}, &buildApps{}
			if tc.have != nil {
				store.images[digest] = *tc.have
			}
			if prob := apps.handler(t, store).BuildSourceImages(context.Background(), state.Account{ID: "acct"}, m); prob != nil {
				t.Fatal(prob.Detail)
			}
			if len(apps.created) != tc.created || strings.Join(apps.built, ",") != tc.built || len(apps.deleted) != tc.deleted {
				t.Fatalf("created %v, built %v, deleted %v", apps.created, apps.built, apps.deleted)
			}
			if tc.built != "" && (len(store.builds) != 1 || strings.Join(apps.narrowed, ",") != "src.tar.gz:shop/agents/triage") {
				t.Fatalf("builds %v from %v", store.builds, apps.narrowed)
			}
		})
	}
}

// A dev run starts only on a ready image; the answers tell the CLI whether to
// upload, wait or give up.
func TestDevRunImageAnswers(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for name, tc := range map[string]struct {
		state  agentstore.ImageState
		source string
		status int
		code   string
	}{
		"ready":      {state: agentstore.ImageReady, status: http.StatusAccepted},
		"building":   {state: agentstore.ImageBuilding, status: http.StatusConflict, code: api.CodeAgentImageBuilding},
		"failed":     {state: agentstore.ImageFailed, status: http.StatusUnprocessableEntity, code: api.CodeAgentImageFailed},
		"missing":    {state: agentstore.ImageMissing, status: http.StatusUnprocessableEntity, code: api.CodeAgentImageMissing},
		"bad source": {state: agentstore.ImageMissing, source: "nope", status: http.StatusBadRequest},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeImageStore{images: map[string]agentstore.Image{digest: {AppID: "app-1", State: tc.state, Error: "exit 1"}}}
			raw, err := json.Marshal(api.CreateAgentDevRunRequest{Manifest: buildYAML, Prompt: "Draft", BuildDigest: digest, BuildSourceSHA256: tc.source})
			if err != nil {
				t.Fatal(err)
			}
			r := httptest.NewRequest(http.MethodPost, "/v1/agents/triage/dev-runs", bytes.NewReader(raw))
			r.SetPathValue("agent", "triage")
			w := httptest.NewRecorder()
			(&buildApps{}).handler(t, store).CreateDevRun(w, r, state.Account{ID: "acct", Plan: api.PlanPro})
			if w.Code != tc.status || tc.code != "" && problemCode(t, w) != tc.code {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if tc.status == http.StatusAccepted != (store.admitted == 1) {
				t.Fatalf("admitted %d runs", store.admitted)
			}
		})
	}
}

// An uploaded build folder must be the one its digest names.
func TestUploadedContextMustMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "context.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte("FROM node:22\n")
	if err := errors.Join(tw.WriteHeader(&tar.Header{Name: "Dockerfile", Mode: 0o644, Size: int64(len(body))}), func() error { _, err := tw.Write(body); return err }(),
		tw.Close(), gz.Close(), f.Close()); err != nil {
		t.Fatal(err)
	}
	if err := agents.CheckContext(path, strings.Repeat("a", 64)); !errors.Is(err, agents.ErrImageContext) {
		t.Fatalf("accepted another folder: %v", err)
	}
}

// A small upload that declares a huge file is refused before it is read.
func TestUploadedFolderIsBounded(t *testing.T) {
	for size, want := range map[int64]tarball.ShapeErrorKind{4: "", api.SourceArchiveMaxExpandedBytes + 1: tarball.ShapeTooLarge} {
		path := filepath.Join(t.TempDir(), "folder.tar.gz")
		var raw bytes.Buffer
		gz := gzip.NewWriter(&raw)
		tw := tar.NewWriter(gz)
		if err := tw.WriteHeader(&tar.Header{Name: "agent.ts", Mode: 0o644, Size: size}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("code")); err != nil {
			t.Fatal(err)
		}
		// The huge file's content is missing, so only its header can be judged.
		_ = tw.Close()
		if err := errors.Join(gz.Close(), os.WriteFile(path, raw.Bytes(), 0o600)); err != nil {
			t.Fatal(err)
		}
		err := agents.CheckUploaded(path)
		var shape *tarball.ShapeError
		if want == "" && err != nil || want != "" && (!errors.As(err, &shape) || shape.Kind != want) {
			t.Fatalf("size %d: %v", size, err)
		}
	}
}
