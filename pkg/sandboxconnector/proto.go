// Package sandboxconnector links sandbox sessions to services of a customer's
// own network (ADR-20261226073706). The customer runs a connector there, which
// dials out to Gregale and holds one tunnel open. A session's connection to
// <service>.<connector>.connector.internal becomes one stream of that tunnel.
//
//	session -> guest-init -> vmmd -> gatewayd-internal -> apid -> bridged
//	        -> tunnel -> connector -> service
//
// gatewayd-internal decides which session may reach which service and writes a
// short-lived ticket. bridged holds the tunnels and takes only tickets. The
// connector alone knows the services' addresses.
package sandboxconnector

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// ConnectPath is where a connector opens its tunnel, on the public API.
	ConnectPath = "/v1/sandbox-connectors/connect"
	// DialPath is where a gateway redeems a ticket for one connection.
	DialPath = "/v1/sandbox-connectors/dial"
	// statusPath lists an account's open tunnels. apid asks bridged for it over
	// loopback and never proxies it.
	statusPath = "/internal/sandbox-connectors/"

	// TokenHeader carries a connector's token, ServicesHeader the names of the
	// services it serves and TicketHeader a gateway's ticket.
	TokenHeader    = "X-Gregale-Connector-Token"
	ServicesHeader = "X-Gregale-Connector-Services"
	TicketHeader   = "X-Gregale-Connector-Ticket"
	// serviceHeader and sandboxHeader say, on a tunnel stream, which service
	// is dialled and by which session.
	serviceHeader = "X-Gregale-Connector-Service"
	sandboxHeader = "X-Gregale-Connector-Sandbox"
	// agentRunHeader is there instead for a hosted agent run.
	agentRunHeader = "X-Gregale-Connector-Agent-Run"

	tunnelProtocol = "gregale-sandbox-connector-v1"
	dialProtocol   = "gregale-sandbox-connector-dial-v1"

	tokenPrefix = "gsc_"
	secretBytes = 32
)

// Errors of a connector or a dial.
var (
	// ErrUnauthorized: the token or ticket is unknown, used, expired or revoked.
	ErrUnauthorized = errors.New("sandbox connector: not authorized")
	// ErrNotConnected: no connector serving the service is connected.
	ErrNotConnected = errors.New("sandbox connector: no connected connector serves it")
	// ErrUnreachable: the connector is connected and did not reach the service.
	ErrUnreachable = errors.New("sandbox connector: the connector did not reach the service")
	// ErrBusy: a connection or tunnel limit is reached.
	ErrBusy = errors.New("sandbox connector: too many connections")
	// ErrDisconnected: the tunnel ended.
	ErrDisconnected = errors.New("sandbox connector: disconnected")
)

// NewToken returns a connector token. It is shown once; only Hash is stored.
func NewToken() (string, error) {
	s, err := newSecret()
	return tokenPrefix + s, err
}

// NewTicket returns a ticket for one dial.
func NewTicket() (string, error) { return newSecret() }

func newSecret() (string, error) {
	b := make([]byte, secretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("sandbox connector secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Hash is what the database keeps of a token or ticket. Both hold 256 random
// bits, so a plain digest cannot be reversed.
func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// ValidToken reports whether s has a token's form.
func ValidToken(s string) bool {
	rest, ok := strings.CutPrefix(s, tokenPrefix)
	return ok && validSecret(rest)
}

func validSecret(s string) bool {
	b, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(b) == secretBytes
}

// parseServices reads ServicesHeader.
func parseServices(v string) ([]string, error) {
	names := strings.Split(v, ",")
	if len(names) > api.SandboxConnectorServicesMax {
		return nil, fmt.Errorf("a connector serves at most %d services", api.SandboxConnectorServicesMax)
	}
	for _, n := range names {
		if !api.ValidSandboxPrivateName(n) {
			return nil, fmt.Errorf("%q is not a service name", n)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// one returns a header sent exactly once.
func one(h http.Header, name string) string {
	if v := h.Values(name); len(v) == 1 {
		return v[0]
	}
	return ""
}
