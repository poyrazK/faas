package imaged

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/rootfs"
	"github.com/onebox-faas/faas/pkg/state"
)

// Keep each fake's call history confined to one build path.
type concurrentImageBuilder struct {
	*fakeBuilder
	base            fakeBuilder
	onBase, onLayer func(context.Context) error
}

func (b *concurrentImageBuilder) BuildBase(ctx context.Context, in rootfs.BaseBuildInput) (rootfs.BaseBuildResult, error) {
	if err := b.onBase(ctx); err != nil {
		return rootfs.BaseBuildResult{}, err
	}
	return b.base.BuildBase(ctx, in)
}

func (b *concurrentImageBuilder) BuildFullRootfs(ctx context.Context, in rootfs.BuildFullRootfsInput) (rootfs.BuildResult, error) {
	if err := b.onLayer(ctx); err != nil {
		return rootfs.BuildResult{}, err
	}
	return b.fakeBuilder.BuildFullRootfs(ctx, in)
}

func minimalBaseFixture(t *testing.T, explicit bool) (*Handler, *testHarness, *concurrentImageBuilder, *bytes.Buffer) {
	t.Helper()
	digest := func(char string) string { return "sha256:" + strings.Repeat(char, 64) }
	t.Setenv("FAAS_DEPLOY_BASE_REF_MINIMAL", "registry.example/base@"+digest("a"))
	t.Setenv(testDeployBaseRefEnv, "")
	th := newTestHarness(t, state.DeploymentKindImage, api.PlanPro, "")
	th.dep.ImageDigest = "registry.example/app@" + digest("b")
	th.dep.FullRootfsAllowAuto = true
	if explicit {
		th.dep.FullRootfsOverride = &explicit
	}
	th.createReplacementDeployment(t)
	p := &fakeManifestPuller{
		appRef:       th.dep.ImageDigest,
		appManifest:  oci.Manifest{Config: oci.Descriptor{Digest: digest("c")}, Layers: []oci.Descriptor{{Digest: digest("e")}}},
		baseManifest: oci.Manifest{Config: oci.Descriptor{Digest: digest("d")}, Layers: []oci.Descriptor{{Digest: digest("f")}}},
		appConfig:    oci.Config{Entrypoint: []string{"/server"}, DiffIDs: []string{digest("e")}},
		baseConfig:   oci.Config{DiffIDs: []string{digest("f")}},
		layerBlobs:   map[string][]byte{digest("e"): []byte("app"), digest("f"): []byte("base")},
	}
	p.putConfig(digest("c"), p.appConfig)
	p.putConfig(digest("d"), p.baseConfig)
	b := &concurrentImageBuilder{fakeBuilder: th.bld}
	logs := &bytes.Buffer{}
	h := New(th.store, th.notif, p, b, "", th.appsR, slog.New(slog.NewJSONHandler(logs, nil))).
		WithNodeName("node-a").WithStorage(mustLocalStorage(t, th.appsR)).WithRuntimeBaseStaging().
		WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return &ScanResult{}, nil })
	return h, th, b, logs
}

func TestMinimalBaseConcurrentPreparation(t *testing.T) {
	for _, name := range []string{"auto", "explicit", "stale", "layer_failure", "base_failure", "cancel"} {
		t.Run(name, func(t *testing.T) {
			h, th, b, logs := minimalBaseFixture(t, name == "explicit")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			baseStarted, layerStarted := make(chan struct{}), make(chan struct{})
			baseExited := make(chan struct{})
			baseErr, layerErr := errors.New("base failed"), errors.New("layer failed")
			var stages int
			b.onBase = func(ctx context.Context) error {
				stages++
				if stages > 1 {
					return nil
				}
				defer close(baseExited)
				close(baseStarted)
				select {
				case <-layerStarted:
				case <-ctx.Done():
					return ctx.Err()
				}
				switch name {
				case "stale":
					return state.ErrApplicationStandardRuntimeStale
				case "base_failure":
					return baseErr
				case "layer_failure", "cancel":
					<-ctx.Done()
					return ctx.Err()
				}
				return nil
			}
			b.onLayer = func(ctx context.Context) error {
				close(layerStarted)
				select {
				case <-baseStarted:
				case <-ctx.Done():
					return errors.New("base did not start during conversion")
				}
				if name == "layer_failure" {
					return layerErr
				}
				if name == "cancel" {
					cancel()
					return ctx.Err()
				}
				return nil
			}
			payload := snapshotBootPayload{AppID: th.app.ID, DeploymentID: th.dep.ID, NodeID: "node-a"}
			err := h.handleSnapshotBoot(ctx, payload)
			select {
			case <-baseExited:
			default:
				t.Fatalf("staging missing or leaked: %v, logs: %s", err, logs)
			}
			if !h.runtimeBaseMu.TryLock() {
				t.Fatal("staging lock leaked")
			}
			h.runtimeBaseMu.Unlock()
			if stages != 1 {
				t.Fatalf("staged %d times", stages)
			}
			if err != nil && findNotify(th.notif, db.NotifySnapshotPrime) != nil {
				t.Fatal("failed attempt advanced to prime")
			}
			switch name {
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("cancel: %v", err)
				}
				return
			case "layer_failure":
				if !errors.Is(err, layerErr) {
					t.Fatalf("layer failure masked: %v", err)
				}
				return
			case "base_failure":
				if !errors.Is(err, baseErr) {
					t.Fatalf("base failure lost: %v", err)
				}
				return
			case "stale":
				if !errors.Is(err, errImagePreparationRecovery) || !errors.Is(err, errRuntimeBaseStale) {
					t.Fatalf("stale not recoverable: %v", err)
				}
				err = h.handleSnapshotBoot(ctx, payload)
				if stages != 2 {
					t.Fatalf("recovery did not stage again: %v", err)
				}
			}
			if err != nil || len(th.bld.fullRootfsCalls) != 1 || findNotify(th.notif, db.NotifySnapshotPrime) == nil {
				t.Fatalf("builds=%d err=%v, logs: %s", len(th.bld.fullRootfsCalls), err, logs)
			}
			for _, line := range bytes.Split(logs.Bytes(), []byte("\n")) {
				var fields map[string]any
				if json.Unmarshal(line, &fields) == nil && fields["msg"] == "imaged: image preparation timing" {
					_, timed := fields["runtime_base_stage_ms"]
					if fields["runtime_base_parallel"] != (name != "stale") || timed != (name != "stale") || fields["runtime_base_ms"] == nil {
						t.Fatalf("wrong staging timing: %s", line)
					}
					return
				}
			}
			t.Fatal("missing preparation timing")
		})
	}
}

