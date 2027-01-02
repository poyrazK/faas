package packagefirewall

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// CodeBlocked is the problem code of a refused package.
const CodeBlocked = "package_blocked"

// Reason is why a package was refused, or would be.
type Reason string

// Reasons.
const (
	ReasonMalware    Reason = "malware"
	ReasonDenied     Reason = "denied"
	ReasonTooNew     Reason = "too_new"
	ReasonUnknownAge Reason = "unknown_age"
	// ReasonUnclear is a request whose package cannot be told.
	ReasonUnclear Reason = "unclear"
	// ReasonUnreadable is an index the firewall could not read.
	ReasonUnreadable Reason = "unreadable"
	// ReasonUnavailable is an index the registry did not send to its end, or
	// not in time; it is worth a retry.
	ReasonUnavailable Reason = "unavailable"
	// ReasonBusy is an index there was no memory for; it is worth a retry.
	ReasonBusy Reason = "busy"
)

// Event is one refusal, or in Report mode what would have been one.
type Event struct {
	Ecosystem Ecosystem
	Package   string
	// Version is empty for a refusal of the whole package.
	Version string
	Reason  Reason
	// Advisory is the malware report's ID.
	Advisory string
	Blocked  bool
	// Hidden is a version left out of an index. Nobody need have asked for
	// it: an index lists every version, so it is not a stopped install.
	Hidden bool
}

// publishedMax bounds the publish times one firewall remembers, some 2 MB.
// A lost one only means the file's own date decides.
const publishedMax = 20_000

// Env is what the gateway lends a VM's firewall for one request.
type Env struct {
	// List, when set, gives the current malware list, or nil before the first
	// is loaded. It is asked once for each request the malware rule checks.
	List func() *List
	// OnHit, when set, is told of each refusal.
	OnHit func(Event)
	// Budget, when set, bounds the memory indexes take for Account and in
	// all.
	Budget  *Budget
	Account string
}

// Firewall applies one VM's policy. It is safe for concurrent use.
type Firewall struct {
	policy *compiled
	now    func() time.Time
	seen   *published
	env    Env
	list   *List // for the request being checked
}

// published are publish times the VM's own index requests showed: npm
// versions by name@version, PyPI files by file name.
type published struct {
	mu sync.Mutex
	at map[string]time.Time
}

// New is a firewall for policy.
func New(policy Policy, now func() time.Time) (*Firewall, error) {
	c, err := policy.compile()
	if err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	return &Firewall{policy: c, now: now, seen: &published{at: map[string]time.Time{}}}, nil
}

// With is f with env; what f has learned is shared.
func (f *Firewall) With(env Env) *Firewall {
	c := *f
	c.env = env
	return &c
}

func (f *Firewall) onHit(e Event) {
	if f.env.OnHit != nil {
		f.env.OnHit(e)
	}
}

// Active reports whether the policy checks anything.
func (f *Firewall) Active() bool {
	return f != nil && (f.policy.malware != Off || f.policy.minAge > 0 || len(f.policy.deny) > 0)
}

// Blocks reports whether the policy can refuse anything.
func (f *Firewall) Blocks() bool {
	return f != nil && (f.policy.malware == Block || f.policy.minAge > 0 || len(f.policy.deny) > 0)
}

// Refusal is the answer a package manager gets instead of a package.
type Refusal struct {
	Event  Event
	Detail string
}

func (r *Refusal) status() int {
	if r.temporary() {
		return http.StatusServiceUnavailable // package managers retry it
	}
	return http.StatusForbidden
}

// temporary reports whether the same request can succeed later.
func (r *Refusal) temporary() bool {
	return r.Event.Reason == ReasonBusy || r.Event.Reason == ReasonUnavailable
}

func (r *Refusal) body() []byte {
	// npm prints the "error" member after the status.
	b, _ := json.Marshal(map[string]any{
		"type": "about:blank", "title": "Package blocked", "status": r.status(),
		"code": CodeBlocked, "detail": r.Detail, "error": r.Detail,
	})
	return append(b, '\n')
}

