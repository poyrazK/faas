// gRPC dial/listen helpers for the control-plane <-> compute-plane boundary.
//
// ADR-025 ("Decoupled Control Plane and Compute Nodes", docs/adr/025)
// commits the platform to allowing the control plane (apid/gatewayd-internal/schedd/
// meterd/githubd) to run on hosts where /dev/kvm isn't available — only
// vmmd/builderd need KVM. This file is the location-transparent gRPC
// seam that issue #95 lands as its first slice: strict target parsing,
// scheme-aware dialing, and owner-aware listening so UNIX sockets remain
// the default for single-box deployments while TCP/DNS targets require
// mutual TLS.
//
// Auth model:
//   - unix:  socket-mode 0660 + group `faas` (ADR-015), transport insecure
//     OR wrapped in TLS when cfg paths are set (issue #95: empty paths +
//     cert paths => TLS-over-UNIX keeps working).
//   - tcp:   mTLS only. wire.Dial and wire.Listen both refuse a nil
//     *tls.Config on a non-unix scheme; see ADR-025 rejected-alternatives.
//   - dns:   same as tcp; mTLS only. dns:// is a dial target, not a bind
//     target, so wire.Listen rejects it outright.
//
// Construction is lazy by design: wire.Dial returns a grpc.ClientConn
// without blocking on the peer. RPC contexts continue to control the
// actual handshake and reconnect. The ctx passed here is consulted by any
// custom dialer we install for tcp scheme and by Listen's net.ListenConfig.

package wire

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// Scheme is a gRPC-target scheme understood by this package. Values match
// the URL scheme gRPC expects (or, for tcp, the canonical rewrite we emit
// into the actual gRPC.NewClient target).
type Scheme string

const (
	SchemeUnix Scheme = "unix"
	SchemeTCP  Scheme = "tcp"
	SchemeDNS  Scheme = "dns"
)

// Target is a parsed gRPC endpoint. Address semantics depend on Scheme:
//   - SchemeUnix: absolute filesystem path (e.g. /run/faas/vmmd.sock).
//   - SchemeTCP:  host:port (host may be empty for tcp://:port which means
//     "all interfaces" on Listen; on Dial it's rejected so an unambiguous
//     remote host is required).
//   - SchemeDNS:  host:port.
type Target struct {
	Scheme  Scheme
	Address string
}

func (t Target) String() string {
	return string(t.Scheme) + "://" + t.Address
}

// ParseTarget returns a Target for raw. The parser is deliberately strict
// — it only accepts the three schemes above in the form documented in
// ADR-025 and issue #95. Bare paths, relative paths, and bare host:port
// are rejected. Legacy bare absolute UNIX paths are tolerated by wire.Dial
// (which normalizes before calling ParseTarget) but NOT by this function.
func ParseTarget(raw string) (Target, error) {
	if raw == "" {
		return Target{}, fmt.Errorf("wire: empty target")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return Target{}, fmt.Errorf("wire: parse target %q: %w", raw, err)
	}
	switch u.Scheme {
	case "unix":
		if u.Opaque != "" || u.Host != "" || u.Path == "" || u.RawQuery != "" || u.Fragment != "" {
			return Target{}, fmt.Errorf("wire: %q is not a valid unix target", raw)
		}
		if !filepath.IsAbs(u.Path) {
			return Target{}, fmt.Errorf("wire: unix target path must be absolute; got %q", u.Path)
		}
		return Target{Scheme: SchemeUnix, Address: u.Path}, nil
	case "tcp":
		if u.Opaque != "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return Target{}, fmt.Errorf("wire: %q is not a valid tcp target", raw)
		}
		host, port, err := splitHostPortStrict(u.Host, raw)
		if err != nil {
			return Target{}, fmt.Errorf("wire: %q: %w", raw, err)
		}
		return Target{Scheme: SchemeTCP, Address: host + ":" + strconv.Itoa(port)}, nil
	case "dns":
		// gRPC's built-in dns resolver expects the canonical triple-slash
		// form `dns:///host:port`; Go's net/url puts the authority in
		// u.Path for that shape, while the legacy `dns://host:port` form
		// (no extra slash) lands in u.Host. Accept either so operators
		// can paste either; reject anything else.
		if u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
			return Target{}, fmt.Errorf("wire: %q is not a valid dns target", raw)
		}
		authority := u.Host
		if authority == "" {
			authority = strings.TrimPrefix(u.Path, "/")
			if authority == "" || u.Path == "" {
				return Target{}, fmt.Errorf("wire: dns target requires an authority; got %q", raw)
			}
			if strings.Contains(authority, "/") {
				return Target{}, fmt.Errorf("wire: dns target path must be a single authority; got %q", u.Path)
			}
		}
		host, port, err := splitHostPortStrict(authority, raw)
		if err != nil {
			return Target{}, fmt.Errorf("wire: %q: %w", raw, err)
		}
		if host == "" {
			return Target{}, fmt.Errorf("wire: dns target requires a hostname authority; got %q", raw)
		}
		return Target{Scheme: SchemeDNS, Address: host + ":" + strconv.Itoa(port)}, nil
	default:
		return Target{}, fmt.Errorf("wire: unsupported scheme %q in target %q (use unix|tcp|dns)", u.Scheme, raw)
	}
}

