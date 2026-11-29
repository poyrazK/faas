package authdev

import (
	"crypto/rand"
	"crypto/subtle"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/crypto/bcrypt"
)

const (
	// otpTTL is GoTrue's default for codes and links.
	otpTTL = api.AuthOTPTTLSeconds * time.Second
	// recentSignIn is how fresh a sign-in must be to change a password
	// without the current one, or to delete the account (as the Auth app).
	recentSignIn = api.AuthReauthenticationSeconds * time.Second
	// refreshReuse is GoTrue's default refresh-token reuse interval.
	refreshReuse = api.AuthRefreshReuseSeconds * time.Second
	minPassword  = api.AuthPasswordMinLengthFloor
)

func gotrueRoutes() []route {
	p := regexp.MustCompile
	return []route{
		{"GET", p(`^/auth/v1/settings$`), (*Server).gotrueSettings},
		{"GET", p(`^/auth/v1/\.well-known/jwks\.json$`), func(s *Server, _ *request) (int, any) { return 200, s.st.jwks() }},
		{"GET", p(`^/auth/v1/health$`), func(*Server, *request) (int, any) { return 200, map[string]string{"name": "GoTrue (gregale auth dev)"} }},
		{"POST", p(`^/auth/v1/signup$`), (*Server).signup},
		{"POST", p(`^/auth/v1/token$`), (*Server).token},
		{"POST", p(`^/auth/v1/otp$`), (*Server).otp},
		{"POST", p(`^/auth/v1/verify$`), (*Server).verifyPost},
		{"GET", p(`^/auth/v1/verify$`), (*Server).verifyLink},
		{"POST", p(`^/auth/v1/recover$`), (*Server).recover},
		{"GET", p(`^/auth/v1/user$`), authed(func(s *Server, req *request) (int, any) { return 200, s.userJSON(req.user) })},
		{"PUT", p(`^/auth/v1/user$`), authed((*Server).updateUser)},
		{"POST", p(`^/auth/v1/logout$`), authed((*Server).logout)},
		{"POST", p(`^/auth/v1/factors$`), authed((*Server).enrollFactor)},
		{"POST", p(`^/auth/v1/factors/([^/]+)/challenge$`), authed((*Server).challengeFactor)},
		{"POST", p(`^/auth/v1/factors/([^/]+)/verify$`), authed((*Server).verifyFactor)},
		{"DELETE", p(`^/auth/v1/factors/([0-9a-f-]{36})$`), authed((*Server).deleteFactor)},
	}
}

// gotrueSettings is GoTrue's /settings: email and phone sign-in, sign-up
// open, addresses confirmed at once (nothing is sent anyway).
func (s *Server) gotrueSettings(*request) (int, any) {
	return 200, map[string]any{
		"external":           map[string]bool{"email": true, "phone": true, "anonymous_users": false, "saml": false},
		"disable_signup":     false,
		"mailer_autoconfirm": true,
		"phone_autoconfirm":  true,
		"sms_provider":       "gregale-auth-dev",
		"saml_enabled":       false,
		"passkeys_enabled":   false,
	}
}

func (s *Server) userByEmail(email string) *user {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil
	}
	for _, u := range s.st.Users {
		if u.Email == email {
			return u
		}
	}
	return nil
}

func (s *Server) userByPhone(phone string) *user {
	phone = normalizePhone(phone)
	if phone == "" {
		return nil
	}
	for _, u := range s.st.Users {
		if u.Phone == phone {
			return u
		}
	}
	return nil
}

// normalizePhone keeps the digits, as GoTrue stores numbers.
func normalizePhone(phone string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, phone)
}

// validPhone reports an E.164 number: 8 to 15 digits, not starting with 0.
func validPhone(phone string) bool {
	digits := normalizePhone(phone)
	return len(digits) >= 8 && len(digits) <= 15 && digits[0] != '0'
}

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func (s *Server) newUser(email, phone string, now time.Time) *user {
	u := &user{ID: newUUID(), Email: strings.ToLower(email), Phone: normalizePhone(phone), CreatedAt: now, UpdatedAt: now}
	if u.Email != "" {
		u.EmailConfirmedAt = &now
	}
	if u.Phone != "" {
		u.PhoneConfirmedAt = &now
	}
	s.st.Users[u.ID] = u
	_, _ = fmt.Fprintf(s.opts.Out, "auth dev: new user %s (%s)\n", firstNonEmpty(u.Email, "+"+u.Phone), u.ID)
	return u
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// newSession starts a session at aal1 signed in with method.
func (s *Server) newSession(req *request, u *user, method string) *session {
	sess := &session{
		ID: newUUID(), UserID: u.ID, AAL: "aal1", AMR: []amr{{Method: method, Timestamp: req.now.Unix()}},
		Refresh: randomHex(16), CreatedAt: req.now, SignedInAt: req.now, LastActive: req.now,
		UserAgent: req.r.UserAgent(), IP: clientIP(req.r.RemoteAddr),
	}
	s.st.Sessions[sess.ID] = sess
	now := req.now
	u.LastSignInAt = &now
	return sess
}

func clientIP(remote string) string {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return remote
	}
	return host
}

