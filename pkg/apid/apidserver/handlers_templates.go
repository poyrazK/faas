// handlers_templates.go — Issue #961 / Mega-B PR-3.
//
// GET /v1/templates — the dashboard's source of truth for the
// template catalog. Mirrors cmd/gregale/templates.Names so the CLI
// and the dashboard agree on the list without sharing the embed FS.
//
// Why an HTTP endpoint instead of importing cmd/gregale/templates
// from pkg/dashboard: cmd/gregale is a main package — pkg/dashboard
// can't import it. The CLI's runtime validator already reads
// templates.Exists → templates.Names locally; a server endpoint keeps
// the dashboard and the CLI in sync without a refactor (a divergent
// release would show different template lists — the deploy doc notes
// the pairing requirement).
//
// The endpoint is cookie-session-authenticated (dashboardChain) — same
// gate the rest of the dashboard surface uses. No API-key auth; this
// is a customer-facing surface, not an automation hook.
package apidserver

import (
	"bytes"
	"io/fs"
	"net/http"
	"slices"
	"sort"
	"strconv"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/capgate"
	"github.com/onebox-faas/faas/pkg/dashboard/views"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// templateView is the wire shape — one row in the response. Kept
// separate from views.AppsNewTemplateView so the API shape is not
// tied to a dashboard-local render struct.
type templateView struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	// Deploy is set on a starter the console deploys when the app is
	// created (ADR-20261206162856); absent, the starter keeps the CLI step.
	Deploy *templateDeploy `json:"deploy,omitempty"`
}

// templateDeploy is how the console deploys a one-click starter: upload
// GET /v1/templates/{name}/archive, with the runtime and handler for a
// function starter.
type templateDeploy struct {
	Type    string `json:"type"`
	Runtime string `json:"runtime,omitempty"`
	Handler string `json:"handler,omitempty"`
}

// templateDescription returns the one-line customer-facing blurb for
// each template name. Mirrors the README in
// cmd/gregale/templates/<name>/README.md so the wizard copy matches
// the per-template docs. Unknown names return "" — the wizard filters
// these out of the <select>.
func templateDescription(name string) string {
	switch name {
	case "flags-node":
		return "Node.js app that checks a feature flag per customer and tracks an event — no dependencies"
	case "auth":
		return "Application Auth for your users on your own Postgres — create it with gregale auth create"
	case "durable-entity-node":
		return "Node.js durable entity with local development, typed clients and object-storage-backed state"
	case "hello-node":
		return "minimal Node.js HTTP server — first-touch smoke test"
	case "hello-python":
		return "minimal Python 3.12 HTTP server — first-touch smoke test"
	case "hello-go":
		return "minimal Go HTTP server — first-touch smoke test"
	case templates.PrivateNode:
		return "internal Node.js HTTP server with no public URL — fits the Free plan"
	case "cron-example":
		return "scheduled cron job worker — fires every minute"
	case "function-node", "function-node24":
		return "Node.js function runtime — customise the handler"
	case "function-python", "function-python313":
		return "Python function runtime — customise the handler"
	case "function-go":
		return "Go function runtime — customise the handler"
	case "function-rust":
		return "Rust function on the binary runtime — static executable built from a Dockerfile"
	case "s3-uploader":
		return "S3-compatible PUT/GET adapter — bring your own bucket"
	case "object-storage-node":
		return "Node.js app with managed object storage, scoped compute credentials and safe secret reload"
	case "object-storage-python":
		return "Python app with managed object storage, private file transfers and safe credential reload"
	case "slack-bot":
		return "Slack slash-command handler — bring your own tokens"
	case "rest-api-postgres":
		return "Postgres-backed REST API — bring your own connection string"
	case "rest-api-postgres-python":
		return "Python REST API with managed Postgres, separate migration credentials and verified TLS"
	case "data-api":
		return "Schema-generated Postgres REST API with JWT authentication and row-level security"
	case "data-api-starter":
		return "Versioned Data API migrations, a typed client, two-user RLS checks and application CI"
	case "data-api-teams":
		return "Tenant-aware team orders with typed clients, guarded workflows and a support dashboard"
	case "data-api-support-console":
		return "OIDC-authenticated customer support with scoped data, audit history and approved case actions"
	case "customer-platform":
		return "Node.js customer platform with tenant authentication and Postgres data isolation"
	case "mcp-node":
		return "stateless MCP tool server with streaming and optional external OAuth"
	case "mcp-node-tasks":
		return "stateless Node MCP server with external OAuth and encrypted durable Tasks"
	case "mcp-go":
		return "stateless Go MCP tool server with streaming and optional external OAuth"
	case "mcp-go-tasks":
		return "stateless Go MCP server with external OAuth and encrypted durable Tasks"
	case "mcp-python":
		return "stateless Python MCP tool server with streaming and optional external OAuth"
	case "mcp-python-tasks":
		return "stateless Python MCP server with external OAuth and encrypted durable Tasks"
	case "cron-worker":
		return "scheduled job worker with retries — bring your own schedule"
	case "webhook-receiver":
		return "signed webhook receiver — bring your own upstream"
	case "event-worker":
		return "event-triggered worker — subscribe to routed events"
	case "queue-worker":
		return "push queue worker with queue-depth autoscaling and retries"
	case "ai-chat":
		return "OpenAI-compatible chat scaffold — bring your own key"
	case "web-watch":
		return "MCP tools for scheduled web and search checks with a change history in Postgres"
	case "web-agent":
		return "AI agent for your website — a script tag, a chat page and your own tools"
	case "secret-reload-node":
		return "Node.js/Postgres reference app — safely reload and ACK rotated secrets"
	case "customer-operation-export":
		return "Customer export app with HTTP Operations progress, delivery, and private artifact results"
	case "customer-operation-job-export":
		return "Customer export app backed by native Jobs and durable Operations"
	case "customer-operation-workflow-export":
		return "Customer export app backed by durable workflows and Operations recovery"
	}
	return ""
}