// NormalizeLegacyTarget converts the bare absolute path form produced by
// pre-#95 call sites (e.g. "/run/faas/vmmd.sock") into the unix:// URL
// form ParseTarget expects. Used by wire.Dial only; tests of ParseTarget
// itself remain strict. Empty input is rejected.
func NormalizeLegacyTarget(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("wire: empty target")
	}
	if strings.Contains(raw, "://") {
		return raw, nil
	}
	if !filepath.IsAbs(raw) {
		return "", fmt.Errorf("wire: legacy bare target must be an absolute path; got %q", raw)
	}
	return "unix://" + raw, nil
}

// Dial opens a lazy gRPC client connection. tcp/dns without TLS is refused
// (issue #95 + ADR-025 reject plain TCP outright).
//
// Legacy bare absolute UNIX paths are accepted verbatim. Production callers
// should migrate to DialContext for explicit context wiring.
func Dial(ctx context.Context, target string, tlsCfg *tls.Config) (*grpc.ClientConn, error) {
	return DialContext(ctx, target, tlsCfg)
}

// FastReconnect keeps reconnect attempts at most a second apart. gRPC's
// default backoff grows to two minutes, and calls made meanwhile fail without
// trying the peer, so an outage outlasts the peer's return by up to that long.
func FastReconnect() grpc.DialOption {
	return grpc.WithConnectParams(grpc.ConnectParams{
		Backoff:           backoff.Config{BaseDelay: 100 * time.Millisecond, Multiplier: 1.6, Jitter: 0.2, MaxDelay: time.Second},
		MinConnectTimeout: 5 * time.Second,
	})
}

// DialContext is the context-aware counterpart of Dial. It is provided as
// a separate entrypoint so packages can attach additional DialOptions
// (e.g. WithBlock, KeepaliveParams) without breaking the legacy Dial
// signature used by tests.
func DialContext(ctx context.Context, target string, tlsCfg *tls.Config, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	dialer := &net.Dialer{}
	return dialWith(ctx, target, tlsCfg, dialer.DialContext, opts...)
}

