package apidserver

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/apid/stagealerts"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	mcpkeystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// configureDataAPIMCP wires ADR-20261129150000 MCP data tools. Without a
// Postgres pool (MemStore development) keys live in memory.
func (s *server) configureDataAPIMCP(pool *pgxpool.Pool) {
	if pool != nil {
		keys := mcpkeystore.New(pool)
		s.dataAPIMCPKeys = keys
		s.dataAPIMCPEnvironmentKeys = func(id string) dataapimcp.KeyStore { return keys.Environment(id) }
		return
	}
	keys := mcpkeystore.NewMem()
	s.dataAPIMCPKeys = keys
	s.dataAPIMCPEnvironmentKeys = func(id string) dataapimcp.KeyStore { return keys.Environment(id) }
}

func (s *server) dataAPIMCPHandler() dataapimcp.Handler {
	return dataapimcp.Handler{
		Seal: func(namespace string, key []byte) ([]byte, error) {
			recipients, err := accountRecipients(hostSecretRecipient())
			if err != nil {
				return nil, err
			}
			return secretbox.SealBytesTo(recipients, namespace, key, api.DataAPIMCPKeyMaxBytes)
		},
		Open: func(ctx context.Context, sealed []byte) (string, []byte, error) {
			return secretbox.OpenBytesMulti(accountIdentitiesWith(hostIdentitiesForUnseal(ctx)), sealed)
		},
		Store:  s.dataAPIMCPKeys,
		Client: s.dataAPIMCPClient,
		AppURL: func(slug string) string { return appURLForDomain(slug, s.domain) },
		Log:    s.log,
		Audit: func(ctx context.Context, kind, accountID string, data map[string]any) {
			s.audit.Emit(ctx, kind, &accountID, data)
		},
		Caller:          s.dataAPIMCPCaller,
		LiveConnections: s.dataAPIMCPLiveConnections,
	}
}

// dataAPIMCPAgentKeyLineage bounds the rotation chain a scope follows.
const dataAPIMCPAgentKeyLineage = 8

// dataAPIMCPAgentKey names the request's credential and whether it connects
// an agent (ADR-20261205134954): agent keys, hosted sign-ins and app agents
// get agent scopes; the owner's own keys and sessions never do.
func dataAPIMCPAgentKey(r *http.Request) (state.APIKey, bool) {
	p, ok := principalFrom(r)
	if !ok || p.Key == nil {
		return state.APIKey{}, false
	}
	return *p.Key, agentconnections.Kind(*p.Key) != ""
}

// dataAPIMCPCaller is the agent credential's id followed by the keys it was
// rotated from, nearest first, so a scope written for an earlier key still
// applies after gregale key rotate.
func (s *server) dataAPIMCPCaller(r *http.Request) ([]string, bool) {
	key, agent := dataAPIMCPAgentKey(r)
	if !agent || key.ID == "" {
		return nil, false
	}
	lineage := []string{key.ID}
	for from := key.RotatedFromID; from != nil && *from != "" && len(lineage) < dataAPIMCPAgentKeyLineage; {
		lineage = append(lineage, *from)
		prev, err := s.store.GetAPIKey(r.Context(), key.AccountID, *from)
		if err != nil {
			break
		}
		from = prev.RotatedFromID
	}
	return lineage, true
}

// dataAPIMCPLiveConnections is the ids of the account's usable agent
// connections, app agents (deploy tokens) included.
func (s *server) dataAPIMCPLiveConnections(ctx context.Context, accountID string) (map[string]bool, error) {
	keys, err := agentconnections.Connected(ctx, s.store, accountID)
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(keys))
	for _, k := range keys {
		live[k.ID] = true
	}
	return live, nil
}

// dataAPIMCPApp loads the route's app and hands it to serve. ?environment
// names a stage of the app's project: the handler then keeps that stage's
// key and sends to the stage's host (ADR-590 amendment 2026-12-18).
func (s *server) dataAPIMCPApp(serve func(dataapimcp.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
		if !ok {
			return
		}
		h, prob := s.dataAPIMCPEnvironmentHandler(r, app)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		serve(h, w, r, acct, app)
	}
}

// dataAPIMCPEnvironmentHandler is dataAPIMCPHandler for the route's
// {environment}: production on the routes without one.
func (s *server) dataAPIMCPEnvironmentHandler(r *http.Request, app state.App) (dataapimcp.Handler, *api.Problem) {
	h := s.dataAPIMCPHandler()
	slug := strings.TrimSpace(r.PathValue("environment"))
	environmentID, prob := stagealerts.Environment(r.Context(), s.store, app, slug)
	if prob != nil || environmentID == "" {
		return h, prob
	}
	host := hostidentity.BuildEnvironmentHost(hostidentity.DeploySuffix(), environmentID, app.ID)
	if host == "" || s.dataAPIMCPEnvironmentKeys == nil {
		return h, api.ErrCapacity("MCP data tools are not available for stage environments on this platform")
	}
	if h.Store != nil {
		h.Store = s.dataAPIMCPEnvironmentKeys(environmentID)
	}
	h.Environment, h.EnvironmentSlug = environmentID, slug
	h.AppURL = func(string) string { return "https://" + host }
	return h, nil
}

func dataAPIMCPRoute(route string) func(dataapimcp.Handler, http.ResponseWriter, *http.Request, state.Account, state.App) {
	return func(h dataapimcp.Handler, w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
		h.Request(w, r, acct, app, route)
	}
}
