package sandboxes

// Browser profiles (ADR-20261128180713 §2): browser_profile at create, and
// GET/DELETE /v1/browser-profiles. A profile is created the first time a
// session names it; agentd's sweep deletes one apid was asked to delete
// once no live session holds it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// ProfileStore lists and deletes browser profiles; *agentstore.Store
// implements it.
type ProfileStore interface {
	BrowserProfiles(ctx context.Context, accountID string, limit int) ([]agentstore.BrowserProfile, error)
	DeleteBrowserProfile(ctx context.Context, accountID, name string) error
}

// browserProfilesListMax bounds one listing: Scale's
// SandboxBrowserProfilesMax.
var browserProfilesListMax = api.SandboxBrowserProfilesMax[len(api.SandboxBrowserProfilesMax)-1]

// validBrowserProfile admits browser_profile for a browser session within
// the plan, where the operator turned profiles on. It runs after
// validBrowser.
func (h *Handler) validBrowserProfile(ctx context.Context, acct state.Account, a *agentstore.SandboxAdmission, in *api.SandboxBrowserProfileRef) *api.Problem {
	if in == nil {
		return nil
	}
	mode := in.Mode
	if mode == "" {
		mode = api.SandboxBrowserProfileReadWrite
	}
	max := api.SandboxBrowserProfilesMax[acct.Plan.PlanIndex()]
	switch {
	case !h.BrowserProfiles:
		return api.ErrSandboxUnsupported("browser_profile", "browser profiles are not available on this platform yet")
	case !a.Browser:
		return api.ErrValidation("browser_profile goes with browser: true")
	case max < 1 && in.Org == "":
		return api.ErrAgentLimit(acct.Plan, "SandboxBrowserProfilesMax", 0, 1)
	case !agentstore.ValidBrowserProfileName(in.Name):
		return api.ErrValidation("browser_profile.name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit")
	case mode != api.SandboxBrowserProfileReadWrite && mode != api.SandboxBrowserProfileReadOnly:
		return api.ErrValidation("browser_profile.mode must be read_write or read_only")
	}
	claim := &agentstore.BrowserProfileClaim{Name: in.Name, Mode: mode, Max: max}
	if in.Org != "" {
		if prob := h.orgBrowserProfileClaim(ctx, acct, claim, in.Org); prob != nil {
			return prob
		}
	}
	a.BrowserProfile = claim
	return nil
}

// browserProfileProblem answers a profile a session could not hold, in
// its kind's terms: a browser or a desktop profile (ADR-20261124075005
// amendment 10).
func browserProfileProblem(err error) *api.Problem {
	code, what := api.CodeBrowserProfileInUse, "browser profile"
	var pe *agentstore.ProfileError
	if errors.As(err, &pe) && pe.Kind == agentstore.ProfileKindDesktop {
		code, what = api.CodeDesktopProfileInUse, "desktop profile"
	}
	title := strings.ToUpper(what[:1]) + what[1:]
	var inUse *agentstore.BrowserProfileInUseError
	var other *agentstore.ProfileKindError
	switch {
	case errors.As(err, &inUse):
		return api.NewProblem(http.StatusConflict, code, title+" in use",
			fmt.Sprintf("session %s holds the %s; close it first, or hold the profile read_only", inUse.SessionID, what))
	case errors.As(err, &other):
		return api.NewProblem(http.StatusConflict, code, "Profile name taken",
			fmt.Sprintf("the name is the account's %s profile; browser and desktop profiles share names, so use another", other.Kind))
	}
	return api.NewProblem(http.StatusConflict, code, title+" being deleted",
		fmt.Sprintf("the %s is being deleted; use another name", what))
}

func (h *Handler) profileStore(w http.ResponseWriter) (ProfileStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.BrowserProfiles {
		api.WriteProblem(w, api.ErrSandboxUnsupported("browser_profile", "browser profiles are not available on this platform yet"))
		return nil, false
	}
	store, ok := h.Store.(ProfileStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("browser profiles are unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

// ListBrowserProfiles handles GET /v1/browser-profiles.
func (h *Handler) ListBrowserProfiles(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.profileStore(w)
	if !ok {
		return
	}
	rows, err := store.BrowserProfiles(r.Context(), acct.ID, browserProfilesListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.browser_profile.list", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, browserProfileList(rows))
}

func browserProfileList(rows []agentstore.BrowserProfile) api.SandboxBrowserProfileList {
	out := api.SandboxBrowserProfileList{Items: make([]api.SandboxBrowserProfile, 0, len(rows))}
	for _, p := range rows {
		out.Items = append(out.Items, browserProfileView(p))
	}
	return out
}

func browserProfileView(p agentstore.BrowserProfile) api.SandboxBrowserProfile {
	view := api.SandboxBrowserProfile{Name: p.Name, Bytes: p.Bytes, Generation: p.Generation, CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt, LastUsedAt: p.LastUsedAt, InUseBy: p.InUseBy}
	if !p.ExpiresAt.IsZero() {
		view.ExpiresAt = &p.ExpiresAt
	}
	return view
}

// DeleteBrowserProfile handles DELETE /v1/browser-profiles/{name}: one no
// live session holds. Its archives go with agentd's next sweep.
func (h *Handler) DeleteBrowserProfile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.profileStore(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	switch err := store.DeleteBrowserProfile(r.Context(), acct.ID, name); {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeBrowserProfileNotFound, "Browser profile not found",
			"the account has no such browser profile"))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.browser_profile.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.browser_profile.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}