// dialWith is DialContext with the function that opens a tcp target's
// connections.
func dialWith(ctx context.Context, target string, tlsCfg *tls.Config, dialTCP dialTCPFunc, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("wire: dial cancelled: %w", err)
	}
	normalized, err := NormalizeLegacyTarget(target)
	if err != nil {
		return nil, err
	}
	t, err := ParseTarget(normalized)
	if err != nil {
		return nil, err
	}

	var creds credentials.TransportCredentials
	switch t.Scheme {
	case SchemeUnix:
		if tlsCfg != nil {
			creds = credentials.NewTLS(tlsCfg)
		} else {
			creds = insecure.NewCredentials()
		}
	case SchemeTCP, SchemeDNS:
		if tlsCfg == nil {
			return nil, fmt.Errorf("wire: mTLS required for %s target %q", t.Scheme, target)
		}
		if t.Scheme == SchemeTCP {
			// Reject port 0 at dial time — it's bind-only. ParseTarget
			// itself allows 0 because Listen needs to bind ephemeral
			// ports; the dial side has no kernel-assigned port to read.
			if _, portStr, err := net.SplitHostPort(t.Address); err == nil && portStr == "0" {
				return nil, fmt.Errorf("wire: tcp target %q has port 0; not valid for dial", target)
			}
		}
		creds = credentials.NewTLS(tlsCfg)
	}

	dialOpts := append([]grpc.DialOption{grpc.WithTransportCredentials(creds)}, opts...)
	// Issue #555 PR-3: mount the OTel stats handler so outgoing RPCs
	// propagate W3C traceparent via gRPC metadata. The handler is
	// always present — when OTel is unconfigured (PR-1 noop fallback),
	// it still installs a no-op stats handler so wiring is uniform.
	dialOpts = append(dialOpts, TraceDialOptions()...)
	// ADR-190: every unary RPC gets a deadline. Callers that set one
	// keep it; callers that forgot are bounded and counted. Appended
	// after the caller's opts so a caller-supplied chain runs first.
	dialOpts = append(dialOpts, grpc.WithChainUnaryInterceptor(DeadlineUnaryInterceptor(DefaultGRPCDeadline())))

	switch t.Scheme {
	case SchemeUnix, SchemeDNS:
		// gRPC has built-in resolvers for both schemes; pass through
		// unchanged. grpc.NewClient is lazy; ctx is consulted via opts
		// where present (e.g. WithBlock + DialContext flavour) but the
		// default lazy dial returns immediately.
		conn, err := grpc.NewClient(t.String(), dialOpts...) //nolint:forbidigo // ADR-190: wire.DialContext is the one sanctioned constructor
		if err != nil {
			return nil, fmt.Errorf("wire: dial %s: %w", t, err)
		}
		return conn, nil
	case SchemeTCP:
		// grpc-go has no built-in "tcp" resolver. Map it to passthrough
		// and install a context-aware TCP dialer.
		tcpDialer := func(dialCtx context.Context, _ string) (net.Conn, error) {
			return dialTCP(dialCtx, "tcp", t.Address)
		}
		dialOpts = append(dialOpts, grpc.WithContextDialer(tcpDialer))
		conn, err := grpc.NewClient("passthrough:///"+t.Address, dialOpts...) //nolint:forbidigo // ADR-190: wire.DialContext is the one sanctioned constructor
		if err != nil {
			return nil, fmt.Errorf("wire: dial %s: %w", t, err)
		}
		return conn, nil
	}
	return nil, fmt.Errorf("wire: internal: unhandled scheme %q", t.Scheme)
}

// Listen binds a gRPC server-side listener for the given target. See the
// package comment for the auth model. Errors before binding are returned
// without any side effect; binding failures are returned with the listener
// already closed.
//
// For tcp/dns targets, the returned net.Listener is a raw TCP
// listener (not tls.NewListener) — gRPC's server transport does the
// TLS handshake itself when constructed with ServerCreds(tlsCfg).
// This is the load-bearing piece of the handler-layer peer binding
// story (ADR-052 §Handler-layer peer binding): the server transport
// populates peer.AuthInfo with credentials.TLSInfo when it does the
// handshake itself, and pkg/wire.PeerCN then sees the peer CN. A
// tls.NewListener wrap would hide the handshake from gRPC's
// transport, leaving peer.AuthInfo=nil and breaking PeerCN.
func Listen(ctx context.Context, target string, tlsCfg *tls.Config) (net.Listener, error) {
	return ListenAs(ctx, target, tlsCfg, "")
}

// ListenAs is the owner-aware variant of Listen. When the target is a UNIX
// socket and daemonUser is non-empty, the socket file is chowned to that
// user's uid and the `faas` group gid so peers in the same group can dial
// it (ADR-015). Empty daemonUser skips the ownership step; the syscall
// will then bind the socket owned by the running process.
//
// For tcp scheme, daemonUser is currently informational only; the actual
// bind address is local. (Operator-driven privilege drop is a separate
// concern handled by systemd's User= directive, not by Go.)
func ListenAs(ctx context.Context, target string, tlsCfg *tls.Config, daemonUser string) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("wire: listen cancelled: %w", err)
	}
	t, err := ParseTarget(target)
	if err != nil {
		return nil, err
	}

	var lis net.Listener
	switch t.Scheme {
	case SchemeUnix:
		l, err := listenUnix(t.Address, daemonUser)
		if err != nil {
			return nil, fmt.Errorf("wire: listen %s: %w", t, err)
		}
		lis = l
	case SchemeTCP:
		if tlsCfg == nil {
			return nil, fmt.Errorf("wire: mTLS required for tcp listen_addr %q", target)
		}
		if l, ok, err := InheritedListener("tcp", t.Address); err != nil {
			return nil, fmt.Errorf("wire: listen %s: %w", t, err)
		} else if ok {
			lis = l
			break
		}
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", t.Address)
		if err != nil {
			return nil, fmt.Errorf("wire: listen %s: %w", t, err)
		}
		Share(l)
		lis = l
	case SchemeDNS:
		return nil, fmt.Errorf("wire: dns scheme is not a bind target")
	}

	// For tcp targets, the returned listener is raw TCP — gRPC's
	// server transport does the TLS handshake itself when constructed
	// with ServerCredsOrEmpty(tlsCfg) (see Listen's package comment). This
	// is what populates peer.AuthInfo with credentials.TLSInfo so
	// pkg/wire.PeerCN can read the CN at the handler layer. A
	// tls.NewListener wrap would hide the handshake from gRPC's
	// transport and break the handler-layer peer binding (ADR-052).
	//
	// Unix sockets skip the TLS wrap: the daemon that dials the
	// socket is in the `faas` group (ADR-015), DAC is the auth, and
	// tlsCfg==nil is the only accepted state.
	return lis, nil
}

