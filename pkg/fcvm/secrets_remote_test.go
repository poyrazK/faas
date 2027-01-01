package fcvm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/crashcrypt"
	"github.com/onebox-faas/faas/pkg/storage"
)

// adr: 20261110210000 — with a runtime opener (secretd), vmmd opens app
// secrets without any runtime identity of its own.

type fakeOpener struct {
	values map[string]string
	err    error
	calls  []string
}

func (f *fakeOpener) OpenAppSecrets(_ context.Context, appID string, entries []SealedEnvEntry) (map[string]string, error) {
	f.calls = append(f.calls, appID)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]string{}
	for _, e := range entries {
		if v, ok := f.values[e.Key]; ok {
			out[e.Key] = v
		}
	}
	return out, nil
}

func TestRuntimeOpenerOpensWithoutLocalIdentity(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	opener := &fakeOpener{values: map[string]string{"DB_URL": "postgres://x", "API_KEY": "k"}}
	m.SetRuntimeSecretOpener(opener)
	entries := []SealedEnvEntry{{Key: "DB_URL", Ciphertext: []byte("c1")}, {Key: "API_KEY", SourceKey: "KEY", Ciphertext: []byte("c2")}}

	secrets, err := m.UnsealRuntimeSecrets(context.Background(), "app-1", entries, "acct")
	if err != nil || secrets["DB_URL"] != "postgres://x" || secrets["API_KEY"] != "k" {
		t.Fatalf("UnsealRuntimeSecrets = %v, %v", secrets, err)
	}
	files, _, err := m.prepareWakeFiles(context.Background(), WakeRequest{AppID: "app-1", AccountID: "acct", SealedEnvEntries: entries})
	if err != nil || !strings.Contains(string(files), "postgres://x") {
		t.Fatalf("prepareWakeFiles = %s, %v", files, err)
	}
	if strings.Join(opener.calls, ",") != "app-1,app-1" {
		t.Fatalf("opener calls = %v", opener.calls)
	}
}

func TestRuntimeOpenerRefusals(t *testing.T) {
	entries := []SealedEnvEntry{{Key: "DB_URL", Ciphertext: []byte("c1")}, {Key: "API_KEY", Ciphertext: []byte("c2")}}
	for _, tc := range []struct {
		name   string
		opener *fakeOpener
		appID  string
		want   string
	}{
		{name: "partial answer", opener: &fakeOpener{values: map[string]string{"DB_URL": "x"}}, appID: "app-1", want: "returned 1 values for 2 entries"},
		{name: "opener refuses", opener: &fakeOpener{err: errors.New("permission denied")}, appID: "app-1", want: "permission denied"},
		{name: "no app id", opener: &fakeOpener{values: map[string]string{"DB_URL": "x", "API_KEY": "y"}}, want: "needs the app id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newTestManager(&fakeRunner{}, &fakeVMM{})
			m.SetRuntimeSecretOpener(tc.opener)
			secrets, err := m.UnsealRuntimeSecrets(context.Background(), tc.appID, entries, "acct")
			if err == nil || !strings.Contains(err.Error(), tc.want) || secrets != nil {
				t.Fatalf("UnsealRuntimeSecrets = %v, %v; want %q", secrets, err, tc.want)
			}
			files, _, err := m.prepareWakeFiles(context.Background(), WakeRequest{AppID: tc.appID, AccountID: "acct", SealedEnvEntries: entries})
			if err == nil || files != nil {
				t.Fatalf("prepareWakeFiles = %s, %v; want an error and no file", files, err)
			}
		})
	}
}

// Without an opener and without an identity, nothing opens (unchanged).
func TestNoOpenerNoIdentityStillRefuses(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	_, err := m.UnsealRuntimeSecrets(context.Background(), "app-1", []SealedEnvEntry{{Key: "A", Ciphertext: []byte("c")}}, "acct")
	if !errors.Is(err, ErrNoHostKey) {
		t.Fatalf("err = %v, want ErrNoHostKey", err)
	}
}

type fakeCaptureOpener struct {
	fakeOpener
	key   *agekey.Identity
	calls []string
}

