//go:build metal

// adr: 20261223213000 — a real guest mints OIDC tokens for the identity its
// session was created with, as an unprivileged user and with no network or
// credentials of its own. The host decides whose token it is from the VM the
// request came from, so two sessions never get each other's identity, and a
// session that was paused and restored keeps its own.
package fcvm

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

type metalIdentitySession struct{ account, sandbox, instance, identity string }

// metalIdentityStore holds the placed sessions; dropping one is what closing
// it or switching identities off does to the real lookup.
type metalIdentityStore struct {
	mu       sync.Mutex
	sessions []metalIdentitySession
}

func (s *metalIdentityStore) set(sessions ...metalIdentitySession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions = sessions
}

func (s *metalIdentityStore) SandboxIdentityBinding(_ context.Context, account, sandbox, node, instance string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, one := range s.sessions {
		if node == "node" && one.account == account && one.sandbox == sandbox && one.instance == instance && one.identity != "" {
			return one.identity, nil
		}
	}
	return "", agentstore.ErrNotFound
}

func (s *metalIdentityStore) SandboxCLIBinding(context.Context, string, string, string, string) (agentstore.SandboxCLIApp, error) {
	return agentstore.SandboxCLIApp{}, nil
}

func (s *metalIdentityStore) SandboxInfo(context.Context, string, string, string, string) (agentstore.SandboxInfo, error) {
	return agentstore.SandboxInfo{}, agentstore.ErrNotFound
}

