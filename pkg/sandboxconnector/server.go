package sandboxconnector

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/devbridge"
)

const (
	lookupTimeout = 5 * time.Second
	// recheckEvery is how soon a deleted connector's tunnel closes.
	recheckEvery = 5 * time.Second
	// recheckFailuresMax is how many reads in a row may fail before a tunnel
	// whose connector cannot be checked closes.
	recheckFailuresMax = 6
)

// Connector is a registered connector a token opens.
type Connector struct{ ID, AccountID string }

// Dial is what a ticket allows: one connection of a session, or of a hosted
// agent run, to a service.
type Dial struct {
	ConnectorID, AccountID, SandboxID, AgentRunID, Service string
	ExpiresAt                                              time.Time
}

// Store is what the relay reads. Both answer ErrUnauthorized for a digest that
// opens nothing now.
type Store interface {
	ConnectorByToken(ctx context.Context, digest []byte) (Connector, error)
	DialByTicket(ctx context.Context, digest []byte) (Dial, error)
}

// Server is the relay's HTTP side. bridged binds it to loopback; apid proxies
// ConnectPath and DialPath to it.
type Server struct {
	relay *Relay
	store Store
	log   *slog.Logger
	mux   *http.ServeMux

	mu sync.Mutex
	// used are the tickets taken, until they expire.
	used map[string]time.Time
}

// NewServer serves relay.
func NewServer(relay *Relay, store Store, log *slog.Logger) *Server {
	s := &Server{relay: relay, store: store, log: log, mux: http.NewServeMux(), used: map[string]time.Time{}}
	s.mux.HandleFunc("GET "+ConnectPath, s.connect)
	s.mux.HandleFunc("GET "+DialPath, s.dial)
	s.mux.HandleFunc("GET "+statusPath+"{account}", s.status)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Handles reports whether path is one of this server's.
func Handles(path string) bool {
	return path == ConnectPath || path == DialPath || strings.HasPrefix(path, statusPath)
}

func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	token := one(r.Header, TokenHeader)
	// A browser page cannot act as a connector.
	if r.Header.Get("Origin") != "" || !ValidToken(token) {
		refuse(w, http.StatusUnauthorized, "the connector token is not valid")
		return
	}
	services, err := parseServices(one(r.Header, ServicesHeader))
	if err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	digest := Hash(token)
	c, err := s.connector(r.Context(), digest)
	switch {
	case errors.Is(err, ErrUnauthorized):
		refuse(w, http.StatusUnauthorized, "the connector was deleted, or its token is not valid")
		return
	case err != nil:
		s.log.Warn("sandbox connector: read", "err", err)
		refuse(w, http.StatusServiceUnavailable, "the connector could not be checked; retry shortly")
		return
	case s.relay.full(c.ID):
		refuse(w, http.StatusConflict, "the connector already runs in as many places as it may")
		return
	}
	socket, err := upgrade(w, r, tunnelProtocol)
	if err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go s.recheck(ctx, cancel, digest)
	s.log.Info("sandbox connector: connected", "connector_id", c.ID, "account_id", c.AccountID, "services", len(services))
	err = s.relay.attach(ctx, c.ID, c.AccountID, services, devbridge.NewWebSocketConn(socket))
	s.log.Info("sandbox connector: disconnected", "connector_id", c.ID, "account_id", c.AccountID, "reason", err)
}

func (s *Server) connector(ctx context.Context, digest []byte) (Connector, error) {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	return s.store.ConnectorByToken(ctx, digest)
}

// recheck ends a tunnel, and with it every open connection, once its connector
// is deleted or its account may not use it.
func (s *Server) recheck(ctx context.Context, end func(), digest []byte) {
	ticker := time.NewTicker(recheckEvery)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, err := s.connector(ctx, digest)
			if err == nil {
				failures = 0
				continue
			}
			if failures++; errors.Is(err, ErrUnauthorized) || failures >= recheckFailuresMax {
				end()
				return
			}
		}
	}
}

func (s *Server) dial(w http.ResponseWriter, r *http.Request) {
	ticket := one(r.Header, TicketHeader)
	if r.Header.Get("Origin") != "" || !validSecret(ticket) {
		refuse(w, http.StatusUnauthorized, "the ticket is not valid")
		return
	}
	digest := Hash(ticket)
	lookup, cancel := context.WithTimeout(r.Context(), lookupTimeout)
	d, err := s.store.DialByTicket(lookup, digest)
	cancel()
	switch {
	case errors.Is(err, ErrUnauthorized) || err == nil && !s.take(string(digest), d.ExpiresAt):
		refuse(w, http.StatusUnauthorized, "the ticket is not valid")
		return
	case err != nil:
		s.log.Warn("sandbox connector: read ticket", "err", err)
		refuse(w, http.StatusServiceUnavailable, "the ticket could not be checked")
		return
	}
	// The stream outlives this request's upgrade, so it ends with splice.
	stream, err := s.relay.dial(context.WithoutCancel(r.Context()), d)
	switch {
	case errors.Is(err, ErrBusy):
		refuse(w, http.StatusTooManyRequests, "the connector has as many open connections as it may")
		return
	case errors.Is(err, ErrNotConnected):
		refuse(w, http.StatusNotFound, "no connected connector serves the service")
		return
	case err != nil:
		refuse(w, http.StatusBadGateway, "the connector did not reach the service")
		return
	}
	socket, err := upgrade(w, r, dialProtocol)
	if err != nil {
		stream.cancel()
		stream.release()
		return
	}
	stream.splice(devbridge.NewWebSocketConn(socket))
}

// take uses a ticket, or reports that it was used before.
func (s *Server) take(digest string, expires time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, at := range s.used {
		if now.After(at) {
			delete(s.used, k)
		}
	}
	if _, used := s.used[digest]; used {
		return false
	}
	// The database's clock decides expiry; keep the ticket past any skew.
	s.used[digest] = expires.Add(time.Minute)
	return true
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	account := r.PathValue("account")
	if _, err := uuid.Parse(account); err != nil {
		refuse(w, http.StatusBadRequest, "not an account id")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.relay.status(account))
}

func upgrade(w http.ResponseWriter, r *http.Request, protocol string) (*websocket.Conn, error) {
	socket, err := (&websocket.Upgrader{Subprotocols: []string{protocol}}).Upgrade(w, r, nil)
	if err != nil {
		return nil, err
	}
	return socket, socket.UnderlyingConn().SetDeadline(time.Time{})
}

func refuse(w http.ResponseWriter, status int, detail string) {
	api.WriteProblem(w, api.NewProblem(status, api.CodeSandboxConnectorRefused, http.StatusText(status), detail))
}