// signIn starts a session and answers GoTrue's session JSON.
func (s *Server) signIn(req *request, u *user, method string) (int, any) {
	body, err := s.tokenResponse(u, s.newSession(req, u, method), req.now)
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	return 200, body
}

func (s *Server) signup(req *request) (int, any) {
	email, password := strings.ToLower(str(req.body, "email")), secret(req.body, "password")
	if email == "" && str(req.body, "phone") != "" {
		return 501, notInEmulator("phone sign-up")
	}
	if !emailPattern.MatchString(email) {
		return 400, gotrueError(400, "validation_failed", "Unable to validate email address: invalid format")
	}
	if len(password) < minPassword {
		return 422, gotrueError(422, "weak_password", fmt.Sprintf("Password should be at least %d characters.", minPassword))
	}
	if s.userByEmail(email) != nil {
		return 422, gotrueError(422, "user_already_exists", "User already registered")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	u := s.newUser(email, "", req.now)
	u.PasswordHash = string(hash)
	if data, ok := req.body["data"].(map[string]any); ok {
		u.UserMetadata = data
	}
	return s.signIn(req, u, "password")
}

func (s *Server) token(req *request) (int, any) {
	switch req.r.URL.Query().Get("grant_type") {
	case "password":
		return s.passwordGrant(req)
	case "refresh_token":
		return s.refreshGrant(req)
	case "":
		return 400, gotrueError(400, "validation_failed", "grant_type is required")
	default:
		return 501, notInEmulator("grant_type=" + req.r.URL.Query().Get("grant_type"))
	}
}

func (s *Server) passwordGrant(req *request) (int, any) {
	u := s.userByEmail(str(req.body, "email"))
	if u == nil && str(req.body, "phone") != "" {
		u = s.userByPhone(str(req.body, "phone"))
	}
	if u == nil || u.PasswordHash == "" || bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(secret(req.body, "password"))) != nil {
		return 400, gotrueError(400, "invalid_credentials", "Invalid login credentials")
	}
	return s.signIn(req, u, "password")
}

// refreshGrant rotates the refresh token, keeping the session.
func (s *Server) refreshGrant(req *request) (int, any) {
	given := str(req.body, "refresh_token")
	for _, sess := range s.st.Sessions {
		current := given != "" && subtle.ConstantTimeCompare([]byte(sess.Refresh), []byte(given)) == 1
		reused := given != "" && sess.PrevRefresh != "" && req.now.Before(sess.PrevUntil) && subtle.ConstantTimeCompare([]byte(sess.PrevRefresh), []byte(given)) == 1
		if !current && !reused {
			continue
		}
		u := s.st.Users[sess.UserID]
		if u == nil {
			break
		}
		// A token just rotated answers with the session's current one.
		if current {
			sess.PrevRefresh, sess.PrevUntil = sess.Refresh, req.now.Add(refreshReuse)
			sess.Refresh = randomHex(16)
		}
		sess.LastActive = req.now
		body, err := s.tokenResponse(u, sess, req.now)
		if err != nil {
			return 500, gotrueError(500, "unexpected_failure", err.Error())
		}
		return 200, body
	}
	return 400, gotrueError(400, "refresh_token_not_found", "Invalid Refresh Token: Refresh Token Not Found")
}

// newCode makes a sign-in code (the test code for test addresses) and a
// link token for u.
func (s *Server) newCode(u *user, kind, address string, now time.Time, test bool) (code, link string) {
	code = s.opts.TestCode
	if !test {
		n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(api.AuthOTPDigits), nil))
		if err != nil {
			panic(err)
		}
		code = fmt.Sprintf("%0*d", api.AuthOTPDigits, n.Int64())
	}
	link = randomHex(20)
	s.st.OTPs[link] = &sentCode{UserID: u.ID, Kind: kind, Code: code, Address: address, ExpiresAt: now.Add(otpTTL)}
	return code, link
}