func (s *metalIdentityStore) SandboxSigningAllowed(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

func TestMetalSandboxIdentity(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "snap"), 0o2770); err != nil {
		t.Fatal(err)
	}
	shared, err := storage.NewLocalStorageBackend(root)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	clean := []byte(`{"image":"metal-sandbox-identity","findings":{"CRITICAL":0}}`)
	if err := shared.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader(clean)); err != nil {
		t.Fatal(err)
	}
	cache, err := storage.NewLocalCacheBackend(shared, filepath.Join(t.TempDir(), "cache"), 0)
	if err != nil {
		t.Fatal(err)
	}
	vmm := newMetalVMM(t, 120*time.Second).WithStorage(cache)
	m := NewManager(wire.ExecRunner{}, vmm, Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)
	m.WithStorage(cache)

	runner := metalIdentitySession{uuid.NewString(), uuid.NewString(), "sbx-ident-1", "ci-runner"}
	deployer := metalIdentitySession{uuid.NewString(), uuid.NewString(), "sbx-ident-2", "deployer"}
	plain := metalIdentitySession{runner.account, uuid.NewString(), "sbx-ident-3", ""}
	store := &metalIdentityStore{}
	store.set(runner, deployer, plain)
	if err := m.RegisterSandboxCLIReceiver(t.Context(), vmm, "node", store, &sandboxCLITestStore{}); err != nil {
		t.Fatal(err)
	}
	request := func(s metalIdentitySession, layer string) SandboxWakeRequest {
		return SandboxWakeRequest{Instance: s.instance, SandboxID: s.sandbox, AccountID: s.account, Plan: api.PlanPro,
			BaseKey: base, LayerKey: layer, VcpuCount: 1, MemSizeMiB: 512, CPUMillicores: 1000,
			Network: api.SandboxNetworkNone, ReadyTimeout: 15 * time.Second}
	}
	wake := func(req SandboxWakeRequest) *Instance {
		t.Helper()
		inst, err := m.WakeSandbox(ctx, req)
		if err != nil {
			t.Fatalf("wake %s: %v", req.Instance, err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), req.Instance) })
		if !inst.Lease.Networkless {
			t.Fatalf("%s has network access", req.Instance)
		}
		return inst
	}
	// run keeps under the per-session request limit, which has its own test.
	run := func(s metalIdentitySession, command string) (string, int) {
		t.Helper()
		time.Sleep(time.Second / api.SandboxCLIRequestsPerSecond)
		return userExec(t, m, s.instance, s.sandbox, command)
	}
	refused := func(s metalIdentitySession, command, want string, code int) {
		t.Helper()
		// Nothing on stdout, so a failed redirect leaves no token-like file.
		out, got := run(s, command+` >/tmp/refused; rc=$?; test -s /tmp/refused && echo STDOUT; exit $rc`)
		if got != code || !strings.Contains(out, want) || strings.Contains(out, "STDOUT") {
			t.Fatalf("%s: exit %d with %q, want %d with %q on stderr only", command, got, out, code, want)
		}
	}
	const mint = "gregale identity-token --audience sts.amazonaws.com"

	layer := sandboxRootLayer(t)
	wake(request(runner, layer))
	refused(runner, mint, "not configured on this node", 1)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := workloadidentity.NewSigner(key, workloadidentity.DefaultIssuer, "kid-1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	m.UseSandboxIdentitySigner(signer)
	// verify checks a token the way a cloud does: the public key set by kid,
	// then issuer, audience, subject and lifetime.
	verify := func(raw string, s metalIdentitySession, audience string) string {
		t.Helper()
		token, err := jwt.ParseSigned(raw, []jose.SignatureAlgorithm{jose.RS256})
		if err != nil {
			t.Fatalf("not a JWT: %v (%d bytes)", err, len(raw))
		}
		var c workloadidentity.SandboxClaims
		if err := token.Claims(signer.JWKS(), &c); err != nil {
			t.Fatalf("signature: %v", err)
		}
		if err := c.Validate(jwt.Expected{Issuer: workloadidentity.DefaultIssuer, Subject: "account:" + s.account + ":sandbox:" + s.identity,
			AnyAudience: jwt.Audience{audience}, Time: time.Now()}); err != nil {
			t.Fatalf("claims %+v: %v", c, err)
		}
		if c.AccountID != s.account || c.SandboxID != s.sandbox || c.Identity != s.identity || c.ID == "" ||
			c.Expiry.Time().Sub(c.IssuedAt.Time()) > 5*time.Minute {
			t.Fatalf("claims %+v for %+v", c, s)
		}
		return c.ID
	}
	// token mints as uid 1000 into a file, as a cloud SDK's token file is made.
	token := func(s metalIdentitySession, audience string) string {
		t.Helper()
		out, code := run(s, `test "$(id -u)" = 1000 && test -z "${GREGALE_TOKEN:-}" && gregale identity-token --audience '`+audience+`' >/tmp/token && cat /tmp/token`)
		if code != 0 || strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
			t.Fatalf("mint exited %d with %d bytes in %d lines: %.200q", code, len(out), strings.Count(out, "\n"), out)
		}
		return strings.TrimSuffix(out, "\n")
	}

	one := verify(token(runner, "sts.amazonaws.com"), runner, "sts.amazonaws.com")
	if two := verify(token(runner, "sts.amazonaws.com"), runner, "sts.amazonaws.com"); one == two {
		t.Fatal("two tokens share an ID")
	}
	longest := "https://" + strings.Repeat("a", sandboxproto.CLIMaxAudienceBytes-len("https://"))
	verify(token(runner, longest), runner, longest)
	out, code := run(runner, "gregale --json identity-token --audience vault")
	var reply sandboxproto.CLIReply
	if code != 0 || json.Unmarshal([]byte(out), &reply) != nil || reply.IdentityToken == nil || reply.IdentityToken.ExpiresIn != 300 {
		t.Fatalf("JSON mint exited %d with %q", code, out)
	}
	verify(reply.IdentityToken.AccessToken, runner, "vault")

	refused(runner, "gregale identity-token --audience gregale:queues", "audience is not allowed", 1)
	refused(runner, "gregale identity-token --audience GREGALE:queues", "audience is not allowed", 1)
	refused(runner, "gregale identity-token", "give --audience", 2)
	refused(runner, "gregale identity-token --audience 'a b'", "give --audience", 2)
	refused(runner, mint+"b"+strings.Repeat("a", sandboxproto.CLIMaxAudienceBytes), "give --audience", 2)
	refused(runner, mint+" --identity deployer", "not defined", 2)

	// A template's ready command mints before the session is published, and
	// each VM gets its own session's identity only.
	ready := `{"kind":"sandbox","version":2,"ready_cmd":"` + mint + ` >/tmp/ready-token","ready_timeout_ms":15000}`
	wake(request(deployer, sandboxLayerWithManifest(t, ready)))
	out, code = run(deployer, "cat /tmp/ready-token")
	if code != 0 {
		t.Fatalf("the ready command left no token: exit %d %q", code, out)
	}
	verify(strings.TrimSuffix(out, "\n"), deployer, "sts.amazonaws.com")
	verify(token(deployer, "vault"), deployer, "vault")
	verify(token(runner, "vault"), runner, "vault")
	if err := m.Destroy(ctx, deployer.instance); err != nil {
		t.Fatal(err)
	}

	wake(request(plain, sandboxRootLayer(t)))
	refused(plain, mint, "no identity for this session", 1)
	if err := m.Destroy(ctx, plain.instance); err != nil {
		t.Fatal(err)
	}

	paused, kept, err := m.PauseSandbox(ctx, SandboxPause{Instance: runner.instance, SandboxID: runner.sandbox, AccountID: runner.account, CaptureID: uuid.NewString()})
	if err != nil || kept {
		t.Fatalf("pause: %v (vm kept %v)", err, kept)
	}
	resume := request(runner, layer)
	resume.Snapshot, resume.SessionCapture = paused.Snapshot, true
	if restored := wake(resume); restored.Method != WakeRestore {
		t.Fatalf("resumed by %s, want a restore: %q", restored.Method, restored.RestoreError)
	}
	verify(token(runner, "sts.amazonaws.com"), runner, "sts.amazonaws.com")

	// Closing the session or switching identities off stops the next token.
	store.set()
	refused(runner, mint, "no identity for this session", 1)
	if err := m.Destroy(ctx, runner.instance); err != nil {
		t.Fatal(err)
	}
}
