// adr: 20261225160000
package gateway

import (
	"bytes"
	"context"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/lruutil"
)

const (
	oldTabReleaseTTL     = 5 * time.Second
	oldTabReleaseEntries = 4096
	oldTabMissTTL        = time.Minute
	oldTabMissEntries    = 16384
	oldTabListTimeout    = time.Second
	// A lookup that a release could not answer is repeated soon, but not by
	// every tab at once.
	oldTabRetryTTL = 5 * time.Second
	// A host's file requests are copied for a second try only while one of its
	// apps has protection. A host without it is looked at again after
	// oldTabHostOffTTL, so turning protection on takes at most that long here.
	oldTabHostOnTTL   = 10 * time.Minute
	oldTabHostOffTTL  = 30 * time.Second
	oldTabHostEntries = 16384

	// nextDeploymentHeader and nextDeploymentQuery name the release of the
	// tab on a Next.js client's own requests.
	nextDeploymentHeader = "X-Deployment-Id"
	nextDeploymentQuery  = "dpl"
)

// OldTabReleaseLister returns the releases of an app's scope that an old tab
// may load from, newest first (state.OldTabReleaseStore).
type OldTabReleaseLister func(ctx context.Context, appID, scope string) ([]string, error)

type oldTabReleases struct {
	ids     []string
	expires time.Time
}

// oldTabs serves browser tabs opened before a deploy (ADR-20261225160000).
type oldTabs struct {
	list     OldTabReleaseLister
	releases *lruutil.LRU[string, oldTabReleases]
	misses   *lruutil.LRU[string, time.Time]
	hosts    *lruutil.LRU[string, oldTabHost]
}

type oldTabHost struct {
	on      bool
	expires time.Time
}

// follows reports whether a file request to host may need a second try.
func (t *oldTabs) follows(host string) bool {
	seen, ok := t.hosts.Get(host)
	return !ok || seen.on || !time.Now().Before(seen.expires)
}

// remember notes whether host's app has protection. Paths of one host can
// reach several apps, so one without it does not switch off another.
func (t *oldTabs) remember(host string, on bool) {
	now := time.Now()
	seen, ok := t.hosts.Get(host)
	fresh := ok && now.Before(seen.expires)
	switch {
	case on && (!fresh || !seen.on || seen.expires.Sub(now) < oldTabHostOnTTL/2):
		t.hosts.Put(host, oldTabHost{on: true, expires: now.Add(oldTabHostOnTTL)})
	case !on && !fresh:
		t.hosts.Put(host, oldTabHost{expires: now.Add(oldTabHostOffTTL)})
	}
}

// WithOldTabReleases turns old tab protection on for the apps that ask for it.
func (h *Handler) WithOldTabReleases(list OldTabReleaseLister) *Handler {
	h.oldTabs = nil
	if list != nil {
		h.oldTabs = &oldTabs{list: list, releases: lruutil.New[string, oldTabReleases](oldTabReleaseEntries),
			misses: lruutil.New[string, time.Time](oldTabMissEntries), hosts: lruutil.New[string, oldTabHost](oldTabHostEntries)}
	}
	return h
}

// known returns the scope's releases. It answers from memory for a few
// seconds; a failed read lists none, so the request runs as it does today.
func (t *oldTabs) known(ctx context.Context, appID, scope string) []string {
	key := appID + "\x00" + scope
	now := time.Now()
	if cached, ok := t.releases.Get(key); ok && now.Before(cached.expires) {
		return cached.ids
	}
	bounded, cancel := context.WithTimeout(ctx, oldTabListTimeout)
	defer cancel()
	ids, err := t.list(bounded, appID, scope)
	if err != nil {
		return nil
	}
	t.releases.Put(key, oldTabReleases{ids: ids, expires: now.Add(oldTabReleaseTTL)})
	return ids
}

