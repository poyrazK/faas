// Command agentproxyd is the agent egress gateway's politeness proxy
// (ADR-20261117185346 §4). It runs on the agent gateway host: nftables
// redirects agent TCP 80 and 443 arriving on wg-agent to its two listeners,
// and vmmd registers each agent VM's tunnel address on its registration
// listener, which binds only the gateway's tunnel address.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/origdst"
)

type config struct {
	tunnel             netip.Prefix
	nodePrefix         int
	addresses          []netip.Addr
	addresses6         []netip.Addr
	httpListen         string
	tlsListen          string
	httpListen6        string
	tlsListen6         string
	registrationListen string
	metricsListen      string
	blocklist          string
}

// The environment variables the IPv6 flags default from.
const (
	envAddresses6  = "AGENTPROXYD_ADDRESSES6"
	envHTTPListen6 = "AGENTPROXYD_HTTP_LISTEN6"
	envTLSListen6  = "AGENTPROXYD_TLS_LISTEN6"
)

func parseFlags(args []string) (config, error) {
	fs := flag.NewFlagSet("agentproxyd", flag.ContinueOnError)
	tunnel := fs.String("tunnel-cidr", "", "the agent tunnel network, egress.agent_gateway.tunnel_cidr")
	nodePrefix := fs.Int("node-prefix", 22, "the node slice length, egress.agent_gateway.node_prefix")
	addresses := fs.String("addresses", "", "the agent public addresses, comma-separated")
	httpListen := fs.String("http-listen", "127.0.0.1:15080", "where nftables redirects agent TCP 80")
	tlsListen := fs.String("tls-listen", "127.0.0.1:15443", "where nftables redirects agent TCP 443")
	// The IPv6 settings default from the environment: the unit sets them
	// with Environment=, which an agentproxyd from before IPv6 ignores, so a
	// runtime rolled back under a unit that turns IPv6 on runs IPv4-only
	// instead of exiting on unknown flags.
	addresses6 := fs.String("addresses6", os.Getenv(envAddresses6), "the IPv6 addresses agent traffic to IPv6 hosts leaves from, comma-separated; "+
		"empty refuses IPv6 destinations (ADR-20261213134629 amendment 2026-12-18); default $"+envAddresses6)
	httpListen6 := fs.String("http-listen6", os.Getenv(envHTTPListen6),
		"where nftables redirects agent IPv6 TCP 80: the gateway's IPv6 tunnel address; default $"+envHTTPListen6)
	tlsListen6 := fs.String("tls-listen6", os.Getenv(envTLSListen6),
		"where nftables redirects agent IPv6 TCP 443: the gateway's IPv6 tunnel address; default $"+envTLSListen6)
	registration := fs.String("registration-listen", "", "the gateway's tunnel address and port for vmmd's registrations")
	metrics := fs.String("metrics-listen", "127.0.0.1:9473", "the loopback Prometheus listener")
	blocklist := fs.String("blocklist", "", "the blocklist file, one domain per line; reloaded on SIGHUP")
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	cfg := config{nodePrefix: *nodePrefix, httpListen: *httpListen, tlsListen: *tlsListen, registrationListen: *registration,
		metricsListen: *metrics, blocklist: *blocklist, httpListen6: *httpListen6, tlsListen6: *tlsListen6}
	var err error
	if cfg.tunnel, err = netip.ParsePrefix(*tunnel); err != nil || !cfg.tunnel.Addr().Is4() {
		return config{}, fmt.Errorf("agentproxyd: -tunnel-cidr %q must be an IPv4 network", *tunnel)
	}
	if cfg.nodePrefix <= cfg.tunnel.Bits() || cfg.nodePrefix > 28 {
		return config{}, fmt.Errorf("agentproxyd: -node-prefix /%d does not fit in %s", cfg.nodePrefix, cfg.tunnel)
	}
	for _, raw := range strings.Split(*addresses, ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !a.Is4() {
			return config{}, fmt.Errorf("agentproxyd: -addresses entry %q is not an IPv4 address", raw)
		}
		cfg.addresses = append(cfg.addresses, a)
	}
	host, _, err := net.SplitHostPort(cfg.registrationListen)
	if a, perr := netip.ParseAddr(host); err != nil || perr != nil || !cfg.tunnel.Contains(a) {
		return config{}, fmt.Errorf("agentproxyd: -registration-listen %q must be an address in the agent tunnel", cfg.registrationListen)
	}
	if err := parseIPv6(&cfg, *addresses6); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := parseFlags(os.Args[1:])
	if err != nil {
		log.Error("agentproxyd: config", "err", err)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log); err != nil {
		log.Error("agentproxyd: exit", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config, log *slog.Logger) error {
	registry := agentproxy.NewRegistry(agentproxy.Slices{Tunnel: cfg.tunnel, NodePrefix: cfg.nodePrefix},
		time.Duration(api.AgentEgressRegistrationTTLSec)*time.Second, nil)
	// ADR-20261220090000 §5: a dedicated egress address is one vmmd added
	// to the namespace's uplink before registering the VM.
	registry.LocalAddr = interfaceHasAddr
	blocklist := &agentproxy.Blocklist{}
	if err := loadBlocklist(blocklist, cfg.blocklist); err != nil {
		return err
	}
	reg := prometheus.NewRegistry()
	traffic := agentproxy.NewTraffic(trafficKeep, nil)
	p := &agentproxy.Proxy{Registry: registry, Blocklist: blocklist, Addresses: cfg.addresses, Addresses6: cfg.addresses6,
		OriginalDestination: origdst.TCP, Dial: dialFrom, PeekTimeout: time.Duration(api.AgentEgressPeekTimeoutSec) * time.Second,
		ConnLog: log, Traffic: traffic, Metrics: agentproxy.NewMetrics(reg, registry)}
	p.Configure(agentproxy.Caps{PerVM: api.AgentEgressConnsPerVM, PerAccountDomain: api.AgentEgressConnsPerAccountDomain,
		PerDomainFleet: api.AgentEgressConnsPerDomainFleet})

	errs := make(chan error, 6)
	listeners := []struct{ network, addr string }{{"tcp4", cfg.httpListen}, {"tcp4", cfg.tlsListen}}
	if len(cfg.addresses6) > 0 {
		listeners = append(listeners, struct{ network, addr string }{"tcp6", cfg.httpListen6},
			struct{ network, addr string }{"tcp6", cfg.tlsListen6})
	}
	for _, l := range listeners {
		addr := l.addr
		ln, err := net.Listen(l.network, addr)
		if err != nil {
			return fmt.Errorf("agentproxyd: listen %s: %w", addr, err)
		}
		go func() { errs <- p.Serve(ctx, ln) }()
	}
	servers := []*http.Server{
		{Addr: cfg.registrationListen, Handler: agentproxy.Handler(registry, traffic), ReadHeaderTimeout: 5 * time.Second},
		{Addr: cfg.metricsListen, Handler: promhttp.HandlerFor(reg, promhttp.HandlerOpts{}), ReadHeaderTimeout: 5 * time.Second},
	}
	for _, srv := range servers {
		go func() {
			if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				errs <- fmt.Errorf("agentproxyd: %s: %w", srv.Addr, err)
			}
		}()
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	sweep := time.NewTicker(time.Minute)
	defer sweep.Stop()
	log.Info("agentproxyd: serving", "tunnel", cfg.tunnel.String(), "addresses", len(cfg.addresses),
		"addresses6", len(cfg.addresses6), "blocklist", blocklist.Len())
	for {
		select {
		case <-ctx.Done():
			for _, srv := range servers {
				shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				_ = srv.Shutdown(shutdownCtx)
				cancel()
			}
			return nil
		case err := <-errs:
			if err != nil {
				return err
			}
		case <-hup:
			if err := loadBlocklist(blocklist, cfg.blocklist); err != nil {
				log.Error("agentproxyd: blocklist reload failed; the previous list stays", "err", err)
			} else {
				log.Info("agentproxyd: blocklist reloaded", "domains", blocklist.Len())
			}
		case <-sweep.C:
			registry.Sweep()
			traffic.Sweep()
		}
	}
}

// trafficKeep is how long a session's traffic waits for a node that stopped
// collecting it: a few reports missed, or a vmmd restart.
var trafficKeep = time.Duration(5*api.SandboxTrafficReportSec) * time.Second

func loadBlocklist(b *agentproxy.Blocklist, path string) error {
	if path == "" {
		return nil
	}
	f, err := os.Open(path) //nolint:forbidigo // operator-owned config path from a flag, not a customer path
	if err != nil {
		return fmt.Errorf("agentproxyd: open blocklist: %w", err)
	}
	defer func() { _ = f.Close() }()
	return b.Load(f)
}

// dialFrom connects to dst from the agent address local.
func dialFrom(ctx context.Context, local netip.Addr, dst netip.AddrPort) (net.Conn, error) {
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(local, 0))}
	network := "tcp4"
	if dst.Addr().Is6() {
		network = "tcp6"
	}
	return d.DialContext(ctx, network, dst.String())
}

