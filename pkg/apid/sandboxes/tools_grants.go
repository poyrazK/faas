package sandboxes

// adr: 20261218142233 §7 — grants. A tool is private to its owner until the
// owner grants it to another account (by email) or an org (by slug), for a
// version range, a daily call cap and an expiry. A grantee calls it as
// OWNER.TOOL, OWNER the owner's handle (the slug of the owner's personal
// org); the call runs in, and is billed to, the owner's account, and the
// grantee reads only its own calls.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ToolAccountStore resolves the accounts and orgs grants name, and the
// handles granted tools are called by. state.Store satisfies it.
type ToolAccountStore interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	AccountByEmail(ctx context.Context, email string) (state.Account, error)
	OrgBySlug(ctx context.Context, slug string) (state.Org, error)
	OrgByPersonalAccount(ctx context.Context, accountID string) (state.Org, error)
	ListOrgsForAccount(ctx context.Context, accountID string) ([]state.Org, error)
}

// ToolGrantStore is the grant half of the tool store.
type ToolGrantStore interface {
	GrantSandboxTool(ctx context.Context, a agentstore.SandboxToolGrantCreate) (agentstore.SandboxToolGrant, error)
	SandboxToolGrants(ctx context.Context, toolID string) ([]agentstore.SandboxToolGrant, error)
	RevokeSandboxToolGrant(ctx context.Context, accountID, toolID, id string) error
	GrantedSandboxTools(ctx context.Context, callerID string, orgIDs []string) ([]agentstore.SandboxToolGrant, error)
	BindSandboxToolGrant(ctx context.Context, id, pendingID, accountID string) error
}

// grants returns the tool store when grants are on for acct, or writes
// sandbox_unsupported.
func (h *Handler) grants(w http.ResponseWriter, acct state.Account) (ToolStore, ToolGrantStore, bool) {
	store, ok := h.tools(w, acct)
	if !ok {
		return nil, nil, false
	}
	gs, ok := store.(ToolGrantStore)
	if !ok || h.ToolAccounts == nil {
		api.WriteProblem(w, api.ErrSandboxUnsupported("tool", "sandbox tool grants are not available on this platform yet"))
		return nil, nil, false
	}
	return store, gs, true
}

// GrantTool handles POST /v1/sandbox-tools/{name}/grants.
func (h *Handler) GrantTool(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, gs, ok := h.grants(w, acct)
	if !ok {
		return
	}
	var body api.GrantSandboxToolRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, 4<<10) {
		return
	}
	idx := acct.Plan.PlanIndex()
	if api.SandboxToolGrantsMax[idx] == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxToolGrantsMax", 0, 1))
		return
	}
	prob := grantRequestProblem(body)
	if prob == nil {
		prob = approvedTermsProblem(r, body.Terms())
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name := r.PathValue("name")
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.grant", name, err))
		return
	}
	g, prob := h.grantee(r.Context(), acct, body.Grantee)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	days := body.ExpiresInDays
	if days == 0 {
		days = api.SandboxToolGrantDaysDefault
	}
	g.ToolID, g.AccountID, g.MinVersion, g.MaxVersion, g.CallsPerDay = tool.ID, acct.ID, max(body.MinVersion, 1), body.MaxVersion, body.CallsPerDay
	g.ExpiresAt, g.PriceMillicents = h.now().Add(time.Duration(days)*24*time.Hour), body.PriceMillicents
	create := agentstore.SandboxToolGrantCreate{SandboxToolGrant: g, GrantsMax: api.SandboxToolGrantsMax[idx]}
	if g.GranteeKind == api.SandboxToolGranteeAccount {
		create.PendingID = agentstore.SandboxToolGrantPendingID(g.GranteeLabel)
	}
	out, err := gs.GrantSandboxTool(r.Context(), create)
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.grant", name, err))
		return
	}
	h.auditGrant(r.Context(), "sandbox.tool.granted", acct.ID, name, out)
	httpkit.WriteJSON(w, http.StatusCreated, grantView(out))
}

// approvedTermsProblem refuses a billing request whose URL names other terms
// than its body, or an agent's that names none: the person who approves an
// agent's request sees only the URL.
func approvedTermsProblem(r *http.Request, terms url.Values) *api.Problem {
	_, key, _ := middleware.AccountFromContext(r)
	agent := key != nil && middleware.ProjectLimitable(*key)
	if r.URL.RawQuery == "" && !agent {
		return nil
	}
	if r.URL.Query().Encode() == terms.Encode() {
		return nil
	}
	return api.ErrValidation("repeat the request's terms as query parameters, equal to the body, so the person who approves an agent's request sees them: ?" +
		terms.Encode())
}

