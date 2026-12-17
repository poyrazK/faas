// adr: 20261215203446
package toolregistry

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/session"
	"github.com/onebox-faas/faas/pkg/toolgrant"
)

//go:embed hosted_review.html
var reviewHTML string

var reviewPage = template.Must(template.New("review").Parse(reviewHTML))

const reviewCookie = "agent_mcp_review_csrf"

type reviewSummary struct {
	ID, App, Tool, Expires string
}

type reviewView struct {
	reviewSummary
	Status, Digest, CSRF, Action string
	Pending                      []reviewSummary
}

func summarizeAction(p proposal) reviewSummary {
	return reviewSummary{ID: p.ID, App: p.App, Tool: p.Name, Expires: p.ExpiresAt.UTC().Format(time.RFC3339)}
}

// Escape non-ASCII including bidi formatting characters in untrusted JSON.
// Show the full payload. A truncated argument is never an approval target.
func reviewJSON(p proposal) string {
	data, _ := json.MarshalIndent(map[string]any{"app": p.App, "endpoint": p.Thread.Endpoint, "thread": p.Thread.ThreadID,
		"oauth_connection": p.Connection, "issuer": p.Issuer, "resource": p.Resource, "scopes": p.Scopes,
		"tool": p.Name, "arguments": p.Arguments, "tool_sha256": p.ToolDigest, "binding_sha256": p.Binding}, "", "  ")
	var out strings.Builder
	for _, r := range string(data) {
		if r < 127 {
			out.WriteRune(r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&out, "\\u%04x", u)
		}
	}
	return out.String()
}

// Review is mounted only behind the dashboard session and fresh sign-in checks.
func (h *HostedMCP) Review(w http.ResponseWriter, r *http.Request, account string, sessions *session.Manager) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	if !toolgrant.ValidID(account) || sessions == nil {
		http.NotFound(w, r)
		return
	}
	var v reviewView
	v.ID = r.PathValue("id")
	var err error
	switch {
	case v.ID == "" && r.Method == http.MethodGet:
		var rows []mcpdb.AgentMcpAction
		rows, err = h.q.Pending(r.Context(), h.pool, mcpdb.PendingParams{AccountID: uuid.MustParse(account), Limit: api.AgentInputsPendingPerAccount})
		for _, row := range rows {
			p, openErr := h.decode(r.Context(), row)
			if openErr != nil {
				v.Pending = append(v.Pending, reviewSummary{ID: row.ID.String()})
				continue
			}
			v.Pending = append(v.Pending, summarizeAction(p))
		}
	case !toolgrant.ValidID(v.ID):
		http.NotFound(w, r)
		return
	case r.Method == http.MethodPost:
		h.submitReview(w, r, account, v.ID, sessions)
		return
	default:
		err = h.loadReview(w, r, account, sessions, &v)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = reviewPage.Execute(w, v)
}

func (h *HostedMCP) loadReview(w http.ResponseWriter, r *http.Request, account string, sessions *session.Manager, v *reviewView) error {
	row, err := h.q.Action(r.Context(), h.pool, mcpdb.ActionParams{AccountID: uuid.MustParse(account), ID: uuid.MustParse(v.ID)})
	if err != nil {
		return err
	}
	p, err := h.decode(r.Context(), row)
	if err != nil {
		return err
	}
	v.Action = reviewJSON(p)
	v.Digest = row.RequestSha256
	v.Status = actionStatus(row)
	v.reviewSummary = summarizeAction(p)
	if v.Status != "pending" {
		return nil
	}
	token, err := middleware.IssueForAuthenticatedNamed(sessions, "agent-mcp:"+v.ID+":"+v.Digest, account, reviewCookie)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: reviewCookie, Value: token, Path: agentmcp.ReviewPath + "/" + v.ID, HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode, MaxAge: int(middleware.DefaultCSRFTTL / time.Second)})
	v.CSRF = token
	return nil
}

func (h *HostedMCP) submitReview(w http.ResponseWriter, r *http.Request, account, id string, sessions *session.Manager) {
	r.Body = http.MaxBytesReader(w, r.Body, api.ToolOAuthConnectionIntentMaxBytes)
	if r.ParseForm() != nil || len(r.PostForm["digest"]) != 1 || len(r.PostForm["decision"]) != 1 || len(r.PostForm[middleware.FormFieldName]) != 1 {
		http.Error(w, "Invalid decision", http.StatusBadRequest)
		return
	}
	digest := r.PostForm.Get("digest")
	if middleware.VerifyAuthenticatedNamed(sessions, r, "agent-mcp:"+id+":"+digest, account, reviewCookie) != nil {
		http.Error(w, "Reload this review before deciding.", http.StatusForbidden)
		return
	}
	if err := h.decide(r.Context(), account, id, digest, r.PostForm.Get("decision")); err != nil {
		http.Error(w, "Could not confirm the decision. Reload the receipt before taking any further action.", http.StatusConflict)
		return
	}
	http.Redirect(w, r, agentmcp.ReviewPath+"/"+id, http.StatusSeeOther)
}
