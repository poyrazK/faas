package apidserver

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r90 (2026-11-29): an apps:read key, which every agent key
// carries, read the whole account's audit trail: sign-ins with their IPs and
// user agents, key and member changes, and member emails. Without admin a
// caller now reads only app-scoped events (data.app_id set) other than
// sign-in events, and the audit log hides account emails. Sessions and admin
// keys read everything, as before.

// auditAppScopedOnly reports whether the caller may read only app-scoped
// audit events.
func auditAppScopedOnly(r *http.Request) bool {
	return !middleware.HasScope(r, api.ScopeAdmin)
}

// appScopedAuditEvent reports whether an event belongs to an app rather than
// to the account or a person.
func appScopedAuditEvent(kind string, data json.RawMessage) bool {
	if strings.HasPrefix(kind, "auth.") || len(data) == 0 {
		return false
	}
	var payload struct {
		AppID string `json:"app_id"`
	}
	if json.Unmarshal(data, &payload) != nil {
		return false
	}
	return payload.AppID != ""
}

// appScopedAuditLog keeps the app-scoped rows and drops account emails.
func appScopedAuditLog(rows []state.AuditLog) []state.AuditLog {
	out := rows[:0:0]
	for _, row := range rows {
		if !appScopedAuditEvent(row.Kind, row.Data) {
			continue
		}
		row.AccountEmail = ""
		out = append(out, row)
	}
	return out
}