func grantRequestProblem(body api.GrantSandboxToolRequest) *api.Problem {
	switch {
	case strings.TrimSpace(body.Grantee) == "":
		return api.ErrValidation("grantee is required: an account's email or an org's slug")
	case body.MinVersion < 0 || body.MaxVersion < 0 || body.MaxVersion > 0 && body.MaxVersion < max(body.MinVersion, 1):
		return api.ErrValidation("min_version and max_version must be versions from 1, max_version not below min_version")
	case body.CallsPerDay < 1 || body.CallsPerDay > api.SandboxToolGrantCallsPerDayMax:
		return api.ErrValidation(fmt.Sprintf("calls_per_day must be 1 to %d: the owner pays for every call", api.SandboxToolGrantCallsPerDayMax))
	case body.ExpiresInDays < 0 || body.ExpiresInDays > api.SandboxToolGrantDaysMax:
		return api.ErrValidation(fmt.Sprintf("expires_in_days must be 1 to %d", api.SandboxToolGrantDaysMax))
	case body.PriceMillicents != nil:
		return toolPriceProblem(*body.PriceMillicents)
	}
	return nil
}

// grantee resolves ref: an email names an account, anything else an org.
// A grant to an email answers the same whether an account has it or not
// (ADR-20261218142233 §7): one no account has proved is pending under the
// email's pending id and bound to the account that proves it, on its first
// use.
func (h *Handler) grantee(ctx context.Context, acct state.Account, ref string) (agentstore.SandboxToolGrant, *api.Problem) {
	ref = strings.TrimSpace(ref)
	if strings.Contains(ref, "@") {
		email := strings.ToLower(ref)
		if len(email) > 320 || !utf8.ValidString(email) || strings.ContainsAny(email, " \t\r\n\x00") {
			return agentstore.SandboxToolGrant{}, api.ErrValidation("grantee must be an email or an org slug")
		}
		if strings.EqualFold(email, acct.Email) {
			return agentstore.SandboxToolGrant{}, api.ErrValidation("an account can already call its own tools")
		}
		g := agentstore.SandboxToolGrant{GranteeKind: api.SandboxToolGranteeAccount, GranteeID: agentstore.SandboxToolGrantPendingID(email),
			GranteeLabel: email}
		a, err := h.ToolAccounts.AccountByEmail(ctx, email)
		switch {
		case err != nil && !errors.Is(err, state.ErrNotFound):
			return agentstore.SandboxToolGrant{}, h.problem(acct, "sandbox.tool.grant", err)
		case err == nil && a.ID == acct.ID:
			return agentstore.SandboxToolGrant{}, api.ErrValidation("an account can already call its own tools")
		case err == nil && a.EmailVerifiedAt != nil:
			g.GranteeID = a.ID
		}
		return g, nil
	}
	notFound := api.NewProblem(http.StatusNotFound, api.CodeSandboxToolGranteeNotFound, "Grantee not found",
		fmt.Sprintf("no org has the slug %q", ref))
	o, err := h.ToolAccounts.OrgBySlug(ctx, ref)
	if errors.Is(err, state.ErrNotFound) || err == nil && (o.DeletedPending || o.Status == state.OrgStatusDeletedPending) {
		return agentstore.SandboxToolGrant{}, notFound
	}
	if err != nil {
		return agentstore.SandboxToolGrant{}, h.problem(acct, "sandbox.tool.grant", err)
	}
	return agentstore.SandboxToolGrant{GranteeKind: api.SandboxToolGranteeOrg, GranteeID: o.ID, GranteeLabel: o.Slug}, nil
}

// ListToolGrants handles GET /v1/sandbox-tools/{name}/grants.
func (h *Handler) ListToolGrants(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, gs, ok := h.grants(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	var grants []agentstore.SandboxToolGrant
	if err == nil {
		grants, err = gs.SandboxToolGrants(r.Context(), tool.ID)
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.grant.list", name, err))
		return
	}
	out := api.ListSandboxToolGrantsResponse{Grants: make([]api.SandboxToolGrant, 0, len(grants))}
	for _, g := range grants {
		out.Grants = append(out.Grants, grantView(g))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// RevokeToolGrant handles DELETE /v1/sandbox-tools/{name}/grants/{id}.
// Calls the grant already queued still run.
func (h *Handler) RevokeToolGrant(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, gs, ok := h.grants(w, acct)
	if !ok {
		return
	}
	name := r.PathValue("name")
	tool, _, err := h.toolVersions(r.Context(), store, acct.ID, name, 0)
	if err == nil {
		err = gs.RevokeSandboxToolGrant(r.Context(), acct.ID, tool.ID, r.PathValue("id"))
	}
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxToolNotFound, "Sandbox tool grant not found",
			fmt.Sprintf("tool %q has no live grant %q", name, r.PathValue("id"))))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.grant.revoke", name, err))
		return
	}
	h.auditGrant(r.Context(), "sandbox.tool.grant.revoked", acct.ID, name, agentstore.SandboxToolGrant{ID: r.PathValue("id")})
	w.WriteHeader(http.StatusNoContent)
}

