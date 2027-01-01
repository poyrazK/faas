package fcvm

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webbotauth"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

type sandboxCLITestStore struct {
	identity string
	signs    bool
	app      agentstore.SandboxCLIApp
	revoked  bool
	noLogs   bool
}

func (s *sandboxCLITestStore) SandboxCLIBinding(_ context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxCLIApp, error) {
	if s.revoked || accountID != "account" || sandboxID != "sandbox" || nodeID != "node" || instance != "instance" {
		return agentstore.SandboxCLIApp{}, agentstore.ErrNotFound
	}
	return s.app, nil
}

func (s *sandboxCLITestStore) SandboxIdentityBinding(_ context.Context, accountID, sandboxID, nodeID, instance string) (string, error) {
	if s.revoked || s.identity == "" || accountID != "account" || sandboxID != "sandbox" || nodeID != "node" || instance != "instance" {
		return "", agentstore.ErrNotFound
	}
	return s.identity, nil
}

func (s *sandboxCLITestStore) SandboxSigningAllowed(_ context.Context, accountID, sandboxID, nodeID, instance string) (bool, error) {
	return s.signs && !s.revoked && accountID == "account" && sandboxID == "sandbox" && nodeID == "node" && instance == "instance", nil
}

func (s *sandboxCLITestStore) SandboxInfo(_ context.Context, accountID, sandboxID, nodeID, instance string) (agentstore.SandboxInfo, error) {
	if s.revoked || accountID != "account" || sandboxID != "sandbox" || nodeID != "node" || instance != "instance" {
		return agentstore.SandboxInfo{}, agentstore.ErrNotFound
	}
	return agentstore.SandboxInfo{Kind: "ephemeral", Preset: "codex", RAMMB: 1024, NetworkMode: "registries", Briefing: true,
		SelfService: []string{"checkpoint"}, PrivatePorts: []int32{8000}, RefusedDomains: []string{"example.org"}}, nil
}

func (s *sandboxCLITestStore) LiveDeploymentForScope(_ context.Context, id, scope string) (state.Deployment, error) {
	if id != s.app.ID || scope != api.DefaultEnvScope {
		return state.Deployment{}, errors.New("unexpected app or environment")
	}
	return state.Deployment{ID: "live", Status: state.DeployLive, Scope: scope}, nil
}

func (s *sandboxCLITestStore) ListDeploymentsForApp(_ context.Context, id string, limit, offset int) ([]state.Deployment, error) {
	if id != s.app.ID || limit != 1 || offset != 0 {
		return nil, errors.New("unexpected deployment lookup")
	}
	return []state.Deployment{{ID: "latest", Status: state.DeployLive, Scope: "staging"}}, nil
}

func (s *sandboxCLITestStore) ListDeploymentLogs(_ context.Context, id string, before int64, limit int) ([]state.LogEntry, bool, error) {
	if id != "latest" || before != 0 || limit != 1 {
		return nil, false, errors.New("unexpected logs lookup")
	}
	if s.noLogs {
		return nil, false, nil
	}
	return []state.LogEntry{{Stream: "stdout", Line: "specific to linked app"}}, false, nil
}

