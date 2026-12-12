package sandboxes

// CAPTCHA alert channels (ADR-20261202083459 §3): the notification channels
// an account binds to its sandbox browsers' CAPTCHA alerts. meterd sends
// each challenge to them once, beside the email to the account.

import (
	"context"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ChallengeChannelStore keeps the bound channels; *agentstore.Store
// implements it.
type ChallengeChannelStore interface {
	SandboxBrowserChallengeChannelIDs(ctx context.Context, accountID string) ([]string, error)
	SetSandboxBrowserChallengeChannels(ctx context.Context, accountID string, channelIDs []string) error
}

// ChannelLister reads an account's notification channels; state.Store
// implements it.
type ChannelLister interface {
	ListNotificationChannels(ctx context.Context, accountID string) ([]state.NotificationChannel, error)
}

// GetChallengeChannels handles GET /v1/sandbox-browser-challenge-channels.
func (h *Handler) GetChallengeChannels(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, all, ok := h.challengeChannels(w, r, acct)
	if !ok {
		return
	}
	ids, err := store.SandboxBrowserChallengeChannelIDs(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.challenge_channels.get", err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, challengeChannelsView(ids, all))
}

// PutChallengeChannels handles PUT /v1/sandbox-browser-challenge-channels:
// the named channels, each one of the account's own, replace the bound
// ones; an empty list unbinds all.
func (h *Handler) PutChallengeChannels(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, all, ok := h.challengeChannels(w, r, acct)
	if !ok {
		return
	}
	var body struct {
		Channels *[]string `json:"channels"`
	}
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Channels == nil {
		api.WriteProblem(w, api.ErrValidation(`channels is required; send "channels": [] to unbind them all`))
		return
	}
	byName := make(map[string]string, len(all))
	for _, ch := range all {
		byName[ch.Name] = ch.ID
	}
	ids := make([]string, 0, len(*body.Channels))
	seen := map[string]bool{}
	for _, name := range *body.Channels {
		id, found := byName[name]
		if !found {
			api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("the account has no notification channel named %q; list them with gregale alert channel list", name)))
			return
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if err := store.SetSandboxBrowserChallengeChannels(r.Context(), acct.ID, ids); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.challenge_channels.put", err))
		return
	}
	// A channel deleted meanwhile was not bound: answer what was stored.
	stored, err := store.SandboxBrowserChallengeChannelIDs(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.challenge_channels.get", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.challenge_channels.updated", acct.ID, map[string]any{"channels": len(stored)})
	}
	httpkit.WriteJSON(w, http.StatusOK, challengeChannelsView(stored, all))
}

// challengeChannels answers the stores and the account's channels, or
// writes why there are none.
func (h *Handler) challengeChannels(w http.ResponseWriter, r *http.Request, acct state.Account) (ChallengeChannelStore, []state.NotificationChannel, bool) {
	if !h.configured(w) {
		return nil, nil, false
	}
	store, ok := h.Store.(ChallengeChannelStore)
	if !ok || h.Channels == nil {
		api.WriteProblem(w, api.ErrCapacity("CAPTCHA alert channels are unavailable on this control-plane host"))
		return nil, nil, false
	}
	if !h.Browser {
		api.WriteProblem(w, api.ErrSandboxUnsupported("browser", "browser sessions are not on for this control plane yet"))
		return nil, nil, false
	}
	all, err := h.Channels.ListNotificationChannels(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.challenge_channels.list", err))
		return nil, nil, false
	}
	return store, all, true
}

// challengeChannelsView names the bound channels that still exist.
func challengeChannelsView(ids []string, all []state.NotificationChannel) api.SandboxBrowserChallengeChannelsView {
	byID := make(map[string]state.NotificationChannel, len(all))
	for _, ch := range all {
		byID[ch.ID] = ch
	}
	out := api.SandboxBrowserChallengeChannelsView{Channels: []api.SandboxBrowserChallengeChannel{}}
	for _, id := range ids {
		if ch, ok := byID[id]; ok {
			out.Channels = append(out.Channels, api.SandboxBrowserChallengeChannel{Name: ch.Name, Kind: ch.Kind})
		}
	}
	return out
}