// returnTo is where a link may send people: the redirect when allowed,
// else the site URL (the hosted pages' rule).
func (s *Server) returnTo(target string) string {
	if target != "" && s.allowedRedirect(target) {
		return target
	}
	return s.opts.SiteURL
}

func (s *Server) allowedRedirect(target string) bool {
	t, err := url.Parse(target)
	if err != nil || t.User != nil || (t.Scheme != "http" && t.Scheme != "https") {
		return false
	}
	bases := append([]string{s.opts.SiteURL, s.opts.Origin + "/ui/"}, s.opts.RedirectURLs...)
	for _, base := range bases {
		b, err := url.Parse(base)
		if err != nil || b.Scheme != t.Scheme || b.Host != t.Host {
			continue
		}
		prefix := b.Path
		if !strings.HasSuffix(prefix, "/") {
			prefix += "/"
		}
		if t.Path == b.Path || strings.HasPrefix(t.Path, prefix) || b.Path == "" || b.Path == "/" {
			return true
		}
	}
	return false
}

func (s *Server) linkURL(link, kind, redirect string) string {
	q := url.Values{"token": {link}, "type": {kind}, "redirect_to": {s.returnTo(redirect)}}
	return s.opts.Origin + "/auth/v1/verify?" + q.Encode()
}

func (s *Server) otp(req *request) (int, any) {
	email, phone := str(req.body, "email"), str(req.body, "phone")
	create := req.body["create_user"] != false
	var u *user
	switch {
	case email != "":
		u = s.userByEmail(email)
	case phone != "":
		u = s.userByPhone(phone)
	default:
		return 400, gotrueError(400, "validation_failed", "An email address or phone number is required")
	}
	if u == nil && !create {
		return 422, gotrueError(422, "otp_disabled", "Signups not allowed for otp")
	}
	if u == nil && email != "" && !emailPattern.MatchString(email) {
		return 400, gotrueError(400, "validation_failed", "Unable to validate email address: invalid format")
	}
	if u == nil && email == "" && !validPhone(phone) {
		return 400, gotrueError(400, "validation_failed", "Invalid phone number format (E.164 required)")
	}
	if u == nil {
		u = s.newUser(email, phone, req.now)
	}
	if email != "" {
		code, link := s.newCode(u, "magiclink", u.Email, req.now, testEmail(u.Email))
		s.send(u.Email, "Sign-in link", fmt.Sprintf("code %s, or open %s", code, s.linkURL(link, "magiclink", req.r.URL.Query().Get("redirect_to"))))
	} else {
		code, _ := s.newCode(u, "sms", u.Phone, req.now, testPhone(u.Phone))
		s.send("+"+u.Phone, "Text message", "Your code is "+code)
	}
	return 200, map[string]any{}
}

func (s *Server) recover(req *request) (int, any) {
	if u := s.userByEmail(str(req.body, "email")); u != nil {
		_, link := s.newCode(u, "recovery", u.Email, req.now, testEmail(u.Email))
		s.send(u.Email, "Reset your password", "open "+s.linkURL(link, "recovery", req.r.URL.Query().Get("redirect_to")))
	}
	return 200, map[string]any{}
}

// consume finds the unexpired code or link matching the request and
// removes it, so each works once.
func (s *Server) consume(req *request, kinds ...string) *sentCode {
	link, code := str(req.body, "token_hash"), str(req.body, "token")
	address := strings.ToLower(firstNonEmpty(str(req.body, "email"), normalizePhone(str(req.body, "phone"))))
	for key, o := range s.st.OTPs {
		if req.now.After(o.ExpiresAt) {
			delete(s.st.OTPs, key)
			continue
		}
		kindOK := false
		for _, k := range kinds {
			kindOK = kindOK || o.Kind == k
		}
		byLink := link != "" && subtle.ConstantTimeCompare([]byte(key), []byte(link)) == 1
		byCode := code != "" && address != "" && o.Address == address && subtle.ConstantTimeCompare([]byte(o.Code), []byte(code)) == 1
		if kindOK && (byLink || byCode) {
			delete(s.st.OTPs, key)
			return o
		}
	}
	return nil
}