// listTemplates is GET /v1/templates. Returns every template name
// in templates.Names, plus its category (templates.CategoryFor) and
// description (templateDescription). Ordered by CategoryOrder then
// alphabetically inside each category so the wizard's <select>
// groups "hello" before "function" before "stateless-contract"
// before "ai" — the same order docs.gregale.dev/templates uses.
//
// Cookie-session-authenticated. API-key auth would surface the
// catalog to automation that has no business browsing templates,
// so the gate stays dashboard-only.
func (s *server) listTemplates(w http.ResponseWriter, r *http.Request) {
	const op = "listTemplates"

	acct, ok := AccountFrom(r.Context())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "sign in to list templates"))
		return
	}
	_ = op
	writeJSON(w, http.StatusOK, s.templateRows(flagSubject(r, acct)))
}

// templateRows lists the catalog templates for subject, ordered by category
// then name. A template whose gregale.yaml declares a capability that is not
// released to the subject is left out: deploying it would answer 403
// capability_not_released (the events preview's event-worker starter).
func (s *server) templateRows(subject platformflags.Subject) []templateView {
	rows := make([]templateView, 0, len(templates.Names))
	oneClick := s.platformFlagFor(platformflags.OneClickStarters, subject)
	for _, name := range templates.ListedNames() {
		cat := templates.CategoryFor(name)
		desc := templateDescription(name)
		if cat == "" || desc == "" {
			// Defensive: a template added to embed.FS but not
			// wired into CategoryFor or templateDescription would
			// 500 the dropdown. Skip it; the wizard renders the
			// remaining templates cleanly.
			continue
		}
		if !s.templateReleased(name, subject) {
			continue
		}
		rows = append(rows, templateView{
			Name:        name,
			Category:    cat,
			Description: desc,
			Deploy:      oneClickDeploy(name, oneClick),
		})
	}
	// Stable sort by category order, then name. The category
	// ordinal matches the docs taxonomy.
	catOrder := map[string]int{}
	for i, c := range templates.CategoryOrder {
		catOrder[c] = i
	}
	sort.SliceStable(rows, func(i, j int) bool {
		oi, oj := catOrder[rows[i].Category], catOrder[rows[j].Category]
		if oi != oj {
			return oi < oj
		}
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// oneClickDeploy is the row's deploy hint, or nil when the flag is off for the
// subject or the starter needs setup first.
func oneClickDeploy(name string, released bool) *templateDeploy {
	deploy, ok := templates.OneClickDeploy(name)
	if !released || !ok {
		return nil
	}
	if deploy.Function() {
		return &templateDeploy{Type: "function", Runtime: deploy.Runtime, Handler: deploy.Handler}
	}
	return &templateDeploy{Type: "app"}
}

// templateArchive is GET /v1/templates/{name}/archive: the tar.gz
// `gregale deploy --template` uploads, for the console to upload the same way
// (ADR-20261206162856). Only a listed one-click starter released to the
// account is served; anything else is 404, so the route does not say which
// templates exist or that the flag is off.
func (s *server) templateArchive(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized,
			"Unauthorized", "sign in to download a starter"))
		return
	}
	name := r.PathValue("name")
	subject := flagSubject(r, acct)
	if !s.oneClickServable(name, subject) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Starter not found", "no one-click starter is named "+strconv.Quote(name)))
		return
	}
	var archive bytes.Buffer
	if err := templates.WriteTarGz(name, &archive); err != nil {
		s.log.ErrorContext(r.Context(), "template archive", "template", name, "err", err)
		api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, api.CodeInternal,
			"Internal error", "the starter archive could not be built"))
		return
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.tar.gz"`)
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Length", strconv.Itoa(archive.Len()))
	_, _ = w.Write(archive.Bytes())
}

// oneClickServable reports a listed, released one-click starter with the
// flag on for subject.
func (s *server) oneClickServable(name string, subject platformflags.Subject) bool {
	if _, ok := templates.OneClickDeploy(name); !ok {
		return false
	}
	if !slices.Contains(templates.ListedNames(), name) {
		return false
	}
	return s.platformFlagFor(platformflags.OneClickStarters, subject) && s.templateReleased(name, subject)
}

// templateReleased reports whether every capability a template's gregale.yaml
// declares is released to subject. A template without a readable manifest
// declares nothing; without a gate (unit tests) every template is released.
func (s *server) templateReleased(name string, subject platformflags.Subject) bool {
	if s.capGate == nil {
		return true
	}
	raw, err := fs.ReadFile(templates.FS, name+"/gregale.yaml")
	if err != nil {
		return true
	}
	manifest, err := gregalemanifest.ParseBytes(raw)
	if err != nil {
		return true
	}
	_, _, refused := s.capGate.RefusedSetting(capgate.ManifestSettings(manifest), subject)
	return !refused
}

// projectAppsNewTemplates converts the wire templateView slice into
// the dashboard-local views.AppsNewTemplateView so the template can
// stay a pure renderer. Same rows as /v1/templates returns; the
// dashboard never recomputes descriptions / categories client-side.
func projectAppsNewTemplates(wire []templateView) []views.AppsNewTemplateView {
	out := make([]views.AppsNewTemplateView, 0, len(wire))
	for _, t := range wire {
		out = append(out, views.AppsNewTemplateView{
			Name:        t.Name,
			Category:    t.Category,
			Description: t.Description,
		})
	}
	return out
}