// ServerCredsOrEmpty returns the []grpc.ServerOption that pairs with
// the *tls.Config passed to Listen (or ListenAs). gRPC's server
// transport only populates peer.AuthInfo with credentials.TLSInfo
// when it has been told — via grpc.Creds — that the listener is
// TLS-wrapped. The tls.NewListener in Listen handles the wire-level
// handshake, but without this option the server-side peer.Peer
// carries AuthInfo=nil and pkg/wire.PeerCN fails every handler-layer
// CN lookup.
//
// The wrapper exists so callers can splat the result directly into
// grpc.NewServer without nil-checks:
//
//	lis, _ := wire.Listen(ctx, target, tlsCfg)
//	srv := grpc.NewServer(wire.ServerCredsOrEmpty(tlsCfg)...)
//	srv.Serve(lis)
//
// tlsCfg==nil returns nil (a typed-nil []grpc.ServerOption); grpc.NewServer
// is happy with `...` of a nil slice and the empty-result branch keeps
// the single-box unix-socket path working. Production multi-box
// callers always pass a real *tls.Config.
//
// Why only the slice form: a singular `ServerCreds(tlsCfg)
// grpc.ServerOption` helper would need to return a typed-nil
// grpc.ServerOption when tlsCfg is nil, and `grpc.NewServer(typedNil)`
// panics in grpc-go v1.82+ (the typed-nil is not the same as a
// missing variadic argument). The slice form sidesteps the footgun
// entirely because `grpc.NewServer(opts...)` is variadic — the caller
// never has to handle a singular option's nil-ness themselves.
func ServerCredsOrEmpty(tlsCfg *tls.Config) []grpc.ServerOption {
	if tlsCfg == nil {
		return nil
	}
	return []grpc.ServerOption{grpc.Creds(credentials.NewTLS(tlsCfg))}
}

// listenUnix binds a UNIX socket at path with the documented DAC model.
// If daemonUser is empty, the existing ListenOrRecreateByName path is
// used so legacy callers (tests, daemons that don't chown) still bind.
func listenUnix(path, daemonUser string) (net.Listener, error) {
	if daemonUser != "" {
		if _, err := user.Lookup(daemonUser); err != nil {
			daemonUser = ""
		}
	}
	if daemonUser == "" {
		return ListenOrRecreateByName(path, currentUserOrRoot())
	}
	return ListenOrRecreateByName(path, daemonUser)
}

func currentUserOrRoot() string {
	if u, err := currentUserLookup(); err == nil && u.Username != "" {
		return u.Username
	}
	return "root"
}

// SetCurrentUser replaces the function used to look up the current OS user
// when ListenAs binds a UNIX socket without an explicit daemon user. Tests
// call it to return a stable fake user; production never calls it.
//
// The function is package-private and replaces a closure captured at
// package init time; the captured default is os/user.Current.
var currentUserLookup = user.Current

// SetCurrentUser swaps the lookup used by ListenAs's "no daemonUser"
// fallback. Tests pass a fake user so the bind does not depend on a
// real /etc/passwd entry named after the test binary.
func SetCurrentUser(fn func() (*user.User, error)) { currentUserLookup = fn }

// --- TLS configuration ----------------------------------------------------

