package sandboxes

// Desktop profiles (ADR-20261124075005 amendment 10): desktop_profile at
// create and GET/DELETE /v1/desktop-profiles. A desktop profile is a
// desktop user's home, kept like a browser profile: rows of the same table
// with kind desktop, the same one-writer rule, saves, sealing and sweeps.

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// DesktopProfileStore lists and deletes profiles of a kind;
// *agentstore.Store implements it.
type DesktopProfileStore interface {
	Profiles(ctx context.Context, accountID, kind string, limit int) ([]agentstore.BrowserProfile, error)
	DeleteProfile(ctx context.Context, accountID, kind, name string) error
}

// desktopProfilesListMax bounds one listing: Scale's
// SandboxDesktopProfilesMax.
var desktopProfilesListMax = api.SandboxDesktopProfilesMax[len(api.SandboxDesktopProfilesMax)-1]

// validDesktopProfile admits desktop_profile for a preset desktop session
// within the plan, where the operator turned desktop profiles on. It runs
// after validDesktop and validBrowserProfile.
func (h *Handler) validDesktopProfile(acct state.Account, a *agentstore.SandboxAdmission, in *api.SandboxBrowserProfileRef, desktop bool) *api.Problem {
	if in == nil {
		return nil
	}
	mode := in.Mode
	if mode == "" {
		mode = api.SandboxBrowserProfileReadWrite
	}
	max := api.SandboxDesktopProfilesMax[acct.Plan.PlanIndex()]
	switch {
	case !h.DesktopProfiles:
		return api.ErrSandboxUnsupported("desktop_profile", "desktop profiles are not available on this platform yet")
	case !desktop:
		return api.ErrValidation("desktop_profile goes with preset desktop")
	case a.BrowserProfile != nil:
		return api.ErrValidation("a session holds one profile: desktop_profile or browser_profile, not both")
	case max < 1:
		return api.ErrAgentLimit(acct.Plan, "SandboxDesktopProfilesMax", 0, 1)
	case !agentstore.ValidBrowserProfileName(in.Name):
		return api.ErrValidation("desktop_profile.name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit")
	case mode != api.SandboxBrowserProfileReadWrite && mode != api.SandboxBrowserProfileReadOnly:
		return api.ErrValidation("desktop_profile.mode must be read_write or read_only")
	}
	a.BrowserProfile = &agentstore.BrowserProfileClaim{Name: in.Name, Mode: mode, Kind: agentstore.ProfileKindDesktop, Max: max}
	return nil
}

func (h *Handler) desktopProfileStore(w http.ResponseWriter) (DesktopProfileStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	if !h.DesktopProfiles {
		api.WriteProblem(w, api.ErrSandboxUnsupported("desktop_profile", "desktop profiles are not available on this platform yet"))
		return nil, false
	}
	store, ok := h.Store.(DesktopProfileStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("desktop profiles are unavailable on this control-plane host"))
		return nil, false
	}
	return store, true
}

// ListDesktopProfiles handles GET /v1/desktop-profiles.
func (h *Handler) ListDesktopProfiles(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.desktopProfileStore(w)
	if !ok {
		return
	}
	rows, err := store.Profiles(r.Context(), acct.ID, agentstore.ProfileKindDesktop, desktopProfilesListMax)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.desktop_profile.list", err))
		return
	}
	out := api.SandboxDesktopProfileList{Items: make([]api.SandboxBrowserProfile, 0, len(rows))}
	for _, p := range rows {
		out.Items = append(out.Items, api.SandboxBrowserProfile{Name: p.Name, Bytes: p.Bytes, Generation: p.Generation, CreatedAt: p.CreatedAt,
			UpdatedAt: p.UpdatedAt, LastUsedAt: p.LastUsedAt, InUseBy: p.InUseBy})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteDesktopProfile handles DELETE /v1/desktop-profiles/{name}: one no
// live session holds. Its archives go with agentd's next sweep.
func (h *Handler) DeleteDesktopProfile(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.desktopProfileStore(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	switch err := store.DeleteProfile(r.Context(), acct.ID, agentstore.ProfileKindDesktop, name); {
	case errors.Is(err, agentstore.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeDesktopProfileNotFound, "Desktop profile not found",
			"the account has no such desktop profile"))
		return
	case err != nil:
		api.WriteProblem(w, h.problem(acct, "sandbox.desktop_profile.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.desktop_profile.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}