func TestMinimalBaseEligibility(t *testing.T) {
	app, dep := state.App{Type: state.AppTypeApp}, state.Deployment{Kind: state.DeploymentKindImage}
	if !canStageMinimalBase(app, dep) {
		t.Fatal("ordinary image excluded")
	}
	for _, other := range []state.App{{Type: state.AppTypeFunction}, {Runtime: RuntimeNode22}, {RequireSigned: true}} {
		if canStageMinimalBase(other, dep) {
			t.Fatalf("unexpected app eligibility: %+v", other)
		}
	}
	for _, other := range []state.Deployment{{Kind: state.DeploymentKindDockerfile}, {Kind: dep.Kind, RuntimeBase: "selected"}, {Kind: dep.Kind, Sidecars: json.RawMessage(`[{}]`)}} {
		if canStageMinimalBase(app, other) {
			t.Fatalf("unexpected deployment eligibility: %+v", other)
		}
	}
	h := &Handler{}
	stage := &minimalBaseStage{}
	ctx := context.WithValue(t.Context(), imagePreparationClaimKey{}, imagePreparationClaim{id: "id", base: stage})
	h.startMinimalBase(ctx, "other")
	h.runtimeBaseMu.Lock()
	h.startMinimalBase(ctx, "id")
	h.runtimeBaseMu.Unlock()
	if stage.done != nil {
		t.Fatal("staged an unrelated deployment or queued on a busy lock")
	}
}

func TestMinimalBaseProducerChangedBeforeScan(t *testing.T) {
	for _, change := range []string{"producer", "bytes", "scan"} {
		t.Run(change, func(t *testing.T) { checkMinimalBaseReplacement(t, change) })
	}
}

func checkMinimalBaseReplacement(t *testing.T, change string) {
	h, store, _, _, ref := verifiedBaseFixture(t, "complete")
	t.Setenv("FAAS_DEPLOY_BASE_REF_MINIMAL", ref)
	t.Setenv(testDeployBaseRefEnv, "")
	scan := producedScanResult(t, false)
	h.WithGrypeRun(func(context.Context, string) (*ScanResult, error) { return scan, nil })
	s := &minimalBaseStage{}
	defer s.stop()
	ctx := context.WithValue(t.Context(), imagePreparationClaimKey{}, imagePreparationClaim{id: "dep", base: s})
	h.startMinimalBase(ctx, "dep")
	if s.done == nil {
		t.Fatal("expected shared base staging")
	}
	if err := s.wait(ctx, h); err != nil {
		t.Fatal(err)
	}
	if s.result.Producer.ID == "" {
		t.Fatal("missing verified base producer")
	}
	switch change {
	case "producer":
		replacement := s.result.Producer.Input
		replacement.ID = uuid.NewString()
		if _, err := store.PublishBaseImageProducer(ctx, replacement); err != nil {
			t.Fatal(err)
		}
	case "scan":
		current, err := store.GetCurrentBaseImageScan(ctx, s.result.StorageKey)
		if err != nil {
			t.Fatal(err)
		}
		failed := current.Input
		failed.ID, failed.Status, failed.Failure = uuid.NewString(), "failed", "scanner_unavailable"
		failed.ScannerName, failed.Report = "", nil
		if _, err := store.PublishBaseImageScan(ctx, failed); err != nil {
			t.Fatal(err)
		}
	case "bytes":
		other := bytes.Repeat([]byte("X"), int(s.result.Producer.Input.Artifact.Bytes))
		if err := h.storage.Put(ctx, s.result.StorageKey, bytes.NewReader(other)); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.wait(ctx, h); !errors.Is(err, errRuntimeBaseStale) {
		t.Fatalf("accepted obsolete base after %s changed: %v", change, err)
	}
}

func TestMinimalBaseBusyFallsBackAfterLayer(t *testing.T) {
	h, th, b, logs := minimalBaseFixture(t, true)
	h.runtimeBaseMu.Lock()
	var layerBuilt bool
	b.onLayer = func(context.Context) error {
		layerBuilt = true
		h.runtimeBaseMu.Unlock()
		return nil
	}
	b.onBase = func(context.Context) error {
		if !layerBuilt {
			return errors.New("base started before layer finished")
		}
		return nil
	}
	err := h.handleSnapshotBoot(t.Context(), snapshotBootPayload{AppID: th.app.ID, DeploymentID: th.dep.ID, NodeID: "node-a"})
	if err != nil || len(b.base.calls) != 1 || !bytes.Contains(logs.Bytes(), []byte(`"runtime_base_parallel":false`)) || findNotify(th.notif, db.NotifySnapshotPrime) == nil {
		t.Fatalf("serial fallback: %v, logs: %s", err, logs)
	}
}