// parseIPv6 reads the IPv6 egress flags: the addresses, and both IPv6
// listeners on the gateway's IPv6 tunnel address, which nftables' redirect
// delivers to (ADR-20261213134629 amendment 2026-12-18, G3).
func parseIPv6(cfg *config, addresses6 string) error {
	if strings.TrimSpace(addresses6) == "" {
		if cfg.httpListen6 != "" || cfg.tlsListen6 != "" {
			return errors.New("agentproxyd: -http-listen6 and -tls-listen6 need -addresses6")
		}
		return nil
	}
	for _, raw := range strings.Split(addresses6, ",") {
		a, err := netip.ParseAddr(strings.TrimSpace(raw))
		if err != nil || !a.Is6() || a.Is4In6() {
			return fmt.Errorf("agentproxyd: -addresses6 entry %q is not an IPv6 address", raw)
		}
		cfg.addresses6 = append(cfg.addresses6, a)
	}
	for _, l := range []struct{ flag, value string }{{"-http-listen6", cfg.httpListen6}, {"-tls-listen6", cfg.tlsListen6}} {
		ap, err := netip.ParseAddrPort(l.value)
		if err != nil || !agentproxy.TunnelIPv6Prefix.Contains(ap.Addr()) || agentproxy.TunnelIPv4(ap.Addr()) != gatewayFromRegistration(cfg) {
			return fmt.Errorf("agentproxyd: %s %q must be the gateway's IPv6 tunnel address and a port", l.flag, l.value)
		}
	}
	return nil
}

// gatewayFromRegistration is the gateway's IPv4 tunnel address, from the
// registration listener.
func gatewayFromRegistration(cfg *config) netip.Addr {
	ap, err := netip.ParseAddrPort(cfg.registrationListen)
	if err != nil {
		return netip.Addr{}
	}
	return ap.Addr()
}

// interfaceHasAddr reports whether addr is on one of this namespace's
// interfaces.
func interfaceHasAddr(addr netip.Addr) bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if got, ok := netip.AddrFromSlice(n.IP); ok && got.Unmap() == addr {
				return true
			}
		}
	}
	return false
}