func (f *fakeCaptureOpener) OpenCaptureKey(_ context.Context, appID, captureID string) (*agekey.Identity, error) {
	f.calls = append(f.calls, appID+"/"+captureID)
	return f.key, nil
}

// Slice 3d: with a runtime opener that opens capture keys, a sealed capture
// restores without any runtime identity on this node.
func TestSealedCaptureKeyFromRuntimeOpener(t *testing.T) {
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	key, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	m.WithStorage(be)
	opener := &fakeCaptureOpener{key: key}
	m.SetRuntimeSecretOpener(opener)
	snap := &Snapshot{CaptureID: "cap-1", SealedKey: []byte("sealed elsewhere")}
	if err := m.openSealedSnapshot(context.Background(), "app-1", snap); err != nil {
		t.Fatal(err)
	}
	if strings.Join(opener.calls, ",") != "app-1/cap-1" || snap.Storage == nil {
		t.Fatalf("calls = %v, storage = %v", opener.calls, snap.Storage)
	}
	if err := m.openSealedSnapshot(context.Background(), "", &Snapshot{CaptureID: "cap-1", SealedKey: []byte("x")}); err == nil {
		t.Fatal("a capture without its app id opened remotely")
	}
	// Without an opener and without an identity, nothing opens (unchanged).
	local := newTestManager(&fakeRunner{}, &fakeVMM{})
	local.WithStorage(be)
	if err := local.openSealedSnapshot(context.Background(), "app-1", &Snapshot{CaptureID: "cap-1", SealedKey: []byte("x")}); !errors.Is(err, ErrNoCaptureKey) {
		t.Fatalf("local without identity = %v, want ErrNoCaptureKey", err)
	}
}

// Slice 3e: a node with no runtime identity seals capture keys to the
// runtime recipient it was given, so only the holder of the runtime
// identity (secretd) opens them; this node cannot.
func TestCaptureKeySealedToTheRuntimeRecipient(t *testing.T) {
	be, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	m.WithStorage(be)
	if _, _, err := m.SealCaptureStorage("cap-1"); !errors.Is(err, ErrNoCaptureKey) {
		t.Fatalf("no identity, no recipient = %v, want ErrNoCaptureKey", err)
	}
	runtimeID, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m.SetCaptureRecipient(runtimeID.Recipient())
	_, sealed, err := m.SealCaptureStorage("cap-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crashcrypt.OpenKey([]*agekey.Identity{runtimeID}, "cap-1", sealed); err != nil {
		t.Fatalf("the runtime identity does not open the capture key: %v", err)
	}
	// A host identity loaded beside it does not take over the sealing.
	hostID, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	m.SetHostIdentities([]*agekey.Identity{hostID})
	if _, sealed, err = m.SealCaptureStorage("cap-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := crashcrypt.OpenKey([]*agekey.Identity{hostID}, "cap-2", sealed); err == nil {
		t.Fatal("the node's own identity opens a capture key sealed to the runtime recipient")
	}
}

type fakeSidecarOpener struct {
	fakeOpener
	env   map[string]string
	calls []string
}

func (f *fakeSidecarOpener) OpenSidecarEnv(_ context.Context, appID, deploymentID, sidecar string) (map[string]string, error) {
	f.calls = append(f.calls, appID+"/"+deploymentID+"/"+sidecar)
	out := map[string]string{}
	for k, v := range f.env {
		out[k] = v
	}
	return out, nil
}

