package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/outbound/relaywire"
	"github.com/onebox-faas/faas/pkg/wire"
)

// outboundRelayServerName is the SAN on outboundd's relay server leaf
// (pkg/pki "outboundd.faas"); the dial address is a host name or IP.
const outboundRelayServerName = "outboundd.faas"

// outboundRelayPreambleTimeout bounds the preamble write of a rehearsal call.
const outboundRelayPreambleTimeout = 5 * time.Second

// outboundRelayDialer opens one connection to an outboundd relay listener.
type outboundRelayDialer func(context.Context) (net.Conn, error)

// outboundRelayTarget resolves the ADR-989 relay targets: one, or several
// separated by commas in order of preference. Single-box hosts use
// outboundd's local Unix socket. A split-box TCP target needs vmmd's
// node-identity outboundd-client leaf; plaintext TCP is refused. An empty
// target disables the relay, and guest connections are closed at once. One
// bad target disables it too, so a typo cannot hide behind a working one.
func outboundRelayTarget(getenv func(string) string, log *slog.Logger) (outboundRelayDialer, error) {
	configured := strings.TrimSpace(getenv("FAAS_VMMD_OUTBOUND_RELAY_TARGET"))
	if configured == "" {
		return nil, nil
	}
	var gateways []relaywire.Gateway
	seen := map[string]bool{}
	for _, target := range strings.Split(configured, ",") {
		target = strings.TrimSpace(target)
		if seen[target] {
			return nil, fmt.Errorf("outbound relay: target %q is listed twice", target)
		}
		seen[target] = true
		dial, err := outboundRelayGateway(getenv, target)
		if err != nil {
			return nil, err
		}
		gateways = append(gateways, relaywire.Gateway{Name: target, Dial: dial})
	}
	dialer, err := relaywire.NewDialer(gateways, func(gateway string, err error) {
		if err != nil {
			log.Warn("outbound relay: gateway is not answering", "gateway", gateway, "err", err)
			return
		}
		log.Info("outbound relay: gateway answers again", "gateway", gateway)
	})
	if err != nil {
		return nil, err
	}
	return dialer.Dial, nil
}

func outboundRelayGateway(getenv func(string) string, target string) (outboundRelayDialer, error) {
	dialer := &net.Dialer{KeepAlive: 30 * time.Second}
	switch {
	case strings.HasPrefix(target, "unix://"):
		path := strings.TrimPrefix(target, "unix://")
		if !strings.HasPrefix(path, "/") {
			return nil, errors.New("outbound relay: unix target must be an absolute path")
		}
		return func(ctx context.Context) (net.Conn, error) { return dialer.DialContext(ctx, "unix", path) }, nil
	case strings.HasPrefix(target, "tcp://"):
		address := strings.TrimPrefix(target, "tcp://")
		if _, _, err := net.SplitHostPort(address); err != nil {
			return nil, fmt.Errorf("outbound relay: tcp target: %w", err)
		}
		tlsCfg, err := wire.LoadClientTLSConfigWithPrefix("vmmd_outbound_client_",
			getenv("FAAS_VMMD_OUTBOUND_CLIENT_TLS_CERT_PATH"),
			getenv("FAAS_VMMD_OUTBOUND_CLIENT_TLS_KEY_PATH"),
			getenv("FAAS_VMMD_OUTBOUND_CLIENT_TLS_CA_PATH"))
		if err != nil {
			return nil, fmt.Errorf("outbound relay client TLS: %w", err)
		}
		if tlsCfg == nil {
			return nil, fmt.Errorf("outbound relay: tcp target %q requires vmmd outbound client mTLS", target)
		}
		tlsCfg.ServerName = outboundRelayServerName
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsCfg}
		return func(ctx context.Context) (net.Conn, error) { return tlsDialer.DialContext(ctx, "tcp", address) }, nil
	default:
		return nil, fmt.Errorf("outbound relay: target %q must start with unix:// or tcp://", target)
	}
}

// outboundRelayDisabledLevel is the log level of a relay target that left the
// relay closed. Missing mTLS files are the documented state of a compute node
// whose relay leaf was never issued (vmmd_service's
// faas_vmmd_outbound_relay_tls_managed off): the relay is simply off, and an
// ERROR on every vmmd start was noise (prod 2026-11-16). A malformed target
// or unreadable material is a configuration fault and stays an error.
func outboundRelayDisabledLevel(err error) slog.Level {
	if errors.Is(err, fs.ErrNotExist) {
		return slog.LevelWarn
	}
	return slog.LevelError
}