func (r *Refusal) header(h http.Header) {
	h.Set("Content-Type", "application/problem+json")
	h.Set("Cache-Control", "no-store")
	if r.temporary() {
		h.Set("Retry-After", "5")
	}
}

// Write answers w with the refusal.
func (r *Refusal) Write(w http.ResponseWriter) {
	b := r.body()
	r.header(w.Header())
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(r.status())
	_, _ = w.Write(b)
}

func refusal(e Event) *Refusal {
	what := fmt.Sprintf("%s package %s", e.Ecosystem, e.Package)
	if e.Version != "" {
		what += "@" + e.Version
	}
	var why string
	switch e.Reason {
	case ReasonMalware:
		why = "it is known malware (" + e.Advisory + ")"
	case ReasonDenied:
		why = "the package rules deny it"
	case ReasonTooNew:
		why = "it was published more recently than the package rules allow; add it to age_exempt to install it now"
	case ReasonUnknownAge:
		why = "its publish time is not known, and the package rules set a minimum age"
	case ReasonUnclear:
		why = "the package it belongs to cannot be told from the request"
	case ReasonUnreadable:
		why = "its list of versions could not be read to apply the package rules"
	case ReasonUnavailable:
		why = "the registry did not send its whole list of versions; try again"
	case ReasonBusy:
		why = "too many package indexes are being checked at once; try again"
	}
	e.Blocked = true
	return &Refusal{Event: e, Detail: "Gregale blocked " + what + ": " + why}
}

// named checks what needs no publish time. version "" asks about the whole
// package. The event is set when something matched, blocked or not.
func (f *Firewall) named(eco Ecosystem, name, version string) (Event, bool) {
	if f.policy.deny.has(eco, name, version) {
		return Event{Ecosystem: eco, Package: name, Version: version, Reason: ReasonDenied, Blocked: true}, true
	}
	if f.policy.malware != Off {
		if id, ok := f.list.find(eco, name, version); ok {
			return Event{Ecosystem: eco, Package: name, Version: version, Reason: ReasonMalware, Advisory: id,
				Blocked: f.policy.malware == Block}, true
		}
	}
	return Event{}, false
}

// aged checks a version's publish time against the age rule.
func (f *Firewall) aged(eco Ecosystem, name, version string, published time.Time) (Event, bool) {
	if f.policy.minAge == 0 || f.policy.exempt.has(eco, name, version) {
		return Event{}, false
	}
	e := Event{Ecosystem: eco, Package: name, Version: version, Blocked: true}
	switch {
	case published.IsZero():
		e.Reason = ReasonUnknownAge
	case f.now().Sub(published) < f.policy.minAge:
		e.Reason = ReasonTooNew
	default:
		return Event{}, false
	}
	return e, true
}

// Request checks req, which a VM sent to host, before it goes out. A
// refusal is the answer. Otherwise req may have been changed, and check,
// when set, must see the registry's response before the VM does.
func (f *Firewall) Request(req *http.Request, host string) (check func(*http.Response), refused *Refusal) {
	if !f.Active() || !Guards(host) || (req.Method != http.MethodGet && req.Method != http.MethodHead) {
		return nil, nil
	}
	if f.policy.malware != Off && f.env.List != nil {
		now := *f
		now.list = f.env.List()
		f = &now
	}
	t := classify(host, req.URL)
	switch t.kind {
	case unclear:
		e := Event{Ecosystem: t.eco, Package: clip(t.file), Reason: ReasonUnclear}
		if !f.Blocks() {
			f.onHit(e)
			return nil, nil
		}
		return nil, f.refuse(e)
	case index:
		return f.index(req, t) //nolint:bodyclose // the proxy that got the response closes it
	case manifest:
		if e, ok := f.named(t.eco, t.name, ""); ok && e.Blocked {
			return nil, f.refuse(e)
		}
		if !f.blocksVersions(t.eco, t.name) {
			return nil, nil
		}
		plainRead(req)
		return func(resp *http.Response) { f.manifest(resp, t) }, nil
	case download:
		return f.download(req, t) //nolint:bodyclose // the proxy that got the response closes it
	}
	return nil, nil
}

