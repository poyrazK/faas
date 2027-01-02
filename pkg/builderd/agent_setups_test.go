package builderd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/builderd"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
)

type fakeSetupStore struct {
	claim  *agentsetups.Claim
	built  *agentsetups.Built
	failed *agentsetups.Failure
}

func (s *fakeSetupStore) ClaimBuild(context.Context, string) (agentsetups.Claim, bool, error) {
	if s.claim == nil {
		return agentsetups.Claim{}, false, nil
	}
	c := *s.claim
	s.claim = nil
	return c, true, nil
}
func (s *fakeSetupStore) ExtendBuild(context.Context, agentsetups.Claim, string) error { return nil }
func (s *fakeSetupStore) FinishBuild(_ context.Context, _ agentsetups.Claim, _ string, b agentsetups.Built) error {
	s.built = &b
	return nil
}
func (s *fakeSetupStore) FailBuild(_ context.Context, _ agentsetups.Claim, _ string, f agentsetups.Failure) error {
	s.failed = &f
	return nil
}

// setupVM answers every build with outcome, and with an image of layer when
// the build succeeded.
type setupVM struct {
	t       *testing.T
	root    string
	layer   []byte
	outcome builderd.BuildOutcome
	spawned []builderd.VMRequest
}

func (v *setupVM) Spawn(_ context.Context, r builderd.VMRequest) (builderd.BuildHandle, error) {
	v.spawned = append(v.spawned, r)
	return builderd.BuildHandle{BuildID: r.BuildID}, nil
}
func (v *setupVM) Cancel(context.Context, string) error { return nil }
func (v *setupVM) WaitForCompletion(_ context.Context, h builderd.BuildHandle) (builderd.BuildOutcome, error) {
	out := v.outcome
	out.BuildID = h.BuildID
	if out.ExitCode != 0 {
		return out, nil
	}
	out.ExportDir = filepath.Join(v.root, h.BuildID)
	out.OCIImage = filepath.Join(out.ExportDir, "build", "out", "image.tar")
	if err := os.MkdirAll(filepath.Dir(out.OCIImage), 0o700); err != nil {
		v.t.Fatal(err)
	}
	sum := sha256.Sum256(v.layer)
	config, _ := json.Marshal(map[string]any{"os": "linux", "architecture": "amd64", "config": map[string]any{},
		"rootfs": map[string]any{"type": "layers", "diff_ids": []string{"sha256:" + hex.EncodeToString(sum[:])}}})
	manifest, _ := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{"setup:1"}, "Layers": []string{"l/layer.tar"}}})
	save := ctxTar(v.t, ctxFile{"l/layer.tar", string(v.layer)}, ctxFile{"config.json", string(config)}, ctxFile{"manifest.json", string(manifest)})
	if err := os.WriteFile(out.OCIImage, save, 0o600); err != nil {
		v.t.Fatal(err)
	}
	return out, nil
}