// oldTabRequest follows one browser file request through the handler. The
// handler fills in the app once it knows which one answers.
type oldTabRequest struct {
	appID, scope string
	// fallback marks a retry in another release, whose miss is never sent.
	fallback bool
	// pinned is set when the tab's own release was chosen for the request, and
	// refused when no instance of it could take the request.
	pinned, refused bool
	// current keeps a second try away from the tab's release.
	current bool
	// bodyRead reports that the request's body cannot be sent again.
	bodyRead atomic.Bool
}

type oldTabRequestKey struct{}

// browserFileRequest reports whether a page's own markup or code asked for a
// script, style, image, font or worker. Browsers set Sec-Fetch-Dest and page
// code cannot, so an API call or an address-bar visit never matches.
func browserFileRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	switch r.Header.Get("Sec-Fetch-Dest") {
	case "script", "style", "image", "font", "worker", "sharedworker":
	default:
		return false
	}
	return !oldTabPinned(r)
}

// nextTabRequest reports whether a Next.js client's own request names the
// release of its tab.
func nextTabRequest(r *http.Request) bool {
	return (r.Header.Get(nextDeploymentHeader) != "" || strings.Contains(r.URL.RawQuery, nextDeploymentQuery+"=")) &&
		r.Header.Get("Upgrade") == "" && !oldTabPinned(r)
}

func oldTabPinned(r *http.Request) bool {
	return r.Header.Get(api.RevisionHeader) != "" || r.Header.Get(api.ReleaseHeader) != ""
}

// oldTabsProtected reports whether app has protection and room to run an old
// release beside the serving one, which a plan change can take away.
func oldTabsProtected(app App) bool {
	if !app.OldTabProtection || app.RevisionPinTTLSeconds <= 0 || app.IsPreview || app.PinnedDeploymentID != "" ||
		app.MaxConcurrency > 0 && app.MaxConcurrency < api.OldTabMinConcurrency {
		return false
	}
	limits, ok := api.LimitsFor(app.Plan)
	return ok && limits.MaxConcurrency >= api.OldTabMinConcurrency
}

// selectOldTabRelease sends a Next.js client's request to the release its
// tab loaded, when that is still reachable; otherwise the request routes as
// usual. It also tells a file request's follow-up which app answered.
func (h *Handler) selectOldTabRelease(r *http.Request, app App, scope string) {
	if h.oldTabs == nil {
		return
	}
	tab, _ := r.Context().Value(oldTabRequestKey{}).(*oldTabRequest)
	on := oldTabsProtected(app)
	if on || tab != nil {
		h.oldTabs.remember(r.Host, on)
	}
	if !on {
		return
	}
	if tab != nil {
		tab.appID, tab.scope = app.ID, scope
	}
	if oldTabPinned(r) || tab != nil && tab.current {
		return
	}
	id := r.Header.Get(nextDeploymentHeader)
	if id == "" && strings.Contains(r.URL.RawQuery, nextDeploymentQuery+"=") {
		id = r.URL.Query().Get(nextDeploymentQuery)
	}
	if len(id) != 36 {
		return
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return
	}
	if id = parsed.String(); slices.Contains(h.oldTabs.known(r.Context(), app.ID, scope), id) {
		r.Header.Set(api.RevisionHeader, id)
		if tab != nil {
			tab.pinned = true
		}
	}
}

// dropExpiredOldTabRelease takes back selectOldTabRelease's choice when that
// release stopped being reachable since the list was read, and reports
// whether it did. The app never asked for the pin, so it gets no error.
func (h *Handler) dropExpiredOldTabRelease(r *http.Request, app App, scope string) bool {
	tab, _ := r.Context().Value(oldTabRequestKey{}).(*oldTabRequest)
	if tab == nil || !tab.pinned {
		return false
	}
	if _, ok := h.backend.(revisionPinResolver); !ok && h.publicRoutingPolicy == nil {
		return false
	}
	if held, err := h.resolvePublicRevisionPin(r.Context(), app.ID, scope, r.Header.Get(api.RevisionHeader)); held && err == nil {
		return false
	}
	r.Header.Del(api.RevisionHeader)
	tab.pinned = false
	return true
}