func (f *Firewall) refuse(e Event) *Refusal {
	r := refusal(e)
	f.onHit(r.Event)
	return r
}

// blocksVersions reports whether a version of the package may be refused by
// name: then its index or manifest must be read.
func (f *Firewall) blocksVersions(eco Ecosystem, name string) bool {
	return len(f.policy.deny[pkgKey(eco, name)]) > 0 || f.policy.malware == Block && f.list.names(eco, name)
}

// index hides refused versions from a package's index. Report mode leaves
// indexes alone: an install that goes on to download is recorded there.
func (f *Firewall) index(req *http.Request, t target) (func(*http.Response), *Refusal) {
	if e, ok := f.named(t.eco, t.name, ""); ok && e.Blocked {
		return nil, f.refuse(e)
	}
	ages := f.policy.minAge > 0 && !f.policy.exempt.has(t.eco, t.name, "")
	if !ages && !f.blocksVersions(t.eco, t.name) {
		return nil, nil
	}
	accept := req.Header.Get("Accept")
	plainRead(req)
	if t.eco == PyPI {
		// Only the JSON index has upload times.
		req.Header.Set("Accept", pypiJSON)
		return func(resp *http.Response) { f.pypiIndex(resp, t.name, acceptsPyPIJSON(accept)) }, nil
	}
	if ages {
		// npm's short install document has no publish times.
		req.Header.Set("Accept", "application/json")
	}
	return func(resp *http.Response) { f.npmIndex(resp, t.name, ages) }, nil
}

// plainRead makes req ask for the whole document, readable, now: a cached
// copy could be from before the rules. Naming no encoding would let Go's
// transport ask for gzip, whose length says nothing of the memory needed.
func plainRead(req *http.Request) {
	for _, h := range []string{"Range", "If-Range", "If-None-Match", "If-Modified-Since"} {
		req.Header.Del(h)
	}
	req.Header.Set("Accept-Encoding", "identity")
}

// download checks a package file by its name, and by its age once the
// registry has answered.
func (f *Firewall) download(req *http.Request, t target) (func(*http.Response), *Refusal) {
	for _, r := range t.readings {
		e, ok := f.named(t.eco, r.name, r.version)
		if !ok {
			continue
		}
		if e.Blocked {
			return nil, f.refuse(e)
		}
		f.onHit(e)
		break
	}
	if f.policy.minAge == 0 {
		return nil, nil
	}
	req.Header.Del("If-None-Match")
	req.Header.Del("If-Modified-Since")
	return func(resp *http.Response) {
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			return
		}
		// A file's Last-Modified is never before its publish time: registries
		// set it when they store the file, and a later rewrite only moves it
		// forward. An old one therefore settles it; a recent one yields to
		// the time the index gave.
		published := f.publishedAt(t)
		if published.IsZero() {
			published, _ = http.ParseTime(resp.Header.Get("Last-Modified"))
		}
		var first Event
		for i, r := range t.readings {
			e, bad := f.aged(t.eco, r.name, r.version, published)
			if !bad {
				return
			}
			if i == 0 {
				first = e
			}
		}
		replace(resp, f.refuse(first))
	}, nil
}

func (f *Firewall) publishedAt(t target) time.Time {
	f.seen.mu.Lock()
	defer f.seen.mu.Unlock()
	if t.eco == PyPI {
		return f.seen.at[pypiRelease(t.file)]
	}
	r := t.readings[0]
	return f.seen.at[r.name+"@"+r.version]
}

// remember keeps the times an index gave for the downloads that follow.
func (f *Firewall) remember(times map[string]time.Time) {
	f.seen.mu.Lock()
	defer f.seen.mu.Unlock()
	if len(f.seen.at)+len(times) > publishedMax {
		clear(f.seen.at)
	}
	for k, at := range times {
		if len(f.seen.at) >= publishedMax {
			return
		}
		f.seen.at[k] = at
	}
}

func clip(s string) string {
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