// verifyKinds maps GoTrue's verify types to the codes that satisfy them.
var verifyKinds = map[string][]string{
	"email": {"magiclink", "signup", "email_change"}, "magiclink": {"magiclink"}, "signup": {"magiclink", "signup"},
	"recovery": {"recovery"}, "email_change": {"email_change"}, "sms": {"sms"}, "invite": {"magiclink"},
}

func (s *Server) verifyPost(req *request) (int, any) {
	kinds, ok := verifyKinds[str(req.body, "type")]
	if !ok {
		return 400, gotrueError(400, "validation_failed", "Verify requires a verification type")
	}
	o := s.consume(req, kinds...)
	if o == nil {
		// As on a real Auth app, an existing test user's test code signs in
		// with no code sent first (testusers.mjs testVerifyBody).
		if u := s.testCodeUser(req); u != nil {
			method := "otp"
			if str(req.body, "type") == "recovery" {
				method = "recovery"
			}
			return s.signIn(req, u, method)
		}
		return 403, gotrueError(403, "otp_expired", "Token has expired or is invalid")
	}
	return s.completeOTP(req, o)
}

// testCodeUser returns the existing test user an email /verify with the test
// code names, or nil.
func (s *Server) testCodeUser(req *request) *user {
	switch str(req.body, "type") {
	case "email", "magiclink", "signup", "recovery":
	default:
		return nil
	}
	email := strings.ToLower(str(req.body, "email"))
	if !testEmail(email) || subtle.ConstantTimeCompare([]byte(str(req.body, "token")), []byte(s.opts.TestCode)) != 1 {
		return nil
	}
	return s.userByEmail(email)
}

// completeOTP applies a used code (confirming an email change) and signs in.
func (s *Server) completeOTP(req *request, o *sentCode) (int, any) {
	u := s.st.Users[o.UserID]
	if u == nil {
		return 403, gotrueError(403, "otp_expired", "Token has expired or is invalid")
	}
	if o.Kind == "email_change" && u.PendingEmail != "" {
		// Another user may have taken the address since the change was asked.
		if other := s.userByEmail(u.PendingEmail); other != nil && other.ID != u.ID {
			u.PendingEmail = ""
			return 422, gotrueError(422, "email_exists", "A user with this email address has already been registered")
		}
		u.Email, u.PendingEmail, u.UpdatedAt = u.PendingEmail, "", req.now
	}
	method := map[string]string{"sms": "otp", "recovery": "recovery", "email_change": "email/signup"}[o.Kind]
	return s.signIn(req, u, firstNonEmpty(method, "otp"))
}

// verifyLink follows a link from a message: it signs in and returns to the
// redirect with the session in the fragment, as GoTrue does.
func (s *Server) verifyLink(req *request) (int, any) {
	q := req.r.URL.Query()
	kind := q.Get("type")
	req.body = map[string]any{"token_hash": q.Get("token")}
	target := s.returnTo(q.Get("redirect_to"))
	o := s.consume(req, verifyKinds[kind]...)
	if o == nil {
		return 303, redirectTo(target + "#" + url.Values{"error": {"access_denied"}, "error_code": {"otp_expired"}, "error_description": {"Email link is invalid or has expired"}}.Encode())
	}
	status, body := s.completeOTP(req, o)
	session, ok := body.(map[string]any)
	if status != 200 || !ok {
		return status, body
	}
	fragment := url.Values{
		"access_token": {session["access_token"].(string)}, "refresh_token": {session["refresh_token"].(string)},
		"expires_in": {fmt.Sprint(session["expires_in"])}, "expires_at": {fmt.Sprint(session["expires_at"])},
		"token_type": {"bearer"}, "type": {kind},
	}
	return 303, redirectTo(target + "#" + fragment.Encode())
}

func (s *Server) updateUser(req *request) (int, any) {
	// As in GoTrue, a refused field changes nothing: the email is checked
	// and the password set before metadata is written.
	u := req.user
	if phone := normalizePhone(str(req.body, "phone")); phone != "" && phone != u.Phone {
		return 501, notInEmulator("phone change")
	}
	email := strings.ToLower(str(req.body, "email"))
	changeEmail := email != "" && email != u.Email
	if changeEmail && !emailPattern.MatchString(email) {
		return 400, gotrueError(400, "validation_failed", "Unable to validate email address: invalid format")
	}
	if changeEmail && s.userByEmail(email) != nil {
		return 422, gotrueError(422, "email_exists", "A user with this email address has already been registered")
	}
	if password := secret(req.body, "password"); password != "" {
		if status, body := s.setPassword(req, password); status != 0 {
			return status, body
		}
	}
	if data, ok := req.body["data"].(map[string]any); ok {
		if u.UserMetadata == nil {
			u.UserMetadata = map[string]any{}
		}
		for k, v := range data {
			u.UserMetadata[k] = v
		}
	}
	if changeEmail {
		u.PendingEmail = email
		// A real Auth app does not take the test code for an email change,
		// so neither does the emulator: the link confirms it.
		_, link := s.newCode(u, "email_change", email, req.now, false)
		s.send(email, "Confirm your new email address", "open "+s.linkURL(link, "email_change", ""))
	}
	u.UpdatedAt = req.now
	return 200, s.userJSON(u)
}

