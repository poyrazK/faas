package authdev

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// loopbackHost reports a Host header naming localhost or a loopback address.
func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Options configure an emulator.
type Options struct {
	// Origin is where the emulator is reached, http://localhost:PORT.
	Origin string
	// App names the application on the hosted pages.
	App string
	// SiteURL and RedirectURLs are where sign-ins may return, as on a real
	// Auth app.
	SiteURL      string
	RedirectURLs []string
	// StatePath keeps users, sessions and the signing key across restarts;
	// empty keeps them in memory. Reset starts empty.
	StatePath string
	Reset     bool
	// TestCode is the code test addresses receive (ADR-20261129091127).
	TestCode string
	// OrgClaims puts the active organization in tokens (org_* claims).
	OrgClaims bool
	// Roles and Policies are the authorization file's (gregale auth authz);
	// the built-in roles are always present.
	Roles    map[string][]string
	Policies []Policy
	// UI holds the hosted pages: index.html, app.js and style.css.
	UI fs.FS
	// Out receives the messages a real Auth app would send.
	Out io.Writer
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
}

// Policy maps an action on a resource kind to a permission.
type Policy struct {
	Action     string `json:"action"`
	Resource   string `json:"resource"`
	Permission string `json:"permission"`
}

// Server is an emulated Auth app.
type Server struct {
	opts   Options
	mu     sync.Mutex
	st     *state
	routes []route
}

type route struct {
	method  string
	pattern *regexp.Regexp
	handler func(*Server, *request) (int, any)
}

// request is one API call with its path parameters and, for routes that
// need one, the caller's verified session.
type request struct {
	r      *http.Request
	params []string
	body   map[string]any
	now    time.Time
	user   *user
	sess   *session
}

var builtinRoles = map[string][]string{"owner": {"*"}, "admin": {"members:manage", "org:read"}, "member": {"org:read"}}

// New starts an emulator from opts, loading or creating its state.
func New(opts Options) (*Server, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}
	if opts.App == "" {
		opts.App = "your app"
	}
	if !testCodePattern.MatchString(opts.TestCode) {
		return nil, fmt.Errorf("test code must be %d to %d digits", api.AuthTestCodeMinDigits, api.AuthTestCodeMaxDigits)
	}
	// As a real Auth app applies AUTH_AUTHZ: owner is fixed, and an owner's
	// own admin or member role replaces the built-in one.
	if _, ok := opts.Roles["owner"]; ok {
		return nil, errors.New("the owner role is fixed; define other roles in the authz file (owner_role_fixed)")
	}
	roles := map[string][]string{}
	for name, perms := range builtinRoles {
		roles[name] = perms
	}
	for name, perms := range opts.Roles {
		roles[name] = perms
	}
	opts.Roles = roles
	st, err := loadState(opts.StatePath, opts.Reset)
	if err != nil {
		return nil, err
	}
	s := &Server{opts: opts, st: st}
	s.routes = append(gotrueRoutes(), authzRoutes()...)
	return s, s.st.save(opts.StatePath)
}

func (s *Server) issuer() string { return s.opts.Origin + "/auth/v1" }

// KeyID names the signing key, for the start-up banner.
func (s *Server) KeyID() string { return s.st.kid() }

// ServeHTTP answers the hosted pages, the settings and the APIs.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A page that rebinds its own name to 127.0.0.1 would be same-origin
	// with the emulator; only loopback names are answered.
	if !loopbackHost(r.Host) {
		writeJSON(w, http.StatusMisdirectedRequest, problem(http.StatusMisdirectedRequest, "host_not_allowed"))
		return
	}
	// A page on another site can still send a simple request (text/plain,
	// no preflight) to localhost; it carries its Origin, which is refused.
	if origin := r.Header.Get("Origin"); origin != "" && !loopbackOrigin(origin) {
		writeJSON(w, http.StatusForbidden, problem(http.StatusForbidden, "origin_not_allowed"))
		return
	}
	s.cors(w, r)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	path := r.URL.Path
	switch {
	case path == "/healthz":
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case path == "/ui" || strings.HasPrefix(path, "/ui/"):
		s.serveUI(w, r)
	case path == "/settings/v1" && r.Method == http.MethodGet:
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, http.StatusOK, s.publicSettings())
	default:
		s.serveAPI(w, r)
	}
}

// cors lets local pages on any loopback origin call the emulator, as a real
// Auth app lets its site and redirect origins.
func (s *Server) cors(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" || !loopbackOrigin(origin) {
		return
	}
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Vary", "Origin")
	h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "authorization, content-type, apikey, x-client-info")
	h.Set("Access-Control-Max-Age", "600")
}

func loopbackOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	host := u.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	for _, rt := range s.routes {
		m := rt.pattern.FindStringSubmatch(r.URL.Path)
		if m == nil || rt.method != r.Method {
			continue
		}
		req := &request{r: r, params: m[1:]}
		if r.Body != nil && r.ContentLength != 0 && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
			if err := json.NewDecoder(io.LimitReader(r.Body, api.AuthMaxRequestBytes)).Decode(&req.body); err != nil && err != io.EOF {
				writeJSON(w, http.StatusBadRequest, gotrueError(400, "bad_json", "The request body is not JSON."))
				return
			}
		}
		if req.body == nil {
			req.body = map[string]any{}
		}
		s.mu.Lock()
		req.now = s.opts.Now()
		status, body := rt.handler(s, req)
		var err error
		// Reads (JWKS, settings, GET /user, lists) change nothing worth a
		// write but a session's last activity, which the next write keeps.
		// GET /verify consumes a link, so it is saved.
		if r.Method != http.MethodGet || r.URL.Path == "/auth/v1/verify" {
			err = s.st.save(s.opts.StatePath)
		}
		s.mu.Unlock()
		if err != nil {
			_, _ = fmt.Fprintf(s.opts.Out, "auth dev: cannot save state: %v\n", err)
		}
		if redirect, ok := body.(redirectTo); ok {
			http.Redirect(w, r, string(redirect), http.StatusSeeOther)
			return
		}
		writeJSON(w, status, body)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/auth/v1/") || strings.HasPrefix(r.URL.Path, "/authz/v1/") {
		writeJSON(w, http.StatusNotImplemented, notInEmulator(r.Method+" "+r.URL.Path))
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]any{"status": 404, "code": "not_found"})
}

// redirectTo makes a handler answer 303 to the URL.
type redirectTo string

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Cache-Control", "no-store")
	if status == http.StatusNoContent || body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// gotrueError is GoTrue's error JSON, which the SDK and the pages read.
func gotrueError(status int, code, msg string) map[string]any {
	return map[string]any{"code": status, "error_code": code, "msg": msg}
}

// problem is the Auth app front's error JSON (/authz/v1).
func problem(status int, code string) map[string]any {
	return map[string]any{"status": status, "code": code}
}

func notInEmulator(feature string) map[string]any {
	return map[string]any{"status": 501, "code": "not_in_emulator", "error_code": "not_in_emulator",
		"msg": feature + " is not in gregale auth dev; use a deployed Auth app for it", "docs_url": "https://gregale.dev/docs/application-auth#local-development"}
}

// authenticate reads the bearer token and finds its live session.
func (s *Server) authenticate(req *request) (int, any) {
	header := req.r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok {
		return 401, gotrueError(401, "no_authorization", "This endpoint requires a Bearer token.")
	}
	claims, err := s.st.verify(strings.TrimSpace(token), s.issuer(), req.now)
	if err != nil {
		return 401, gotrueError(401, "bad_jwt", "invalid JWT")
	}
	sid, _ := claims["session_id"].(string)
	sess := s.st.Sessions[sid]
	if sess == nil {
		return 401, gotrueError(401, "session_not_found", "Session from session_id claim in JWT does not exist")
	}
	u := s.st.Users[sess.UserID]
	if u == nil {
		return 401, gotrueError(401, "user_not_found", "User from sub claim in JWT does not exist")
	}
	sess.LastActive = req.now
	req.user, req.sess = u, sess
	return 0, nil
}

// authed wraps a handler that needs a signed-in caller.
func authed(h func(*Server, *request) (int, any)) func(*Server, *request) (int, any) {
	return func(s *Server, req *request) (int, any) {
		if status, body := s.authenticate(req); status != 0 {
			return status, body
		}
		return h(s, req)
	}
}

// send prints a message a real Auth app would email or text.
func (s *Server) send(to, subject, detail string) {
	_, _ = fmt.Fprintf(s.opts.Out, "\n  ✉  %s → %s\n     %s\n\n", subject, to, detail)
}

var testCodePattern = regexp.MustCompile(fmt.Sprintf(`^[0-9]{%d,%d}$`, api.AuthTestCodeMinDigits, api.AuthTestCodeMaxDigits))

// testEmail reports an address under the reserved .test top-level domain.
func testEmail(email string) bool { return TestEmail(email) }

// testEmailPattern is the Auth app's (testusers.mjs): labels of letters,
// digits and hyphens under .test.
var testEmailPattern = regexp.MustCompile(`(?i)^[^@\s]+@([a-z0-9-]+\.)*[a-z0-9-]+\.test$`)

// TestEmail reports a test email address as a real Auth app reads it.
func TestEmail(email string) bool { return testEmailPattern.MatchString(strings.TrimSpace(email)) }

// testPhone reports a number in +1 555 555 0100 to 0199: the 555 area code
// is unassigned and 555-01xx lines are reserved for fiction.
func testPhone(phone string) bool {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
	return len(digits) == 11 && strings.HasPrefix(digits, "155555501")
}

func str(body map[string]any, key string) string {
	v, _ := body[key].(string)
	return strings.TrimSpace(v)
}

// secret reads a password as given: GoTrue does not trim them.
func secret(body map[string]any, key string) string {
	v, _ := body[key].(string)
	return v
}