func TestSandboxCLIReadsOnlyItsLiveBinding(t *testing.T) {
	m := &Manager{live: make(map[string]*Instance)}
	lease := m.beginProcessAttempt(Lease{Instance: "instance", AccountID: "account", Slot: 1, sandboxCLI: newSandboxCLIIdentity("sandbox")})
	lease.sandboxCLI.requests = rate.NewLimiter(rate.Inf, 1) // more calls than one burst; the limit has its own test.
	v := &JailerVMM{}
	store := &sandboxCLITestStore{}
	if err := m.RegisterSandboxCLIReceiver(t.Context(), v, "node", store, store); err != nil {
		t.Fatal(err)
	}
	handler := v.guestVsockLeaseHandlers[sandboxproto.CLIHostPort].handle
	call := func(leased Lease, input string) sandboxproto.CLIReply {
		t.Helper()
		guest, host := net.Pipe()
		sent := make(chan error, 1)
		go func() {
			defer host.Close()
			_, err := handler(leased, host)
			sent <- err
		}()
		defer guest.Close()
		if _, err := io.WriteString(guest, input+"\n"); err != nil {
			t.Fatal(err)
		}
		var reply sandboxproto.CLIReply
		if err := json.NewDecoder(guest).Decode(&reply); err != nil {
			if <-sent == nil || !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			return sandboxproto.CLIReply{Error: "protocol"}
		}
		if err := <-sent; err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if got := call(lease, `{"command":"whoami"}`); got.SandboxID != "sandbox" || got.App != nil || got.Error != "" {
		t.Fatalf("unlinked identity: %+v", got)
	}
	m.live[lease.Instance] = &Instance{Lease: lease, SandboxID: "sandbox"}
	if got := call(lease, `{"command":"status"}`); got.Error == "" {
		t.Fatalf("unlinked session read status: %+v", got)
	}
	if got := call(lease, `{"command":"info"}`); got.Error != "" || got.Session == nil || got.Session.RAMMB != 1024 || !got.Session.Briefing ||
		got.Session.Network != "registries" || len(got.Session.SelfService) != 1 || len(got.Session.PrivatePorts) != 1 || len(got.Session.RefusedHosts) != 1 {
		t.Fatalf("info: %+v", got)
	}
	store.app = agentstore.SandboxCLIApp{ID: "app-id", Slug: "app", Status: "active"}
	if got := call(lease, `{"command":"status"}`); got.App == nil || got.App.Environment != api.DefaultEnvScope ||
		got.App.LiveDeployment == nil || got.App.LiveDeployment.ID != "live" || got.App.LiveDeployment.Environment != api.DefaultEnvScope {
		t.Fatalf("status: %+v", got)
	}
	if got := call(lease, `{"command":"deployments","limit":1}`); len(got.Recent) != 1 || got.Recent[0].ID != "latest" {
		t.Fatalf("deployments: %+v", got)
	}
	if got := call(lease, `{"command":"logs","limit":1}`); len(got.Logs) != 1 || got.Logs[0].Line != "specific to linked app" ||
		got.LogDeployment == nil || got.LogDeployment.ID != "latest" || got.LogDeployment.Environment != "staging" {
		t.Fatalf("logs: %+v", got)
	}
	store.noLogs = true
	if got := call(lease, `{"command":"logs","limit":1}`); len(got.Logs) != 0 || got.LogDeployment == nil ||
		got.LogDeployment.ID != "latest" || got.LogDeployment.Environment != "staging" {
		t.Fatalf("empty logs: %+v", got)
	}
	for _, bad := range []string{
		`{"command":"status","app_id":"other"}`,
		`{"command":"logs","deployment_id":"other","limit":1}`,
		`{"command":"deploy"}`,
		`{"command":"logs","limit":101}`,
	} {
		if got := call(lease, bad); got.Error != "protocol" {
			t.Fatalf("accepted %s: %+v", bad, got)
		}
	}
	// ADR-20261223213000: only a session with an identity mints, for that
	// identity, and only on a node that holds the signing key.
	mint := `{"command":"identity-token","audience":"sts.amazonaws.com"}`
	if got := call(lease, mint); got.IdentityToken != nil || !strings.Contains(got.Error, "no identity") {
		t.Fatalf("a session without an identity minted: %+v", got)
	}
	store.identity = "ci-runner"
	if got := call(lease, mint); got.IdentityToken != nil || !strings.Contains(got.Error, "not configured") {
		t.Fatalf("a node without a key minted: %+v", got)
	}
	m.UseSandboxIdentitySigner(sandboxIdentitySignerFunc(func(account, sandbox, identity, audience string) (workloadidentity.Token, error) {
		if audience == "gregale:queues" {
			return workloadidentity.Token{}, errors.New("reserved")
		}
		return workloadidentity.Token{AccessToken: account + "/" + sandbox + "/" + identity + "/" + audience, ExpiresIn: 300}, nil
	}))
	if got := call(lease, mint); got.Error != "" || got.IdentityToken == nil || got.IdentityToken.ExpiresIn != 300 ||
		got.IdentityToken.AccessToken != "account/sandbox/ci-runner/sts.amazonaws.com" {
		t.Fatalf("mint: %+v", got)
	}
	if got := call(lease, `{"command":"identity-token","audience":"gregale:queues"}`); got.IdentityToken != nil || got.Error == "" {
		t.Fatalf("minted a reserved audience: %+v", got)
	}
	for _, bad := range []string{
		`{"command":"identity-token"}`,
		`{"command":"identity-token","audience":"a b"}`,
		`{"command":"identity-token","audience":"a","identity":"admin"}`,
		`{"command":"identity-token","audience":"` + strings.Repeat("a", 513) + `"}`,
		`{"command":"whoami","audience":"a"}`,
	} {
		if got := call(lease, bad); got.Error != "protocol" {
			t.Fatalf("accepted %s: %+v", bad, got)
		}
	}
	if got := call(lease, `{"command":"identity-token","audience":"`+strings.Repeat("a", sandboxproto.CLIMaxAudienceBytes)+`"}`); got.IdentityToken == nil {
		t.Fatalf("the longest audience: %+v", got)
	}
	// adr: 20261226130000
	sign := `{"command":"sign-request","authority":"shop.example.com"}`
	if got := call(lease, sign); got.SignedRequest != nil || !strings.Contains(got.Error, "signed_requests") {
		t.Fatalf("signed for a session that did not ask: %+v", got)
	}
	store.signs = true
	if got := call(lease, sign); got.SignedRequest != nil || !strings.Contains(got.Error, "not configured") {
		t.Fatalf("signed without a key: %+v", got)
	}
	signer, err := webbotauth.New(ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)), "https://api.example.com")
	if err != nil {
		t.Fatal(err)
	}
	m.UseSandboxRequestSigner(signer)
	if got := call(lease, sign); got.Error != "" || got.SignedRequest == nil || got.SignedRequest.Agent != `"https://api.example.com"` ||
		!strings.HasPrefix(got.SignedRequest.Input, "sig1=") || got.SignedRequest.ExpiresIn != 120 {
		t.Fatalf("sign: %+v", got)
	}
	if got := call(lease, `{"command":"sign-request","authority":"localhost"}`); got.SignedRequest != nil || got.Error == "" {
		t.Fatalf("signed for a host that is not public: %+v", got)
	}
	for _, bad := range []string{`{"command":"sign-request"}`, `{"command":"sign-request","authority":"a.com","limit":1}`,
		`{"command":"sign-request","authority":"` + strings.Repeat("a", 261) + `"}`, `{"command":"whoami","authority":"a.com"}`} {
		if got := call(lease, bad); got.Error != "protocol" {
			t.Fatalf("accepted %s: %+v", bad, got)
		}
	}
	stale := lease
	stale.processGeneration--
	if got := call(stale, sign); got.SignedRequest != nil {
		t.Fatalf("signed for an old Firecracker process: %+v", got)
	}
	if got := call(stale, mint); got.IdentityToken != nil {
		t.Fatalf("minted for an old Firecracker process: %+v", got)
	}
	if got := call(stale, `{"command":"whoami"}`); got.Error == "" {
		t.Fatalf("accepted old Firecracker process: %+v", got)
	}
	store.revoked = true
	if got := call(lease, sign); got.SignedRequest != nil {
		t.Fatalf("signed for a revoked binding: %+v", got)
	}
	if got := call(lease, mint); got.IdentityToken != nil || got.Error == "" {
		t.Fatalf("minted for a revoked binding: %+v", got)
	}
	if got := call(lease, `{"command":"status"}`); got.Error == "" {
		t.Fatalf("accepted revoked binding: %+v", got)
	}
	if got := call(lease, `{"command":"info"}`); got.Error == "" || got.Session != nil {
		t.Fatalf("described a revoked session: %+v", got)
	}
}