// markOldTabRefused records that no instance could take the request.
func markOldTabRefused(r *http.Request) {
	if r == nil {
		return
	}
	if tab, _ := r.Context().Value(oldTabRequestKey{}).(*oldTabRequest); tab != nil {
		tab.refused = true
	}
}

// serveTabRequest serves a request that may name its tab's release. When no
// instance of that release can take it, as when the serving release uses all
// of the app's instances, the serving release answers, as it would without
// protection.
func (h *Handler) serveTabRequest(w http.ResponseWriter, r *http.Request, tab *oldTabRequest) {
	r = r.WithContext(context.WithValue(r.Context(), oldTabRequestKey{}, tab))
	if !nextTabRequest(r) {
		h.serveRequest(w, r)
		return
	}
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = &oldTabBody{ReadCloser: r.Body, tab: tab}
	}
	again, headers := r.Clone(r.Context()), w.Header().Clone()
	first := &oldTabRefusalWriter{ResponseWriter: w, tab: tab, visitor: r.Context()}
	h.serveRequest(first, r)
	if !first.held {
		return
	}
	tab.pinned, tab.refused, tab.current = false, false, true
	resetHeader(w.Header(), headers)
	h.serveRequest(w, again)
}

type oldTabBody struct {
	io.ReadCloser
	tab *oldTabRequest
}

func (b *oldTabBody) Read(p []byte) (int, error) {
	b.tab.bodyRead.Store(true)
	return b.ReadCloser.Read(p)
}

// oldTabRefusalWriter drops the answer that no instance of the tab's release
// could take the request, and passes every other answer through untouched.
type oldTabRefusalWriter struct {
	http.ResponseWriter
	tab     *oldTabRequest
	visitor context.Context

	decided, held bool
}