// setPassword needs the current password unless the session is a recent
// sign-in, came from a recovery link, or the user has none yet.
func (s *Server) setPassword(req *request, password string) (int, any) {
	u, sess := req.user, req.sess
	if len(password) < minPassword {
		return 422, gotrueError(422, "weak_password", fmt.Sprintf("Password should be at least %d characters.", minPassword))
	}
	recovery := len(sess.AMR) > 0 && sess.AMR[len(sess.AMR)-1].Method == "recovery"
	if u.PasswordHash != "" && !recovery && req.now.Sub(sess.SignedInAt) > recentSignIn {
		current := secret(req.body, "current_password")
		if current == "" {
			return 400, gotrueError(400, "current_password_required", "Current password required when setting new password.")
		}
		if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(current)) != nil {
			return 400, gotrueError(400, "current_password_invalid", "Current password is invalid.")
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	u.PasswordHash = string(hash)
	return 0, nil
}

func (s *Server) logout(req *request) (int, any) {
	scope := req.r.URL.Query().Get("scope")
	if scope != "" && scope != "global" && scope != "local" && scope != "others" {
		return 400, gotrueError(400, "validation_failed", "Unsupported logout scope "+strconv.Quote(scope))
	}
	for id, sess := range s.st.Sessions {
		if sess.UserID != req.user.ID {
			continue
		}
		mine := id == req.sess.ID
		if (scope == "local" && mine) || (scope == "others" && !mine) || scope == "" || scope == "global" {
			delete(s.st.Sessions, id)
		}
	}
	return 204, nil
}

func appMetadata(u *user) map[string]any {
	providers := []string{}
	if u.Email != "" {
		providers = append(providers, "email")
	}
	if u.Phone != "" {
		providers = append(providers, "phone")
	}
	provider := "email"
	if len(providers) > 0 {
		provider = providers[0]
	}
	return map[string]any{"provider": provider, "providers": providers}
}

func userMetadata(u *user) map[string]any {
	if u.UserMetadata == nil {
		return map[string]any{}
	}
	return u.UserMetadata
}

// userJSON is GoTrue's user object.
func (s *Server) userJSON(u *user) map[string]any {
	identities := []map[string]any{}
	if u.Email != "" {
		identities = append(identities, map[string]any{"identity_id": u.ID, "id": u.ID, "user_id": u.ID, "provider": "email",
			"identity_data": map[string]any{"sub": u.ID, "email": u.Email, "email_verified": true}, "created_at": u.CreatedAt, "updated_at": u.UpdatedAt})
	}
	factors := []map[string]any{}
	for _, f := range u.Factors {
		factors = append(factors, map[string]any{"id": f.ID, "factor_type": "totp", "status": f.Status, "friendly_name": f.FriendlyName, "created_at": f.CreatedAt, "updated_at": f.UpdatedAt})
	}
	out := map[string]any{
		"id": u.ID, "aud": "authenticated", "role": "authenticated", "email": u.Email, "phone": u.Phone,
		"email_confirmed_at": u.EmailConfirmedAt, "phone_confirmed_at": u.PhoneConfirmedAt, "confirmed_at": firstTime(u.EmailConfirmedAt, u.PhoneConfirmedAt),
		"last_sign_in_at": u.LastSignInAt, "app_metadata": appMetadata(u), "user_metadata": userMetadata(u),
		"identities": identities, "factors": factors, "created_at": u.CreatedAt, "updated_at": u.UpdatedAt, "is_anonymous": false, "is_sso_user": false,
	}
	if u.PendingEmail != "" {
		out["new_email"] = u.PendingEmail
	}
	return out
}

func firstTime(times ...*time.Time) *time.Time {
	for _, t := range times {
		if t != nil {
			return t
		}
	}
	return nil
}
