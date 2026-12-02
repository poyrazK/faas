package apidserver

import (
	"context"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapimcp"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	mcpkeystore "github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

// configureDataAPIMCP wires ADR-20261129150000 MCP data tools. Without a
// Postgres pool (MemStore development) keys live in memory.
func (s *server) configureDataAPIMCP(pool *pgxpool.Pool) {
	if pool != nil {
		s.dataAPIMCPKeys = mcpkeystore.New(pool)
		return
	}
	s.dataAPIMCPKeys = mcpkeystore.NewMem()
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
	}
}

// dataAPIMCPApp loads the route's app and hands it to serve.
func (s *server) dataAPIMCPApp(serve func(dataapimcp.Handler, http.ResponseWriter, *http.Request, state.Account, state.App)) func(http.ResponseWriter, *http.Request, state.Account) {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
		if !ok {
			return
		}
		serve(s.dataAPIMCPHandler(), w, r, acct, app)
	}
}

func dataAPIMCPRoute(route string) func(dataapimcp.Handler, http.ResponseWriter, *http.Request, state.Account, state.App) {
	return func(h dataapimcp.Handler, w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
		h.Request(w, r, acct, app, route)
	}
}
