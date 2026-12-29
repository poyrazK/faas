package outbound

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/agenttrace"
	"github.com/onebox-faas/faas/pkg/api"
)

const traceparentHeader = "Traceparent"

type toolCallKey struct{}

// withToolCall keeps the timeline's ID of the tool call ctx belongs to.
func withToolCall(ctx context.Context, callID string) context.Context {
	return context.WithValue(ctx, toolCallKey{}, callID)
}

// setRunTrace puts a request to the account's own app or server in the run's
// trace, below the tool call that makes it (ADR-20261222121500 amendment 6).
// Any other request must not carry it: the header names the run.
func setRunTrace(ctx context.Context, h http.Header, run AgentRunIdentity) {
	h.Del(traceparentHeader)
	h.Del("Tracestate")
	callID, _ := ctx.Value(toolCallKey{}).(string)
	traceID := agenttrace.TraceID(run.RunID)
	if callID == "" || traceID == "" {
		return
	}
	h.Set(traceparentHeader, "00-"+traceID+"-"+agenttrace.CallSpanID(run.RunID, callID)+"-01")
}

// AppHosts finds the hosts an account's own apps answer on.
type AppHosts struct {
	Runs *PostgresAgentRuns
	// Domain is FAAS_APPS_DOMAIN. Empty, only custom domains are found.
	Domain string
}

// Owns reports whether host is a verified custom domain or the default
// hostname of one of the account's apps.
func (a *AppHosts) Owns(ctx context.Context, accountID, host string) (bool, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	slug, rest, _ := strings.Cut(host, ".")
	if api.AppHostname(slug, a.Domain) != host || rest == "" {
		slug = ""
	}
	var owned bool
	err := a.Runs.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM custom_domains d JOIN apps a ON a.id = d.app_id
		                WHERE d.domain = $2::citext AND d.verified_at IS NOT NULL AND a.account_id = $1::uuid AND a.status <> 'deleted')
		    OR EXISTS (SELECT 1 FROM apps WHERE $3 <> '' AND slug = $3 AND account_id = $1::uuid AND status <> 'deleted')`,
		accountID, host, slug).Scan(&owned)
	if err != nil {
		return false, fmt.Errorf("find the app of a host: %w", err)
	}
	return owned, nil
}