// LoadServerTLSConfig loads the server's mutual-TLS configuration. A nil
// result with a nil error is the documented signal that all three paths
// were empty (no TLS, single-box mode continues to work). A partial cluster
// (e.g. cert+key present, ca missing) is rejected — silent fallbacks
// would let an admin misconfigure the server as plaintext-with-no-CA.
//
// fieldPrefix is prepended to the missing-field names in the error
// message so callers with role-distinguished clusters (e.g. schedd's
// `tls_*` server fields vs `vmmd_tls_*` client fields) get a TOML key
// the operator can immediately act on. Empty prefix produces the
// generic `tls_*_path` labels.
func LoadServerTLSConfig(certPath, keyPath, caPath string) (*tls.Config, error) {
	return loadServerTLSConfig(certPath, keyPath, caPath, "")
}

// LoadServerTLSConfigWithPrefix is the variant of LoadServerTLSConfig
// that names missing fields with the given prefix (e.g. "vmmd_tls_").
func LoadServerTLSConfigWithPrefix(prefix, certPath, keyPath, caPath string) (*tls.Config, error) {
	return loadServerTLSConfig(certPath, keyPath, caPath, prefix)
}

// LoadServerTLSConfigWithPrefixAndVerifier combines the role-distinguished
// error naming of LoadServerTLSConfigWithPrefix with the handshake-layer
// NodeVerifier hook of LoadServerTLSConfigWithVerifier (ADR-056).
func LoadServerTLSConfigWithPrefixAndVerifier(prefix, certPath, keyPath, caPath string, v NodeVerifier) (*tls.Config, error) {
	cfg, err := loadServerTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadServerTLSConfigWithVerifier is the LoadServerTLSConfig variant
// that installs a VerifyPeerCertificate hook augmenting stdlib trust
// (chain / RFC 6125 SAN / EKU) with the supplied NodeVerifier
// (ADR-056). The hook runs AFTER stdlib trust succeeds —
// InsecureSkipVerify stays false, so CodeQL #58 doesn't fire.
//
// v==nil degrades to the existing LoadServerTLSConfig (no hook
// installed): single-box dev paths and pre-slice-3 schedd keep
// their current behaviour. A nil/empty all-paths input returns the
// LoadServerTLSConfig nil contract — the production caller (cmd/schedd)
// already handles "no TLS at all" as a legitimate single-box state.
//
// This is the TEST-HELPER / unprefixed shape — production daemons
// with role-distinguished clusters (schedd's `tls_*` vs vmmd's
// `vmmd_tls_*`) call LoadServerTLSConfigWithPrefixAndVerifier so the
// missing-field error names an operator-actionable TOML key. The
// unprefixed variant is kept for symmetry with LoadServerTLSConfig and
// for tests that don't model a role prefix.
func LoadServerTLSConfigWithVerifier(certPath, keyPath, caPath string, v NodeVerifier) (*tls.Config, error) {
	cfg, err := loadServerTLSConfig(certPath, keyPath, caPath, "")
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	return cfg, nil
}

func loadServerTLSConfig(certPath, keyPath, caPath, prefix string) (*tls.Config, error) {
	if certPath == "" && keyPath == "" && caPath == "" {
		return nil, nil
	}
	missing := emptyFields(prefix, certPath, keyPath, caPath)
	if len(missing) > 0 {
		return nil, fmt.Errorf("wire: server TLS config incomplete; missing %s", strings.Join(missing, ","))
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("wire: load server keypair: %w", err)
	}

	caPool, err := loadCAPool(caPath)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    caPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"h2"},
	}, nil
}

// LoadClientTLSConfig loads the client's mTLS configuration. Same
// all-or-none behaviour as LoadServerTLSConfig; a nil result with a nil
// error means the caller should fall back to insecure (single-box unix
// targets). fieldPrefix semantics match LoadServerTLSConfig.
func LoadClientTLSConfig(certPath, keyPath, caPath string) (*tls.Config, error) {
	return loadClientTLSConfig(certPath, keyPath, caPath, "")
}

// LoadClientTLSConfigWithPrefix is the role-distinguished variant.
func LoadClientTLSConfigWithPrefix(prefix, certPath, keyPath, caPath string) (*tls.Config, error) {
	return loadClientTLSConfig(certPath, keyPath, caPath, prefix)
}

