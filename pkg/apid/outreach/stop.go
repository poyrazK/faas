package outreach

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// StopPath is the page behind the stop link every message ends with (§5).
const StopPath = "/v1/customer-outreach/stop"

const (
	stopTokenBytes = 32
	stopLimiterCap = 10000
)

var stopPage = template.Must(template.New("stop").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex">
<title>Stop emails</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem}button{font:inherit;padding:.5rem 1rem}</style></head>
<body><main>
{{if .Invalid}}<h1>Link not valid</h1>
<p>This link is not valid or is too old. Use the link in a newer email.</p>
{{else if .Done}}<h1>These emails are stopped</h1>
<p>{{.Customer}} will not get automatic emails about its plan, trial, invoices or use of the service any more. To get them again, contact the company that sent them.</p>
{{else}}<h1>Stop these emails?</h1>
<p>This stops automatic emails about your plan, trial, invoices and use of the service for everyone at {{.Customer}}.</p>
<form method="post"><input type="hidden" name="t" value="{{.Token}}"><button type="submit">Stop these emails</button></form>
{{end}}</main></body></html>
`))

type stopView struct {
	Customer, Token string
	Done, Invalid   bool
}

// stopLimiter limits the page's requests per client address.
type stopLimiter struct {
	mu sync.Mutex
	by map[string]*rate.Limiter
}

func (l *stopLimiter) allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil || len(l.by) >= stopLimiterCap {
		l.by = map[string]*rate.Limiter{}
	}
	limiter, ok := l.by[ip]
	if !ok {
		limiter = rate.NewLimiter(rate.Every(time.Minute/api.CustomerOutreachStopsPerMinute), api.CustomerOutreachStopsPerMinute)
		l.by[ip] = limiter
	}
	return limiter.Allow()
}

// StopPage asks whether to stop the emails. It changes nothing, so a mail
// scanner that follows the link stops nothing.
func (s *Service) StopPage(w http.ResponseWriter, r *http.Request) {
	store, token, hash, ok := s.stopRequest(w, r)
	if !ok {
		return
	}
	stop, err := store.CustomerOutreachStop(r.Context(), hash)
	if err != nil {
		stopFailed(w, err)
		return
	}
	writeStopPage(w, http.StatusOK, stopView{Customer: stop.CustomerName, Token: token, Done: stop.OptedOut})
}

// Stop ends the customer's outreach emails, open drafts included.
func (s *Service) Stop(w http.ResponseWriter, r *http.Request) {
	store, _, hash, ok := s.stopRequest(w, r)
	if !ok {
		return
	}
	stop, err := store.StopCustomerOutreach(r.Context(), hash, time.Now())
	if err != nil {
		stopFailed(w, err)
		return
	}
	s.Host.Audit(r.Context(), "platform_tenant.outreach_stopped", stop.AccountID, map[string]any{
		"tenant_id": stop.TenantID, "source": state.CustomerOutreachStopCustomer})
	writeStopPage(w, http.StatusOK, stopView{Customer: stop.CustomerName, Done: true})
}

// stopRequest reads the link's token from the form or the query; on false
// it has answered.
func (s *Service) stopRequest(w http.ResponseWriter, r *http.Request) (state.CustomerOutreachStore, string, []byte, bool) {
	store, ok := s.Host.Store().(state.CustomerOutreachStore)
	if !ok {
		httpkit.NoSuchRoute(w)
		return nil, "", nil, false
	}
	if !s.stops.allow(s.Host.ClientIP(r)) {
		http.Error(w, "Too many requests; wait a minute and try again", http.StatusTooManyRequests)
		return nil, "", nil, false
	}
	token := r.URL.Query().Get("t")
	if r.Method == http.MethodPost {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err == nil && r.PostForm.Get("t") != "" {
			token = r.PostForm.Get("t")
		}
	}
	if raw, err := base64.RawURLEncoding.DecodeString(token); err != nil || len(raw) != stopTokenBytes {
		writeStopPage(w, http.StatusNotFound, stopView{Invalid: true})
		return nil, "", nil, false
	}
	hash := sha256.Sum256([]byte(token))
	return store, token, hash[:], true
}

func stopFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrNotFound) {
		writeStopPage(w, http.StatusNotFound, stopView{Invalid: true})
		return
	}
	http.Error(w, "Could not stop these emails; try again", http.StatusServiceUnavailable)
}

func writeStopPage(w http.ResponseWriter, status int, v stopView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; "+
		"form-action 'self'")
	w.WriteHeader(status)
	_ = stopPage.Execute(w, v)
}