type sandboxCLIBindingFunc func(context.Context) (agentstore.SandboxCLIApp, error)

func (f sandboxCLIBindingFunc) SandboxCLIBinding(ctx context.Context, _, _, _, _ string) (agentstore.SandboxCLIApp, error) {
	return f(ctx)
}

func (f sandboxCLIBindingFunc) SandboxIdentityBinding(context.Context, string, string, string, string) (string, error) {
	return "", agentstore.ErrNotFound
}

func (f sandboxCLIBindingFunc) SandboxInfo(context.Context, string, string, string, string) (agentstore.SandboxInfo, error) {
	return agentstore.SandboxInfo{}, agentstore.ErrNotFound
}

func (f sandboxCLIBindingFunc) SandboxSigningAllowed(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}

type sandboxIdentitySignerFunc func(account, sandbox, identity, audience string) (workloadidentity.Token, error)

func (f sandboxIdentitySignerFunc) MintSandbox(_ time.Time, account, sandbox, identity, audience string) (workloadidentity.Token, error) {
	return f(account, sandbox, identity, audience)
}

func TestSandboxCLIRateLimitFollowsTheSandbox(t *testing.T) {
	m := &Manager{live: make(map[string]*Instance)}
	first := m.beginProcessAttempt(Lease{Instance: "first", AccountID: "account", Slot: 1,
		sandboxCLI: &sandboxCLIIdentity{sessionID: "sandbox-first", requests: rate.NewLimiter(0, 1)}})
	second := m.beginProcessAttempt(Lease{Instance: "second", AccountID: first.AccountID, Slot: 2,
		sandboxCLI: newSandboxCLIIdentity("sandbox-second")})
	calls := 0
	binding := sandboxCLIBindingFunc(func(context.Context) (agentstore.SandboxCLIApp, error) {
		calls++
		return agentstore.SandboxCLIApp{}, nil
	})
	slots := make(chan struct{}, api.SandboxCLIDBConcurrency)
	call := func(lease Lease) sandboxproto.CLIReply {
		return m.readSandboxCLI(t.Context(), lease, "node", binding, nil, slots, sandboxproto.CLIRequest{Command: sandboxproto.CLIWhoami})
	}

	if got := call(first); got.SandboxID != "sandbox-first" {
		t.Fatalf("initial request: %+v", got)
	}
	m.live[first.Instance] = &Instance{Lease: first, SandboxID: "sandbox-first"}
	if got := call(first); got.Error != "sandbox CLI rate limit reached. Try again shortly." || calls != 1 {
		t.Fatalf("limited request: %+v, binding calls = %d", got, calls)
	}
	if got := call(second); got.SandboxID != "sandbox-second" || calls != 2 {
		t.Fatalf("another sandbox on the same account: %+v, binding calls = %d", got, calls)
	}
}