// LoadClientTLSConfigWithPrefixAndVerifier combines the
// role-distinguished error naming of LoadClientTLSConfigWithPrefix
// with the handshake-layer NodeVerifier hook of
// LoadClientTLSConfigWithVerifier (ADR-056).
func LoadClientTLSConfigWithPrefixAndVerifier(prefix, certPath, keyPath, caPath string, v NodeVerifier) (*tls.Config, error) {
	cfg, err := loadClientTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadClientTLSConfigWithVerifier is the client-side mirror of
// LoadServerTLSConfigWithVerifier (ADR-056). Same contract: the
// stdlib chain/SAN/EKU check runs first; the verifier's
// VerifyPeerCertificate hook augments it AFTER stdlib trust succeeds.
// InsecureSkipVerify stays false (CodeQL #58 invariant).
//
// v==nil degrades to the existing LoadClientTLSConfig (no hook
// installed): single-box clients continue to work. All-paths-empty
// input returns LoadClientTLSConfig's nil contract — the production
// caller decides whether to fall back to insecure (unix sockets).
//
// This is the TEST-HELPER / unprefixed shape — production daemons
// call LoadClientTLSConfigWithPrefixAndVerifier so the
// missing-field error names an operator-actionable TOML key.
func LoadClientTLSConfigWithVerifier(certPath, keyPath, caPath string, v NodeVerifier) (*tls.Config, error) {
	cfg, err := loadClientTLSConfig(certPath, keyPath, caPath, "")
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	return cfg, nil
}

// ReloadFunc is the closure-shaped "rebuild me" contract for the
// SIGHUP-driven TLS rotation slice (ADR-052 §5 / PR-E). A daemon
// hands WatchTLSReload a ReloadFunc that re-reads its cert material
// from disk and returns a freshly-built *tls.Config on each call.
//
// The contract:
//   - The closure MUST be safe for concurrent invocation (gRPC's
//     tlsCreds may invoke the stdlib callback that ends up calling
//     this concurrently with a SIGHUP-driven reload).
//   - The closure MUST return a fresh *tls.Config every call. Do
//     not return the cached one — stdlib reads the certificate
//     material off the returned config at handshake time, so a
//     cached config carries the cert that was current when the
//     closure was first built.
//   - On error (file missing, malformed, mode drift), the closure
//     returns (nil, err). WatchTLSReload keeps the prior config
//     live; the daemon does NOT refuse to keep running.
//
// A nil ReloadFunc degrades to the no-callback contract: the
// returned *tls.Config is built once and never re-read.
type ReloadFunc func() (*tls.Config, error)

// LoadServerTLSConfigWithReload is the SIGHUP-reload-aware variant
// of LoadServerTLSConfig (ADR-052 §5). It installs
// tls.Config.GetConfigForClient so gRPC's tlsCreds hands the
// caller a fresh *tls.Config on every server-side handshake. The
// reload closure is consulted per-handshake by stdlib (and therefore
// by gRPC's tlsCreds which wraps stdlib).
//
// (The stdlib field is named GetConfigForClient — confusingly,
// that's the callback a SERVER registers to return its
// per-handshake config. There is no GetConfigForServer.)
//
// reload==nil degrades to LoadServerTLSConfig (no callback
// installed) — single-box dev paths and pre-PR-E wiring keep
// working unchanged. All-paths-empty input still returns the
// (nil, nil) contract so callers can branch on "no TLS configured".
//
// Use this when the daemon reads its leaf + CA from disk on a
// known path and an operator-driven `kill -HUP $(pidof ...)`
// should pick up rotated material without a restart.
func LoadServerTLSConfigWithReload(prefix, certPath, keyPath, caPath string, reload ReloadFunc) (*tls.Config, error) {
	cfg, err := loadServerTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	setServerReloadCallback(cfg, reload)
	return cfg, nil
}

// LoadServerTLSConfigWithPrefixAndVerifierAndReload combines the
// role-distinguished error naming of LoadServerTLSConfigWithPrefix,
// the handshake-layer NodeVerifier hook of LoadServerTLSConfigWithVerifier
// (ADR-056), and the SIGHUP-driven reload callback of
// LoadServerTLSConfigWithReload (ADR-052 §5 / PR-E). All three are
// composed on the single returned config: stdlib chain/SAN/EKU runs
// first, then the verifier hook, then the per-handshake reload callback.
//
// Both v and reload may be nil — the contract matches the existing
// factories (nil verifier → no hook; nil reload → no callback). The
// (nil, nil) return for all-paths-empty input is preserved.
func LoadServerTLSConfigWithPrefixAndVerifierAndReload(prefix, certPath, keyPath, caPath string, v NodeVerifier, reload ReloadFunc) (*tls.Config, error) {
	cfg, err := loadServerTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	setServerReloadCallback(cfg, reload)
	return cfg, nil
}

// LoadClientTLSConfigWithReload is the client-side mirror of
// LoadServerTLSConfigWithReload. It installs
// tls.Config.GetClientCertificate so stdlib returns a fresh leaf
// on every TLS handshake where the server requests client auth.
// The trust root (RootCAs pool) is set at config-build time and
// NOT re-read on every handshake — stdlib does not expose a
// "full per-handshake client config" callback (the closest,
// tls.Config.GetConfigForClient, is the SERVER callback). A CA
// rotation therefore requires a daemon restart; this matches the
// ADR-052 §Risks "CA rotation pain" contract.
//
// reload==nil degrades to LoadClientTLSConfig (no callback).
// All-paths-empty input still returns (nil, nil).
func LoadClientTLSConfigWithReload(prefix, certPath, keyPath, caPath string, reload ReloadFunc) (*tls.Config, error) {
	cfg, err := loadClientTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	setClientReloadCallback(cfg, reload)
	return cfg, nil
}

// LoadClientTLSConfigWithPrefixAndVerifierAndReload is the
// client-side mirror of
// LoadServerTLSConfigWithPrefixAndVerifierAndReload. Composes
// prefix-distinguished error naming + ADR-056 verifier hook +
// ADR-052 §5 reload callback. Both v and reload may be nil.
func LoadClientTLSConfigWithPrefixAndVerifierAndReload(prefix, certPath, keyPath, caPath string, v NodeVerifier, reload ReloadFunc) (*tls.Config, error) {
	cfg, err := loadClientTLSConfig(certPath, keyPath, caPath, prefix)
	if err != nil {
		return nil, err
	}
	if err := setVerifyHook(cfg, v); err != nil {
		return nil, err
	}
	setClientReloadCallback(cfg, reload)
	return cfg, nil
}

// setServerReloadCallback installs ONLY the server-side per-handshake
// reload hook: tls.Config.GetConfigForClient. The client-side hook
// (GetClientCertificate) is intentionally left untouched — stdlib
// never consults it for a server config, so leaving the field nil
// pins the role and removes a dead-code path that the previous
// single-helper version installed for both factories.
//
// A nil cfg or nil reload is a no-op: no callback installed, the
// returned config behaves like the original factory output. Matches
// the nil-tolerance pattern set by setVerifyHook.
//
// Helper-private so the only canonical installation point is the
// Load*ServerTLSConfigWithReload factory family — a side-channel
// SetReload(cfg, reload) helper would let callers splice the
// callback onto a *tls.Config built elsewhere and bypass the factory
// verification (mode checks, prefix error naming).
func setServerReloadCallback(cfg *tls.Config, reload ReloadFunc) {
	if cfg == nil || reload == nil {
		return
	}
	// Server callback: stdlib calls this on every server-side
	// handshake after parsing the ClientHello. Returning the
	// closure's freshly-loaded *tls.Config hands the caller the
	// rotated leaf + ClientCAs pool on every handshake.
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return reload()
	}
}

