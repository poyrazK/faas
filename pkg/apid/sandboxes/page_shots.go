package sandboxes

// Pictures of pages for visual checks of releases (ADR-20261229210000 §2).
// apid's worker opens one browser session as the account, pictures each page
// and closes it. The session is the account's own usage.

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// PageShot is one page as the browser showed it. Problem is why it has no
// picture.
type PageShot struct {
	URL     string // Where the page ended after its redirects.
	Status  int
	Picture []byte // JPEG of the whole page.
	Problem string
}

// PageShotsReady says whether this host can picture pages.
func (h *Handler) PageShotsReady() bool {
	if h == nil || h.Store == nil || h.Files == nil || !h.Browser || !h.WebNetwork || !h.BrowserActions {
		return false
	}
	_, ok := h.Store.(ActionStore)
	return ok
}

// ShootPages pictures urls in order, in a browser window width pixels wide.
// A page that fails says so in its PageShot; a problem means the session
// could not picture pages at all.
func (h *Handler) ShootPages(ctx context.Context, acct state.Account, width int, urls []string) ([]PageShot, *api.Problem) {
	store, ok := h.Store.(ActionStore)
	if !ok || !h.PageShotsReady() {
		return nil, api.ErrCapacity("browser sessions are unavailable on this control-plane host")
	}
	if p := h.budgetGate(ctx, acct); p != nil {
		return nil, p
	}
	admission, p := h.admission(ctx, acct, createBody{CreateSandboxRequest: api.CreateSandboxRequest{
		Preset: agentpresets.Names()[0], Browser: true, Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb},
		Viewport:     &api.SandboxViewport{Width: width, Height: api.VisualCheckHeight},
		IdleTimeoutS: api.SandboxBrowserIdleCloseSec[acct.Plan.PlanIndex()], LifetimeS: api.VisualCheckTimeoutSecs,
	}, platform: true})
	if p != nil {
		return nil, p
	}
	admission.Ports = nil // Nobody watches it.
	sb, err := h.Store.CreateSandbox(ctx, admission)
	if err != nil {
		return nil, h.problem(acct, "sandbox.page_shots.create", err)
	}
	h.audit(ctx, "sandbox.created", sb)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if _, err := h.Store.CloseSandbox(cleanup, acct.ID, sb.ID); err != nil && h.Log != nil {
			h.Log.Warn("sandboxes: close page shots session", "sandbox_id", sb.ID, "err", err)
		}
	}()
	shots := make([]PageShot, 0, len(urls))
	for _, u := range urls {
		shot, p := h.shootPage(ctx, store, acct, sb.ID, u)
		if p != nil {
			return nil, p
		}
		shots = append(shots, shot)
	}
	return shots, nil
}

// pageOutput is what of gregale-browser's output a shot needs.
type pageOutput struct {
	URL      string `json:"url"`
	Status   int    `json:"status"`
	TooLarge bool   `json:"screenshot_too_large"`
	Withheld bool   `json:"screenshot_withheld"`
}

// readPageOutput is what an action that finished says about its page.
func readPageOutput(done agentstore.SandboxActionResult) (pageOutput, bool) {
	var page pageOutput
	if done.ExitCode == nil || *done.ExitCode != 0 {
		return page, false
	}
	return page, json.Unmarshal(done.Output, &page) == nil
}

func (h *Handler) shootPage(ctx context.Context, store ActionStore, acct state.Account, id, url string) (PageShot, *api.Problem) {
	opened, p := h.runPageAction(ctx, store, acct, id, "navigate", agentstore.SandboxActionArgs{URL: url})
	if p != nil {
		return PageShot{}, p
	}
	page, ok := readPageOutput(opened)
	if !ok {
		return PageShot{Problem: "the page did not open"}, nil
	}
	shot := PageShot{Status: page.Status}
	drawn, p := h.runPageAction(ctx, store, acct, id, "wait", agentstore.SandboxActionArgs{
		WaitFor: "ms", WaitMS: api.VisualCheckSettleMS, Screenshot: true, FullPage: true})
	if p != nil {
		return PageShot{}, p
	}
	if page, ok = readPageOutput(drawn); !ok {
		shot.Problem = "the page did not finish loading"
		return shot, nil
	}
	shot.URL = page.URL
	switch {
	case page.TooLarge:
		shot.Problem = "the page's picture is too large to keep"
	case page.Withheld:
		shot.Problem = "the page shows card details, so it was not pictured"
	default:
		shot.Picture, shot.Problem = h.readPageShot(ctx, id, drawn.Screenshot)
	}
	return shot, nil
}

func (h *Handler) readPageShot(ctx context.Context, id string, kept agentstore.SandboxScreenshot) ([]byte, string) {
	const lost = "the page's picture could not be read"
	if kept.Key == "" || kept.Bytes <= 0 || kept.Bytes > int64(api.SandboxScreenshotMaxBytes) {
		return nil, lost
	}
	body, err := h.Files.Get(ctx, kept.Key)
	if err != nil {
		if h.Log != nil {
			h.Log.Warn("sandboxes: read page shot", "sandbox_id", id, "err", err)
		}
		return nil, lost
	}
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(body, kept.Bytes))
	if err != nil || int64(len(raw)) != kept.Bytes {
		return nil, lost
	}
	return raw, ""
}

// runPageAction records an action and waits until it ends. The first one
// waits for the session to start.
func (h *Handler) runPageAction(ctx context.Context, store ActionStore, acct state.Account, id, kind string,
	args agentstore.SandboxActionArgs) (agentstore.SandboxActionResult, *api.Problem) {
	idx := acct.Plan.PlanIndex()
	args.MaxChars = api.SandboxBrowserSnapshotDefaultChars
	if refusal := agentstore.ValidateSandboxAction(kind, args, api.SandboxNetworkWeb, api.SandboxBrowserActionTimeoutSec[idx]); refusal != "" {
		return agentstore.SandboxActionResult{}, api.ErrValidation(refusal)
	}
	limit := api.SandboxBrowserActionsMax[idx]
	action, _, err := store.CreateSandboxAPIAction(ctx, acct.ID, id, kind, args, uuid.NewString(), limit)
	if err != nil {
		return agentstore.SandboxActionResult{}, h.createActionProblem(acct, limit, err)
	}
	for {
		res, err := store.SandboxActionResult(ctx, acct.ID, id, action.Seq)
		if err != nil {
			return res, h.problem(acct, "sandbox.page_shots.action", err)
		}
		if res.State == agentstore.SandboxActionDone {
			return res, nil
		}
		select {
		case <-ctx.Done():
			return res, api.ErrCapacity(
				"the browser session did not finish action " + strconv.Itoa(action.Seq) + " in time")
		case <-time.After(actionWaitPoll):
		}
	}
}
