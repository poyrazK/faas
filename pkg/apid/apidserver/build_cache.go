package apidserver

import (
	"context"
	"math"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/background"
	"github.com/onebox-faas/faas/pkg/apid/buildcache"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/imageupload"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	buildcachestore "github.com/onebox-faas/faas/pkg/state/buildcache"
	"github.com/onebox-faas/faas/pkg/storage"
)

// configureBuildCache wires the shared build cache (ADR-20270101141700).
func (s *server) configureBuildCache(pool *pgxpool.Pool) {
	if pool == nil {
		return
	}
	var mu sync.Mutex
	var opened storage.StorageBackend
	s.buildCache = buildcache.New(buildcachestore.New(pool), func(ctx context.Context) (storage.StorageBackend, error) {
		mu.Lock()
		defer mu.Unlock()
		if opened == nil {
			be, err := imageupload.OpenBackend(context.WithoutCancel(ctx), spoolRoot())
			if err != nil {
				return nil, err
			}
			opened = be
		}
		return opened, nil
	}, s.log)
}

// runBuildCache keeps the cache's counts and deletes what it no longer holds.
func (s *server) runBuildCache(ctx context.Context) {
	if s.buildCache == nil {
		return
	}
	go s.buildCache.RunStats(ctx)
	go background.Staggered(ctx, background.StartSpread, func() { s.buildCache.RunSweep(ctx) })
}

// buildCacheRoute serves a build cache route.
func (s *server) buildCacheRoute(serve func(*buildcache.Handler, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if s.buildCache == nil {
			httpkit.NoSuchRoute(w)
			return
		}
		serve(s.buildCache, w, r, acct)
	}
}

// authBuildCache is authLimited with the cache's own request budget in place
// of the account's API budget: one build asks for hundreds of entries.
func (s *server) authBuildCache(next accountHandler) http.HandlerFunc {
	budgeted := func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if wait, allowed := s.buildCacheRequests.take(acct.ID, api.BuildCacheRequestsPerMinute); !allowed {
			api.WriteProblem(w, api.ErrAPIRateLimited(api.BuildCacheRequestsPerMinute, int(math.Ceil(wait.Seconds()))))
			return
		}
		s.capabilityAllowed(s.unclaimedAllowed(s.sameOriginSessionWrites(s.requireMFA(s.requireVerificationNotOverdue(s.authorizeAppResource(next))))))(w, r, acct)
	}
	return basicAsBearer(s.recordCredentialRefusals(s.authMw.RequireLimited(middleware.AccountHandler(s.recordCustomerErrors(budgeted)))))
}

// basicAsBearer takes the API key from a Basic password, the only way Gradle
// can send it. The user name is ignored.
func basicAsBearer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, key, ok := r.BasicAuth(); ok {
			r = r.Clone(r.Context())
			r.Header.Set("Authorization", "Bearer "+key)
		}
		next(w, r)
	}
}
