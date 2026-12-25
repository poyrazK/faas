package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A seller may give its customers' agents page a verified custom domain of
// its own (ADR-20261222164500 amendment 8). The whole host is the page's:
// the app the domain was added to never answers there, because a script it
// served would share the page's origin and act as the signed-in customer.
const (
	agentPagePath    = "/v1/customer-agents"
	agentPageCookie  = "__Host-gregale_agents"
	agentPageRefresh = 30 * time.Second
	agentPageTimeout = 5 * time.Second
)

// agentPageHosts is the set of such hosts. It is read ahead of requests, so
// no app's traffic waits on it.
type agentPageHosts struct {
	reader state.AgentPageHostReader
	log    *slog.Logger
	hosts  atomic.Pointer[map[string]string]
}

func newAgentPageHosts(reader state.AgentPageHostReader, log *slog.Logger) *agentPageHosts {
	return &agentPageHosts{reader: reader, log: log}
}

func (a *agentPageHosts) run(ctx context.Context) {
	t := time.NewTicker(agentPageRefresh)
	defer t.Stop()
	for {
		a.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// refresh keeps the last set when the read fails.
func (a *agentPageHosts) refresh(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, agentPageTimeout)
	defer cancel()
	hosts, err := a.reader.AgentPageHosts(ctx, "")
	if err != nil {
		if ctx.Err() == nil || a.hosts.Load() == nil {
			a.log.Warn("agents page hosts not refreshed; the last ones stand", "err", err)
		}
		return
	}
	a.hosts.Store(&hosts)
}

func (a *agentPageHosts) serves(rawHost string) bool {
	if a == nil {
		return false
	}
	hosts := a.hosts.Load()
	if hosts == nil || len(*hosts) == 0 {
		return false
	}
	_, ok := (*hosts)[hostWithoutPort(rawHost)]
	return ok
}

// agentPageRequest marks a request of a page host in its context.
type agentPageRequest struct{}

func onAgentPage(ctx context.Context) bool { return ctx.Value(agentPageRequest{}) != nil }

// serveAgentPage answers every request to a page host: the page's own paths
// from the API, everything else with 404.
func (p *controlPlaneProxy) serveAgentPage(w http.ResponseWriter, r *http.Request) bool {
	if !p.agentPages.serves(r.Host) || isPlatformSessionHost(r.Host, p.platformDomain) {
		return false
	}
	path := r.URL.Path
	if path == "/" {
		path = agentPagePath
	}
	if path != agentPagePath && path != agentPagePath+".js" && path != agentPagePath+".css" && !strings.HasPrefix(path, agentPagePath+"/") {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "this address has only the agents page"))
		return true
	}
	if p.agentPageForward != nil {
		// A compute node runs no API; the control plane's edge repeats this.
		p.agentPageForward.ServeHTTP(w, r)
		return true
	}
	forwarded := r.Clone(context.WithValue(r.Context(), agentPageRequest{}, true))
	if path != r.URL.Path {
		forwarded.URL.Path, forwarded.URL.RawPath = path, ""
	}
	p.proxy.ServeHTTP(w, forwarded)
	return true
}

// agentPageRequestCookie drops the cookies of a host that is not the
// platform's, except a page host's session.
func agentPageRequestCookie(in *http.Request, out http.Header) {
	out.Del("Cookie")
	if !onAgentPage(in.Context()) {
		return
	}
	if cookie, err := in.Cookie(agentPageCookie); err == nil {
		out.Set("Cookie", agentPageCookie+"="+cookie.Value)
	}
}

// agentPageResponseCookie is the same for the cookies the API sets.
func agentPageResponseCookie(resp *http.Response) {
	cookies := resp.Header.Values("Set-Cookie")
	resp.Header.Del("Set-Cookie")
	if !onAgentPage(resp.Request.Context()) {
		return
	}
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie, agentPageCookie+"=") {
			resp.Header.Add("Set-Cookie", cookie)
		}
	}
}