// setClientReloadCallback installs ONLY the client-side per-handshake
// reload hook: tls.Config.GetClientCertificate. The server-side hook
// (GetConfigForClient) is intentionally left untouched — stdlib
// never consults it for a client config, so leaving the field nil
// pins the role and removes a dead-code path that the previous
// single-helper version installed for both factories.
//
// A nil cfg or nil reload is a no-op: no callback installed, the
// returned config behaves like the original factory output. Matches
// the nil-tolerance pattern set by setVerifyHook.
//
// Helper-private so the only canonical installation point is the
// Load*ClientTLSConfigWithReload factory family. Mirrors
// setServerReloadCallback's role-distinguished split (PR review
// finding on pkg/wire/grpc.go setReloadCallbacks — installing the
// wrong-role callback is dead code on each branch).
func setClientReloadCallback(cfg *tls.Config, reload ReloadFunc) {
	if cfg == nil || reload == nil {
		return
	}
	// Client callback: stdlib calls this on every client-side
	// handshake where the server requests a certificate. Only
	// the leaf rotates per-handshake; RootCAs stays fixed.
	// The returned *tls.Config is rebuilt on every call so a
	// future stdlib change that exposes the full client config
	// picks up the rotation automatically.
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		reloaded, err := reload()
		if err != nil {
			return nil, err
		}
		if len(reloaded.Certificates) == 0 {
			return nil, errors.New("wire: reload returned *tls.Config with no Certificates")
		}
		return &reloaded.Certificates[0], nil
	}
}