// Slice 3d: sidecar direct env opens by reference, with exactly the keys
// schedd delivered, and app secrets still go through the opener.
func TestSidecarEnvFromRuntimeOpener(t *testing.T) {
	newReq := func() *WakeRequest {
		return &WakeRequest{AppID: "app-1", DeploymentID: "dep-1", AccountID: "acct", Sidecars: []WorkloadSpec{{
			Name:          "proxy",
			SealedEnv:     []SealedEnvEntry{{Key: "TOKEN", Ciphertext: []byte("declared")}},
			SealedSecrets: []SealedEnvEntry{{Key: "DB_URL", Ciphertext: []byte("c")}},
		}}}
	}
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	opener := &fakeSidecarOpener{fakeOpener: fakeOpener{values: map[string]string{"DB_URL": "postgres://x"}}, env: map[string]string{"TOKEN": "s3cret"}}
	m.SetRuntimeSecretOpener(opener)
	req := newReq()
	if err := m.prepareSidecarEnvFiles(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	got := string(req.Sidecars[0].preparedEnvJSON)
	if !strings.Contains(got, `"TOKEN":"s3cret"`) || !strings.Contains(got, `"DB_URL":"postgres://x"`) {
		t.Fatalf("prepared env = %s", got)
	}
	if strings.Join(opener.calls, ",") != "app-1/dep-1/proxy" {
		t.Fatalf("sidecar calls = %v", opener.calls)
	}

	// The deployment now declares another key than schedd delivered.
	opener.env = map[string]string{"OTHER": "x"}
	if err := m.prepareSidecarEnvFiles(context.Background(), newReq()); err == nil || !strings.Contains(err.Error(), "no value for") {
		t.Fatalf("mismatched keys = %v", err)
	}
	// An opener that cannot open sidecar env by reference leaves direct env
	// to this node's identity, which it lacks.
	plain := newTestManager(&fakeRunner{}, &fakeVMM{})
	plain.SetRuntimeSecretOpener(&fakeOpener{values: map[string]string{"DB_URL": "x"}})
	if err := plain.prepareSidecarEnvFiles(context.Background(), newReq()); !errors.Is(err, ErrNoHostKey) {
		t.Fatalf("no sidecar opener, no identity = %v, want ErrNoHostKey", err)
	}
}

type fakeBuildOpener struct {
	fakeOpener
	builds []string
}

func (f *fakeBuildOpener) OpenBuildSecrets(ctx context.Context, buildID string, entries []SealedEnvEntry) (map[string]string, error) {
	f.builds = append(f.builds, buildID)
	return f.fakeOpener.OpenAppSecrets(ctx, "", entries)
}

// A builder VM's secrets open by the build it runs, never by an app id.
func TestRuntimeOpenerOpensBuildSecretsByBuild(t *testing.T) {
	entries := []SealedEnvEntry{{Key: "NPM_TOKEN", Ciphertext: []byte("c1")}}
	builder := func(buildID string) WakeRequest {
		return WakeRequest{ExportDir: "/export", BuildID: buildID, SealedEnvEntries: entries}
	}
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	opener := &fakeBuildOpener{fakeOpener: fakeOpener{values: map[string]string{"NPM_TOKEN": "npm-1"}}}
	m.SetRuntimeSecretOpener(opener)
	files, _, err := m.prepareWakeFiles(context.Background(), builder("b-1"))
	if err != nil || !strings.Contains(string(files), "npm-1") || strings.Join(opener.builds, ",") != "b-1" {
		t.Fatalf("prepareWakeFiles = %s, %v; builds %v", files, err, opener.builds)
	}
	if files, _, err := m.prepareWakeFiles(context.Background(), builder("")); err == nil || files != nil {
		t.Fatalf("a builder without a build id = %s, %v", files, err)
	}
	opener.values = nil
	if files, _, err := m.prepareWakeFiles(context.Background(), builder("b-1")); err == nil || files != nil {
		t.Fatalf("a partial answer = %s, %v", files, err)
	}
	m.SetRuntimeSecretOpener(&fakeOpener{values: map[string]string{"NPM_TOKEN": "npm-1"}})
	if files, _, err := m.prepareWakeFiles(context.Background(), builder("b-1")); err == nil || files != nil {
		t.Fatalf("an opener without build secrets = %s, %v", files, err)
	}
}

// A job's secrets open for the app they belong to.
func TestBootJobOpensSecretsForTheirApp(t *testing.T) {
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	opener := &fakeOpener{err: errors.New("stop here")}
	m.SetRuntimeSecretOpener(opener)
	_, err := m.BootJob(context.Background(), JobBootRequest{Instance: "job-1", AccountID: "acct", SecretsAppID: "app-1",
		SealedEnvEntries: []SealedEnvEntry{{Key: "DB_URL", Ciphertext: []byte("c1")}}})
	if err == nil || !strings.Contains(err.Error(), "stop here") || strings.Join(opener.calls, ",") != "app-1" {
		t.Fatalf("BootJob = %v; opener calls %v", err, opener.calls)
	}
}