// ListGrantedTools handles GET /v1/sandbox-tools-granted: other accounts'
// tools the caller may call, with the newest ready version each grant
// covers.
func (h *Handler) ListGrantedTools(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, _, ok := h.grants(w, acct)
	if !ok {
		return
	}
	granted, err := h.grantedTools(r.Context(), store, acct)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.tool.granted", err))
		return
	}
	out := api.ListGrantedSandboxToolsResponse{Tools: make([]api.GrantedSandboxTool, 0, len(granted))}
	handles := map[string]string{}
	for _, g := range granted {
		owner, ok := handles[g.AccountID]
		if !ok {
			owner = h.toolOwnerHandle(r.Context(), g.AccountID)
			handles[g.AccountID] = owner
		}
		if owner == "" {
			continue
		}
		t := api.GrantedSandboxTool{Name: owner + "." + g.ToolName, Owner: owner, Tool: g.ToolName, GrantID: g.ID,
			MinVersion: g.MinVersion, MaxVersion: g.MaxVersion, CallsPerDay: g.CallsPerDay, ExpiresAt: g.ExpiresAt}
		if v, ok := h.grantedVersion(r.Context(), store, g, 0); ok {
			t.Version, t.Description, t.InputSchema, t.OutputSchema = v.N, v.Description, v.InputSchema, v.OutputSchema
			t.PriceMillicents = g.Price(v.PriceMillicents)
		}
		out.Tools = append(out.Tools, t)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// grantedTools lists the live grants to acct and to its orgs, one per
// tool: a grant to the account before one to an org.
func (h *Handler) grantedTools(ctx context.Context, store ToolStore, acct state.Account) ([]agentstore.SandboxToolGrant, error) {
	gs, _ := store.(ToolGrantStore)
	orgs, err := h.ToolAccounts.ListOrgsForAccount(ctx, acct.ID)
	if err != nil {
		return nil, fmt.Errorf("list orgs: %w", err)
	}
	ids := make([]string, 0, len(orgs))
	for _, o := range orgs {
		ids = append(ids, o.ID)
	}
	pending := ""
	if acct.EmailVerifiedAt != nil && acct.Email != "" {
		// Grants to the email made before the account proved it.
		pending = agentstore.SandboxToolGrantPendingID(acct.Email)
		ids = append(ids, pending)
	}
	all, err := gs.GrantedSandboxTools(ctx, acct.ID, ids)
	if err != nil {
		return nil, err
	}
	seen := map[string]int{}
	out := make([]agentstore.SandboxToolGrant, 0, len(all))
	for _, g := range all {
		if pending != "" && g.GranteeID == pending {
			// Bound before use, so its calls and charges name the account.
			// One that cannot be bound (the account already has its own
			// grant of the tool) is skipped.
			if err := gs.BindSandboxToolGrant(ctx, g.ID, pending, acct.ID); err != nil {
				continue
			}
			g.GranteeID = acct.ID
		}
		i, dup := seen[g.ToolID]
		switch {
		case !dup:
			seen[g.ToolID] = len(out)
			out = append(out, g)
		case g.GranteeKind == api.SandboxToolGranteeAccount && out[i].GranteeKind != api.SandboxToolGranteeAccount:
			out[i] = g
		}
	}
	return out, nil
}

// grantedVersion is the version a call under g runs: version n when g
// covers it, or the newest ready one g covers.
func (h *Handler) grantedVersion(ctx context.Context, store ToolStore, g agentstore.SandboxToolGrant, n int) (agentstore.SandboxToolVersion, bool) {
	versions, err := store.SandboxToolVersions(ctx, g.ToolID, n)
	if err != nil {
		return agentstore.SandboxToolVersion{}, false
	}
	now := h.now()
	for _, v := range versions {
		if v.State == api.SandboxToolReady && g.Covers(v.N, now) {
			return v, true
		}
	}
	return agentstore.SandboxToolVersion{}, false
}

// toolOwnerHandle is the handle accountID's tools are granted under: its
// personal org's slug; empty when it has none.
func (h *Handler) toolOwnerHandle(ctx context.Context, accountID string) string {
	o, err := h.ToolAccounts.OrgByPersonalAccount(ctx, accountID)
	if err != nil {
		return ""
	}
	return o.Slug
}

// toolOwner resolves a handle to the account whose personal org it names.
func (h *Handler) toolOwner(ctx context.Context, handle string) (state.Account, error) {
	o, err := h.ToolAccounts.OrgBySlug(ctx, handle)
	if err != nil {
		return state.Account{}, err
	}
	if !o.Personal || o.PersonalOwnerAccountID == nil {
		return state.Account{}, agentstore.ErrNotFound
	}
	return h.ToolAccounts.AccountByID(ctx, *o.PersonalOwnerAccountID)
}

// grantedCall resolves OWNER.TOOL for a call by acct: the owner, the grant
// and the version the call runs.
func (h *Handler) grantedCall(ctx context.Context, store ToolStore, acct state.Account, name string,
	n int) (state.Account, agentstore.SandboxToolGrant, agentstore.SandboxToolVersion, *api.Problem) {
	none := func(p *api.Problem) (state.Account, agentstore.SandboxToolGrant, agentstore.SandboxToolVersion, *api.Problem) {
		return state.Account{}, agentstore.SandboxToolGrant{}, agentstore.SandboxToolVersion{}, p
	}
	if _, ok := store.(ToolGrantStore); !ok || h.ToolAccounts == nil {
		return none(h.toolProblem(acct, "sandbox.tool.call", name, agentstore.ErrNotFound))
	}
	if n < 0 {
		return none(api.ErrValidation("version must be a number from 1"))
	}
	handle, toolName := api.SplitSandboxToolName(name)
	owner, err := h.toolOwner(ctx, handle)
	if err != nil && !errors.Is(err, state.ErrNotFound) && !errors.Is(err, agentstore.ErrNotFound) {
		return none(h.problem(acct, "sandbox.tool.call", err))
	}
	var grant agentstore.SandboxToolGrant
	if err == nil {
		granted, gerr := h.grantedTools(ctx, store, acct)
		if gerr != nil {
			return none(h.problem(acct, "sandbox.tool.call", gerr))
		}
		for _, g := range granted {
			if g.AccountID == owner.ID && g.ToolName == toolName {
				grant = g
			}
		}
	}
	if grant.ID == "" {
		return none(api.NewProblem(http.StatusNotFound, api.CodeSandboxToolNotFound, "Sandbox tool not found",
			fmt.Sprintf("no live grant lets this account call %q", name)))
	}
	v, ok := h.grantedVersion(ctx, store, grant, n)
	if !ok {
		why := "no ready version its grant covers"
		if n > 0 {
			why = fmt.Sprintf("version %d is not ready or not in its grant (versions %s)", n, grantRange(grant))
		}
		return none(toolNotReady(name, why))
	}
	return owner, grant, v, nil
}

func grantRange(g agentstore.SandboxToolGrant) string {
	if g.MaxVersion == 0 {
		return fmt.Sprintf("%d and later", g.MinVersion)
	}
	return fmt.Sprintf("%d to %d", g.MinVersion, g.MaxVersion)
}

func grantView(g agentstore.SandboxToolGrant) api.SandboxToolGrant {
	return api.SandboxToolGrant{ID: g.ID, Tool: g.ToolName, Grantee: api.SandboxToolGrantee{Kind: g.GranteeKind, Label: g.GranteeLabel},
		MinVersion: g.MinVersion, MaxVersion: g.MaxVersion, CallsPerDay: g.CallsPerDay, PriceMillicents: g.PriceMillicents,
		ExpiresAt: g.ExpiresAt, CreatedAt: g.CreatedAt}
}

func (h *Handler) auditGrant(ctx context.Context, action, accountID, name string, g agentstore.SandboxToolGrant) {
	if h.Audit == nil {
		return
	}
	fields := map[string]any{"tool": name, "grant_id": g.ID}
	if g.GranteeKind != "" {
		fields["grantee_kind"], fields["grantee"], fields["calls_per_day"] = g.GranteeKind, g.GranteeLabel, g.CallsPerDay
		fields["min_version"], fields["max_version"], fields["expires_at"] = g.MinVersion, g.MaxVersion, g.ExpiresAt
		if g.PriceMillicents != nil {
			fields["price_millicents"] = *g.PriceMillicents
		}
	}
	h.Audit(ctx, action, accountID, fields)
}