func (w *oldTabRefusalWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *oldTabRefusalWriter) WriteHeader(status int) {
	if !w.decided && (status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		w.decided = true
		w.held = w.tab.pinned && w.tab.refused && !w.tab.bodyRead.Load() && w.visitor.Err() == nil
	}
	if !w.held {
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *oldTabRefusalWriter) Write(p []byte) (int, error) {
	if !w.decided {
		w.WriteHeader(http.StatusOK)
	}
	if w.held {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}

func (w *oldTabRefusalWriter) Flush() {
	if !w.decided {
		w.WriteHeader(http.StatusOK)
	}
	if !w.held {
		_ = http.NewResponseController(w.ResponseWriter).Flush()
	}
}

// serveOldTabFile answers a browser file request. When the release that
// answered does not have the file, it asks the app's other reachable
// releases, newest first, and sends the first answer that has it. When none
// does, the browser gets the original answer.
func (h *Handler) serveOldTabFile(w http.ResponseWriter, r *http.Request) {
	original := r.Clone(r.Context())
	headers := w.Header().Clone()
	tab := &oldTabRequest{}
	first := &oldTabWriter{ResponseWriter: w, handler: h, request: original, tab: tab}
	h.serveTabRequest(first, r, tab)
	if !first.held {
		return
	}
	notFound := w.Header().Clone()
	deadline, answered := time.Now().Add(api.OldTabLookupTimeout), 0
	for _, release := range first.others {
		if !time.Now().Before(deadline) || original.Context().Err() != nil {
			break
		}
		resetHeader(w.Header(), headers)
		served, missing := h.serveOldTabRelease(w, original, release, time.Until(deadline))
		if served {
			return
		}
		if missing {
			answered++
		}
	}
	// Only releases that said so lack the file. A busy or slow one may have
	// it, and a visitor who left says nothing about it.
	if original.Context().Err() == nil {
		ttl := oldTabMissTTL
		if answered < len(first.others) {
			ttl = oldTabRetryTTL
		}
		h.oldTabs.misses.Put(first.missKey(), time.Now().Add(ttl))
	}
	resetHeader(w.Header(), notFound)
	w.WriteHeader(first.status)
	_, _ = w.Write(first.body.Bytes())
}

// serveOldTabRelease asks one release. It reports whether the release had the
// file and was served, or answered that it has no such file; neither means it
// could not answer.
// The time limit ends when the answer starts: a large file may take longer.
func (h *Handler) serveOldTabRelease(w http.ResponseWriter, original *http.Request, release string, limit time.Duration) (served, missing bool) {
	tab := &oldTabRequest{fallback: true}
	ctx, cancel := context.WithCancel(context.WithValue(original.Context(), oldTabRequestKey{}, tab))
	defer cancel()
	timer := time.AfterFunc(limit, cancel)
	defer timer.Stop()
	attempt := original.Clone(ctx)
	attempt.Header.Set(api.RevisionHeader, release)
	out := &oldTabWriter{ResponseWriter: w, handler: h, request: attempt, tab: tab, started: func() { timer.Stop() }}
	h.serveRequest(out, attempt)
	if !out.held {
		return out.decided, false
	}
	return false, out.status == http.StatusOK || out.status == http.StatusNotFound || out.status == http.StatusGone
}

func resetHeader(dst, src http.Header) {
	clear(dst)
	maps.Copy(dst, src.Clone())
}

// oldTabWriter holds back an answer that says a file is missing, and passes
// every other answer through untouched.
type oldTabWriter struct {
	http.ResponseWriter
	handler *Handler
	request *http.Request
	tab     *oldTabRequest
	started func()

	decided, held bool
	status        int
	body          bytes.Buffer
	others        []string
}

func (w *oldTabWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *oldTabWriter) WriteHeader(status int) {
	if w.decided {
		if !w.held {
			w.ResponseWriter.WriteHeader(status)
		}
		return
	}
	if status < http.StatusOK && status != http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	w.decided, w.status = true, status
	if w.held = w.missing(status); w.held {
		return
	}
	if w.started != nil {
		w.started()
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *oldTabWriter) Write(p []byte) (int, error) {
	if !w.decided {
		w.WriteHeader(http.StatusOK)
	}
	if !w.held {
		return w.ResponseWriter.Write(p)
	}
	if w.tab.fallback {
		return len(p), nil
	}
	if w.body.Len()+len(p) <= api.OldTabMaxHeldBytes {
		return w.body.Write(p)
	}
	// Too large to keep: send it as it is.
	w.held = false
	w.ResponseWriter.WriteHeader(w.status)
	if _, err := w.ResponseWriter.Write(w.body.Bytes()); err != nil {
		return 0, err
	}
	w.body.Reset()
	return w.ResponseWriter.Write(p)
}

func (w *oldTabWriter) Flush() {
	if !w.decided {
		w.WriteHeader(http.StatusOK)
	}
	if !w.held {
		_ = http.NewResponseController(w.ResponseWriter).Flush()
	}
}

func (w *oldTabWriter) missKey() string {
	return w.tab.appID + "\x00" + w.tab.scope + "\x00" + w.request.URL.Path
}

// missing reports whether the answer lacks the file and another release may
// have it. Single-page apps answer an unknown path with their HTML page,
// which no script, style, image or font request can use.
func (w *oldTabWriter) missing(status int) bool {
	html := status == http.StatusOK && strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/html")
	if w.tab.fallback {
		return html || (status < http.StatusOK || status >= http.StatusMultipleChoices) && status != http.StatusNotModified
	}
	// Only an app instance's answer carries the release that gave it; the
	// platform's own refusals are never looked up elsewhere.
	served := w.Header().Get(api.RevisionHeader)
	if w.tab.appID == "" || served == "" || status != http.StatusNotFound && !html {
		return false
	}
	if until, ok := w.handler.oldTabs.misses.Get(w.missKey()); ok && time.Now().Before(until) {
		return false
	}
	for _, id := range w.handler.oldTabs.known(w.request.Context(), w.tab.appID, w.tab.scope) {
		if id != served && len(w.others) < api.OldTabMaxReleases {
			w.others = append(w.others, id)
		}
	}
	return len(w.others) > 0
}
