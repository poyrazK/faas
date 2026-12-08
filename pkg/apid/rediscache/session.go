package rediscache

// The session `gregale redis connect` opens (ADR-20261116192126 amendment 6):
// which bound app carries it, and whether it is read-only.

import (
	"net/http"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ReadOnlySessionsFromEnv reads the operator gate for read-only sessions. It
// is on unless FAAS_REDIS_READ_ONLY_SESSIONS is "0", "false", "off" or "no"
// (ADR-20261116192126 amendment 6). The service proxy enforces read-only
// sessions from v0.1.18-rc.400; release N-1 runs beside N, so the default
// turned on only in a later release, when every gatewayd-internal beside it
// carries the check. An installation whose nodes still run an older
// gatewayd-internal (one that upgrades past rc.400 in one step) turns it off.
// Every off spelling turns it off: reading "false" as on would open writes.
func ReadOnlySessionsFromEnv(getenv func(string) string) bool {
	switch strings.ToLower(strings.TrimSpace(getenv("FAAS_REDIS_READ_ONLY_SESSIONS"))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// SessionReadOnly decides a session's mode. A caller that may write gets a
// full session unless it asks for a read-only one; a caller that may not
// write gets a read-only one. While the gate is off a read-only session is
// refused: a node without the proxy check would let it write.
func SessionReadOnly(requested, mayWrite, enabled bool) (bool, *api.Problem) {
	if mayWrite && !requested {
		return false, nil
	}
	if enabled {
		return true, nil
	}
	if requested {
		return false, api.NewProblem(http.StatusConflict, "redis_read_only_unavailable", "Read-only sessions not available",
			"read-only Redis sessions are not enabled on this installation yet").
			WithHint("Connect without --read-only using a key with deploy:write.")
	}
	return false, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Insufficient scope",
		"a Redis session needs a key with deploy:write")
}

// IsSessionTask reports whether an app task's command is a session to cache:
// the port-forward built-in to the cache's service address.
func IsSessionTask(command []string, cache string) bool {
	return len(command) == 2 && command[0] == api.AppTaskPortForwardCommand && command[1] == api.ManagedValkeyAddr(cache)
}

// SessionCarriers lists, by app name, the bindings whose app may carry the
// session: app's binding when app is set, else every app bound for
// environment (production when empty). The caller takes the first that is
// live.
func SessionCarriers(rows []state.ManagedValkeyCacheGrant, cache, app, environment string) ([]state.ManagedValkeyCacheGrant, *api.Problem) {
	environment = api.RedisBindingEnvironment(environment)
	var candidates []state.ManagedValkeyCacheGrant
	for _, row := range rows {
		if api.RedisBindingEnvironment(row.Scope) == environment && (app == "" || row.AppSlug == app) {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return nil, ErrSessionNotBound(cache, app, environment)
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].AppSlug < candidates[j].AppSlug })
	return candidates, nil
}

// ErrSessionNotBound answers a session no binding can carry.
func ErrSessionNotBound(cache, app, environment string) *api.Problem {
	where := "production"
	if environment != "" {
		where = "environment " + environment
	}
	detail := "no app is bound to Redis cache " + cache + " for " + where
	hint := "Bind one first: gregale redis bind " + cache + " --app APP"
	if app != "" {
		detail = "app " + app + " is not bound to Redis cache " + cache + " for " + where
		hint = "Bind it first: gregale redis bind " + cache + " --app " + app
	}
	if environment != "" {
		hint += " --environment " + environment
	}
	return api.NewProblem(http.StatusConflict, "redis_not_bound", "Cache not bound", detail).
		WithHint(hint + ". The session runs inside a bound app's network.")
}