// setVerifyHook installs the hook returned by VerifyCNClosure on cfg
// when (and only when) the closure is non-nil. A nil cfg keeps the
// Load*TLSConfig nil contract (no TLS, no hook); a nil v degrades to
// the existing Load*TLSConfig behaviour (no hook installed). The
// helper is package-private so the only canonical installation point
// is the *WithVerifier factory family — a side-channel
// SetVerifier(cfg, v) helper would let callers splice the hook onto
// a *tls.Config built elsewhere and bypass the production wiring.
func setVerifyHook(cfg *tls.Config, v NodeVerifier) error {
	if cfg == nil {
		return nil
	}
	if hook := VerifyCNClosure(v); hook != nil {
		cfg.VerifyPeerCertificate = hook
	}
	return nil
}

func loadClientTLSConfig(certPath, keyPath, caPath, prefix string) (*tls.Config, error) {
	if certPath == "" && keyPath == "" && caPath == "" {
		return nil, nil
	}
	missing := emptyFields(prefix, certPath, keyPath, caPath)
	if len(missing) > 0 {
		return nil, fmt.Errorf("wire: client TLS config incomplete; missing %s", strings.Join(missing, ","))
	}

	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return nil, fmt.Errorf("wire: load client keypair: %w", err)
	}

	caPool, err := loadCAPool(caPath)
	if err != nil {
		return nil, err
	}

	// Default stdlib verifier. crypto/tls runs chain trust against
	// RootCAs, SAN matching per RFC 6125, and EKU enforcement in
	// verifyServerCertificate (handshake_client.go, handshake_client_
	// tls13.go) — all in one pass, during the handshake itself. We
	// rely on grpc-go's tlsCreds.ClientHandshake to populate
	// ServerName from the dial :authority before tls.Client is
	// called (internal/credentials clones our config so the caller's
	// copy is never mutated). The first iteration of this loader
	// suppressed the hostname check via InsecureSkipVerify=true and
	// re-ran chain validation in a custom VerifyPeerCertificate
	// hook — that approach was strictly weaker than letting stdlib
	// do the full check, and CodeQL alert #58 flagged the literal
	// "= true" regardless of the rationale in source comments.
	// Production distributed deployments must issue per-daemon SANs
	// (schedd.faas, vmmd.faas, …) — see ADR-025 §Rejected
	// alternatives for the amendment that closes this gap.
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      caPool,
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{"h2"},
	}, nil
}

// loadCAPool reads a PEM file and parses it into a fresh x509.CertPool.
// AppendCertsFromPEM returning false is treated as an error because the
// CA file is supposed to contain at least one certificate and silent
// fall-back would leave us with an untrusted pool.
func loadCAPool(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("wire: read CA %q: %w", path, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("wire: CA file %q contained no PEM-encoded certificates", path)
	}
	return pool, nil
}

func emptyFields(prefix string, paths ...string) []string {
	var missing []string
	for i, p := range paths {
		if p == "" {
			missing = append(missing, tlsFieldName(prefix, i))
		}
	}
	return missing
}

func tlsFieldName(prefix string, i int) string {
	switch i {
	case 0:
		return prefix + "tls_cert_path"
	case 1:
		return prefix + "tls_key_path"
	case 2:
		return prefix + "tls_ca_path"
	}
	return prefix + "tls_field"
}

// splitHostPortStrict parses an authority of the form host:port. Port 0 is
// permitted (kernel-assigned on bind; meaningless for connect, enforced by
// callers). Other invalid values — non-numeric, out-of-range, missing
// port — surface as parse errors that mention the raw target.
func splitHostPortStrict(hostport, raw string) (string, int, error) {
	if hostport == "" {
		return "", 0, fmt.Errorf("missing authority in %q", raw)
	}
	host, portStr, err := net.SplitHostPort(hostport)
	if err != nil {
		return "", 0, fmt.Errorf("authority must be host:port; got %q in %q: %w", hostport, raw, err)
	}
	if portStr == "" {
		return "", 0, fmt.Errorf("port required; got %q", hostport)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, fmt.Errorf("port %q: %w", portStr, err)
	}
	if port < 0 || port > 65535 {
		return "", 0, fmt.Errorf("port %d out of range in %q", port, raw)
	}
	return host, port, nil
}

// currentUserLookup is replaced in tests via SetCurrentUser to skip
// /etc/passwd lookups. Production callers always use the default
// os/user.Current binding.
