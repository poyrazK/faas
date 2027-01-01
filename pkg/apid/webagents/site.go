package webagents

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sitelearn"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/webagents"
	"github.com/onebox-faas/faas/pkg/webagent"
)

const (
	pageURLMaxBytes   = 2048
	pageTitleMaxBytes = 4096
)

// ReadAgain handles POST /v1/apps/{slug}/web-agent/site.
func (h *Handler) ReadAgain(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	var req api.ReadWebAgentSiteRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	if err := h.readAgain(r.Context(), acct.ID, app.ID, req.URL); err != nil {
		h.fail(w, r, "read site", err)
		return
	}
	h.Audit(r.Context(), "web_agent.site_read", acct.ID, map[string]any{"app_id": app.ID})
	h.answer(w, r, app, http.StatusOK, api.WebAgent{})
}

func (h *Handler) readAgain(ctx context.Context, accountID, appID, address string) error {
	if err := h.Store.Ensure(ctx, appID, false); err != nil {
		return err
	}
	agent, err := h.Store.Get(ctx, appID)
	if err != nil {
		return err
	}
	if address == "" {
		address = agent.SiteURL
	}
	if err := checkSite(address); err != nil {
		return err
	}
	known, err := h.Store.Pages(ctx, appID)
	if err != nil {
		return err
	}
	site, err := h.read(ctx, accountID, appID, address, known)
	if err != nil {
		return err
	}
	return h.keep(ctx, appID, address, site, known)
}

// checkSite accepts a website on its usual port. Others are services that
// are not meant for a reader that anyone can send there.
func checkSite(address string) error {
	raw := strings.TrimSpace(address)
	if raw == "" {
		return invalid("url is required: the website to read")
	}
	origin, ok := webagent.SiteOrigin(raw)
	if !ok || len(raw) > pageURLMaxBytes {
		return invalid("%q is not a site such as https://www.example.com", address)
	}
	// An origin leaves the scheme's usual port out.
	if at, err := url.Parse(origin); err != nil || at.Port() != "" {
		return invalid("a website is read on its usual port only; leave the port out of %q", address)
	}
	return nil
}

// read reads a site within the account's hourly limit and this process's
// limit of reads at once.
func (h *Handler) read(ctx context.Context, accountID, appID, address string, known []store.Page) (*sitelearn.Site, error) {
	select {
	case h.reading <- struct{}{}:
		defer func() { <-h.reading }()
	default:
		return nil, refuse(http.StatusServiceUnavailable, api.CodeCapacity, "Busy", "too many websites are being read right now; try again in a minute")
	}
	if err := h.Store.TakeRead(ctx, accountID, appID, time.Now(), api.WebAgentSiteReadsPerHour); err != nil {
		return nil, err
	}
	opts := sitelearn.Options{MaxPages: api.WebAgentPagesMax, Timeout: api.WebAgentSiteReadTimeout}
	for _, page := range known {
		opts.Known = append(opts.Known, page.URL)
	}
	site, err := h.ReadSite(ctx, address, opts)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, refuse(http.StatusUnprocessableEntity, api.CodeValidation, "Could not read the website", err.Error())
	}
	return site, nil
}

// keep stores what was read. A page that did not answer this time keeps the
// text it had.
func (h *Handler) keep(ctx context.Context, appID, address string, site *sitelearn.Site, known []store.Page) error {
	pages := make([]store.Page, 0, len(site.Pages))
	total, more := 0, site.More
	add := func(page store.Page) {
		page.Text, page.Title = clean(page.Text, len(page.Text)), clean(page.Title, pageTitleMaxBytes)
		if len(page.URL) > pageURLMaxBytes || page.Text == "" {
			return
		}
		if len(pages) >= api.WebAgentPagesMax || total+len(page.Text) > api.WebAgentPagesMaxBytes {
			more = true
			return
		}
		pages, total = append(pages, page), total+len(page.Text)
	}
	for _, page := range site.Pages {
		add(store.Page{URL: page.URL, Title: page.Title, Text: page.Text})
	}
	for _, failed := range site.Failed {
		for _, page := range known {
			if page.URL == failed.URL {
				add(page)
			}
		}
	}
	return h.Store.SetSite(ctx, appID, address, more, pages)
}

// clean leaves out what Postgres cannot store in text.
func clean(text string, limit int) string {
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")
	if len(text) > limit {
		text = strings.ToValidUTF8(text[:limit], "")
	}
	return text
}

// Forget handles DELETE /v1/apps/{slug}/web-agent/site.
func (h *Handler) Forget(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App) {
	if err := h.Store.SetSite(r.Context(), app.ID, "", false, nil); err != nil {
		h.fail(w, r, "forget site", err)
		return
	}
	h.Audit(r.Context(), "web_agent.site_forgotten", acct.ID, map[string]any{"app_id": app.ID})
	w.WriteHeader(http.StatusNoContent)
}

// ListPages handles GET /v1/apps/{slug}/web-agent/site/pages.
func (h *Handler) ListPages(w http.ResponseWriter, r *http.Request, _ state.Account, app state.App) {
	pages, err := h.Store.Pages(r.Context(), app.ID)
	if err != nil {
		h.fail(w, r, "list pages", err)
		return
	}
	out := api.WebAgentPageList{Items: make([]api.WebAgentPage, 0, len(pages))}
	for _, page := range pages {
		out.Items = append(out.Items, api.WebAgentPage{URL: page.URL, Title: page.Title, Bytes: len(page.Text)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}