func TestSandboxCLIDBConcurrencyIsShared(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	const limit = api.SandboxCLIDBConcurrency
	slots := make(chan struct{}, limit)
	started := make(chan struct{}, limit+1)
	release := make(chan struct{})
	binding := sandboxCLIBindingFunc(func(ctx context.Context) (agentstore.SandboxCLIApp, error) {
		started <- struct{}{}
		select {
		case <-release:
			return agentstore.SandboxCLIApp{}, nil
		case <-ctx.Done():
			return agentstore.SandboxCLIApp{}, ctx.Err()
		}
	})
	m := &Manager{live: make(map[string]*Instance)}
	leases := make([]Lease, limit+1)
	for i := range leases {
		id := fmt.Sprintf("sandbox-%d", i)
		leases[i] = m.beginProcessAttempt(Lease{AccountID: "account", Instance: id, Slot: i + 1, sandboxCLI: newSandboxCLIIdentity(id)})
		m.live[id] = &Instance{Lease: leases[i], SandboxID: id}
	}
	call := func(ctx context.Context, lease Lease) sandboxproto.CLIReply {
		return m.readSandboxCLI(ctx, lease, "node", binding, nil, slots, sandboxproto.CLIRequest{Command: sandboxproto.CLIWhoami})
	}
	results := make(chan sandboxproto.CLIReply, limit)
	for _, lease := range leases[:limit] {
		go func() { results <- call(ctx, lease) }()
	}
	for range limit {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("the database budget did not admit its expected concurrency")
		}
	}

	expired, stop := context.WithCancel(ctx)
	stop()
	if got := call(expired, leases[limit]); got.Error != "sandbox CLI is busy. Try again shortly." {
		t.Fatalf("canceled request at capacity: %+v", got)
	}
	queued := make(chan sandboxproto.CLIReply, 1)
	go func() { queued <- call(ctx, leases[limit]) }()
	select {
	case got := <-queued:
		t.Fatalf("request finished before a database slot opened: %+v", got)
	case <-started:
		t.Fatal("the queued request reached the binding store at capacity")
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	for range limit {
		if got := <-results; got.SandboxID == "" {
			t.Fatalf("admitted request: %+v", got)
		}
	}
	select {
	case got := <-queued:
		if got.SandboxID != leases[limit].Instance {
			t.Fatalf("queued request after earlier work finished: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("queued request did not use a released database slot")
	}
}

func TestSandboxCLIWorkerLimitAcrossListeners(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "fc-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	v := &JailerVMM{}
	started := make(chan string, 2)
	finish := make(chan struct{})
	receiver := guestVsockStreamReceiver{
		workerSlots: make(chan struct{}, 1),
		handle: func(instance string, _ net.Conn) (string, error) {
			started <- instance
			select {
			case <-finish:
				return "", nil
			case <-ctx.Done():
				return "read", ctx.Err()
			}
		},
	}
	listen := func(instance string) *net.UnixListener {
		t.Helper()
		addr := &net.UnixAddr{Name: filepath.Join(dir, instance), Net: "unix"}
		ln, err := net.ListenUnix("unix", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go v.serveGuestVsockStreams(instance, sandboxproto.CLIHostPort, ln, receiver)
		return ln
	}
	dial := func(ln *net.UnixListener) net.Conn {
		t.Helper()
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		if deadline, ok := ctx.Deadline(); ok {
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
		}
		return conn
	}
	expectStarted := func(want string) {
		t.Helper()
		select {
		case got := <-started:
			if got != want {
				t.Fatalf("handler entered for %s, want %s", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("handler for %s did not start", want)
		}
	}

	first, second := listen("first"), listen("second")
	_ = dial(first)
	expectStarted("first")
	var buf [1]byte
	if _, err := dial(second).Read(buf[:]); !errors.Is(err, io.EOF) {
		t.Fatalf("second listener admitted a connection while the shared limit was full: %v", err)
	}
	close(finish)
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for len(receiver.workerSlots) > 0 {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal("connection did not release its worker slot")
		}
	}
	_ = dial(second)
	expectStarted("second")
}
