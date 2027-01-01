package agentproxy

import (
	"cmp"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// RegistrationRequest is the body of PUT /v1/registrations/{addr}.
type RegistrationRequest struct {
	AccountID string `json:"account_id"`
	SandboxID string `json:"sandbox_id"`
	// Upstream is the customer proxy URL, with its credentials, the VM
	// leaves through (ADR-20261202083459 §1). It travels only inside the
	// agent tunnel and is never answered back.
	Upstream string `json:"upstream,omitempty"`
	// Broker is the session's CA and brokered credentials
	// (ADR-20261208174206 §6). Like Upstream it travels only inside the
	// agent tunnel and is never answered back.
	Broker *BrokerSpec `json:"broker,omitempty"`
	// Egress is the account's dedicated address the VM leaves from
	// (ADR-20261220090000 §5). A gateway from before it ignores the field
	// and answers without it, so vmmd fails the boot closed.
	Egress string `json:"egress,omitempty"`
	// Edge is how the VM's calls to the platform's own edge leave a
	// node-placed gateway (ADR-20261230090000). A gateway from before it
	// ignores the field and sends them from its shared address.
	Edge *EdgeRoute `json:"edge,omitempty"`
	// OpenWeb is Registration.OpenWeb. A gateway from before it ignores the
	// field and does not fall back.
	OpenWeb bool `json:"open_web,omitempty"`
}

// registrationBodyMax is api.AgentEgressRegistrationMaxBytes.
var registrationBodyMax = int64(api.AgentEgressRegistrationMaxBytes)

// RegistrationResponse is a stored registration.
type RegistrationResponse struct {
	Addr      string    `json:"addr"`
	AccountID string    `json:"account_id"`
	SandboxID string    `json:"sandbox_id"`
	Expires   time.Time `json:"expires"`
	// Upstream is the customer proxy without its credentials.
	Upstream string `json:"upstream,omitempty"`
	// Brokered is how many credentials the registration brokers.
	Brokered int `json:"brokered,omitempty"`
	// Packages is whether the registration has package rules.
	Packages bool `json:"packages,omitempty"`
	// Egress is the dedicated address the registration leaves from.
	Egress string `json:"egress,omitempty"`
}

// Handler is the registration API vmmd calls over the agent tunnel
// (ADR-20261117185346 §4). It listens only on the gateway's tunnel address,
// so a request's source is a WireGuard peer, and a peer registers only
// addresses in its own node's slice.
//
// GET /v1/traffic/{addr}?ack=<seq> answers the VM's traffic since the batch
// ack names; traffic may be nil, which answers 404.
func Handler(reg *Registry, traffic *Traffic) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/traffic/{addr}", func(w http.ResponseWriter, r *http.Request) {
		peer, addr, ok := registrationTarget(w, r)
		if !ok {
			return
		}
		ack, err := strconv.ParseInt(cmp.Or(r.URL.Query().Get("ack"), "0"), 10, 64)
		if err != nil {
			http.Error(w, "ack must be a batch's seq", http.StatusBadRequest)
			return
		}
		stored, live := reg.Lookup(addr)
		if !live || stored.Node != peer || traffic == nil {
			http.Error(w, "no such registration", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(traffic.Collect(stored, ack))
	})
	mux.HandleFunc("PUT /v1/registrations/{addr}", func(w http.ResponseWriter, r *http.Request) {
		peer, addr, ok := registrationTarget(w, r)
		if !ok {
			return
		}
		var body RegistrationRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, registrationBodyMax)).Decode(&body); err != nil {
			http.Error(w, "body must be a registration", http.StatusBadRequest)
			return
		}
		var upstream *Upstream
		if body.Upstream != "" {
			var err error
			if upstream, err = ParseUpstream(body.Upstream); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		var broker *Broker
		if body.Broker != nil {
			var err error
			if broker, err = NewBroker(*body.Broker, reg.now); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		var egress netip.Addr
		if body.Egress != "" {
			var err error
			if egress, err = netip.ParseAddr(body.Egress); err != nil || !egress.Is4() {
				http.Error(w, "egress must be an IPv4 address", http.StatusBadRequest)
				return
			}
		}
		var edge EdgeRoute
		if body.Edge != nil {
			edge = *body.Edge
		}
		var stored Registration
		if err := settled(r.Context(), func() (err error) {
			stored, err = reg.RegisterEdge(peer, addr, body.AccountID, body.SandboxID, upstream, broker, egress, edge, body.OpenWeb)
			return err
		}); err != nil {
			registrationError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp := RegistrationResponse{Addr: stored.Addr.String(), AccountID: stored.AccountID, SandboxID: stored.SandboxID,
			Expires: stored.Expires}
		if stored.Upstream != nil {
			resp.Upstream = stored.Upstream.Display()
		}
		if stored.Broker != nil {
			resp.Brokered, resp.Packages = len(stored.Broker.creds), stored.Broker.packages != nil
		}
		if stored.Egress.IsValid() {
			resp.Egress = stored.Egress.String()
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("DELETE /v1/registrations/{addr}", func(w http.ResponseWriter, r *http.Request) {
		peer, addr, ok := registrationTarget(w, r)
		if !ok {
			return
		}
		if err := settled(r.Context(), func() error { return reg.Unregister(peer, addr) }); err != nil {
			registrationError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func registrationTarget(w http.ResponseWriter, r *http.Request) (peer, addr netip.Addr, ok bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		peer, err = netip.ParseAddr(host)
	}
	if err != nil {
		http.Error(w, "unknown peer", http.StatusForbidden)
		return netip.Addr{}, netip.Addr{}, false
	}
	addr, err = netip.ParseAddr(r.PathValue("addr"))
	if err != nil || !addr.Is4() {
		http.Error(w, "addr must be an IPv4 address", http.StatusBadRequest)
		return netip.Addr{}, netip.Addr{}, false
	}
	return peer.Unmap(), addr, true
}

func registrationError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotYourSlice) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if errors.Is(err, ErrRestarting) {
		// The next request must reach the successor, not this connection.
		w.Header().Set("Connection", "close")
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}