func TestAgentSetupBuild(t *testing.T) {
	const acct = "11111111-1111-1111-1111-111111111111"
	secret := "const GITHUB_TOKEN = \"ghp_" + "aBcDeFgHiJkLmNoPqRsTuVwXyZ0123456789\"\n"
	archive := githubTarGz(t, ctxFile{"package.json", "{}"}, ctxFile{"package-lock.json", "{}"})
	sum := sha256.Sum256(archive)
	spec := agentsetups.Spec{Command: "npm ci", BaseImage: "registry.example/agent-base@sha256:" + strings.Repeat("a", 64),
		InputKey: agentrunproto.InputImageKey(acct, hex.EncodeToString(sum[:])), InputSHA256: hex.EncodeToString(sum[:]), InputBytes: int64(len(archive))}
	layer := ctxTar(t, ctxFile{"repo/", ""}, ctxFile{"repo/package.json", "{}"}, ctxFile{"repo/package-lock.json", "changed"},
		ctxFile{"repo/node_modules/pad.js", "pad"}, ctxFile{"home/.cache/x", "x"})
	one := 1
	for name, tc := range map[string]struct {
		outcome  builderd.BuildOutcome
		layer    []byte
		noInput  bool
		want     *agentsetups.Failure
		retried  bool
		logHas   string
		noBuilds bool
	}{
		"built": {layer: layer},
		"the command fails": {outcome: builderd.BuildOutcome{ExitCode: 1, FailureClass: "FailureUserError", LogTail: "#8 0.1 npm error E404\n#8 0.2 gregale-setup-exit=1\n"},
			want: &agentsetups.Failure{Code: agentsetups.CodeCommand, ExitCode: &one}, logHas: "npm error E404\n"},
		"the command takes too long": {outcome: builderd.BuildOutcome{ExitCode: 124, FailureClass: "FailureTimeout", LogTail: "#8 0.1 compiling\n"},
			want: &agentsetups.Failure{Code: agentsetups.CodeCommand}, logHas: "longer than 15 minutes"},
		"the command uses too much memory": {outcome: builderd.BuildOutcome{ExitCode: 137, FailureClass: "FailureOOM"},
			want: &agentsetups.Failure{Code: agentsetups.CodeCommand}, logHas: "memory"},
		"the builder fails":          {outcome: builderd.BuildOutcome{ExitCode: 1, FailureClass: "FailureInfra", LogTail: "failed to pull\n"}, retried: true},
		"tenants needed the builder": {outcome: builderd.BuildOutcome{ExitCode: 137, FailureClass: "FailureOOM", PreemptedForTenants: true}, retried: true},
		"a secret": {layer: ctxTar(t, ctxFile{"repo/", ""}, ctxFile{"repo/config.js", secret}),
			want: &agentsetups.Failure{Code: agentsetups.CodeSecret}, logHas: "repo/config.js"},
		"the input is gone": {noInput: true, want: &agentsetups.Failure{Code: agentsetups.CodeInterrupted}, noBuilds: true},
	} {
		t.Run(name, func(t *testing.T) {
			backend, err := storage.NewLocalStorageBackend(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if !tc.noInput {
				var drive bytes.Buffer
				if err := agentrunproto.WriteInputImage(&drive, bytes.NewReader(archive), int64(len(archive)), sum); err != nil {
					t.Fatal(err)
				}
				if err := backend.Put(t.Context(), spec.InputKey, &drive); err != nil {
					t.Fatal(err)
				}
			}
			store := &fakeSetupStore{claim: &agentsetups.Claim{ID: "22222222-2222-2222-2222-222222222222", AccountID: acct, Key: strings.Repeat("b", 64), Plan: api.PlanPro, Spec: spec}}
			vm := &setupVM{t: t, root: t.TempDir(), layer: tc.layer, outcome: tc.outcome}
			mkfs := &fakeMkfs{staged: map[string][]string{}}
			spool := t.TempDir()
			b := builderd.New(state.NewMemStore(), nil, vm, builderd.NewCache(t.TempDir()), builderd.NewDetector(), nil,
				builderd.Config{SourceSpoolDir: spool}, slog.New(slog.NewTextHandler(io.Discard, nil))).WithAgentSetups(store, backend, mkfs, "node-a")
			if _, err := b.ProcessNext(t.Context()); (err != nil) != tc.retried {
				t.Fatalf("ProcessNext: %v", err)
			}
			if left, _ := os.ReadDir(spool); len(left) != 0 {
				t.Errorf("left in the spool: %v", left)
			}
			if n := len(vm.spawned); n != 1 && !tc.noBuilds || n != 0 && tc.noBuilds {
				t.Errorf("%d builder VMs", n)
			}
			if tc.want == nil && store.failed != nil || tc.want != nil && store.failed == nil || (store.built != nil) != (tc.want == nil && !tc.retried) {
				t.Fatalf("built %+v, failed %+v", store.built, store.failed)
			}
			if tc.want != nil {
				got := *store.failed
				if got.Code != tc.want.Code || (got.ExitCode == nil) != (tc.want.ExitCode == nil) || got.ExitCode != nil && *got.ExitCode != *tc.want.ExitCode || !strings.Contains(got.LogTail, tc.logHas) {
					t.Fatalf("failed %+v, want %+v with %q", got, tc.want, tc.logHas)
				}
			}
			if store.built == nil {
				return
			}
			if want := agentsetups.ImageKey(acct, "22222222-2222-2222-2222-222222222222"); store.built.StorageKey != want || store.built.Bytes == 0 || !slices.Equal(store.built.ChangedFiles, []string{"package-lock.json"}) {
				t.Errorf("built %+v", store.built)
			}
			if got := mkfs.staged["agentsetup"]; !slices.Equal(got, []string{"home/.cache/x", "repo/node_modules/pad.js"}) || mkfs.owned != 1 {
				t.Errorf("the image holds %v, owned %d times", got, mkfs.owned)
			}
			if _, err := backend.Get(t.Context(), store.built.StorageKey); err != nil {
				t.Errorf("stored image: %v", err)
			}
		})
	}
}
