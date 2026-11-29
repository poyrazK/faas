package authdev_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/onebox-faas/faas/pkg/authdev"
)

const origin = "http://localhost:9999"

type emu struct {
	t   *testing.T
	srv *authdev.Server
	out *bytes.Buffer
	now time.Time
}

func newEmu(t *testing.T, mutate ...func(*authdev.Options)) *emu {
	t.Helper()
	e := &emu{t: t, out: &bytes.Buffer{}, now: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	opts := authdev.Options{
		Origin: origin, App: "Shop", SiteURL: "http://localhost:3000", RedirectURLs: []string{"http://localhost:5173/callback"},
		StatePath: filepath.Join(t.TempDir(), "auth-dev.json"), TestCode: "424242", OrgClaims: true, Out: e.out,
		Now:      func() time.Time { return e.now },
		UI:       fstest.MapFS{"index.html": {Data: []byte("<!doctype html><script src=/ui/app.js></script>")}, "app.js": {Data: []byte("main()")}},
		Roles:    map[string][]string{"editor": {"org:read", "doc:write"}},
		Policies: []authdev.Policy{{Action: "write", Resource: "doc", Permission: "doc:write"}, {Action: "read", Resource: "doc", Permission: "org:read"}},
	}
	for _, m := range mutate {
		m(&opts)
	}
	srv, err := authdev.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	return e
}

// call sends a request and decodes a JSON answer.
func (e *emu) call(method, path, token string, body any) (int, map[string]any, http.Header) {
	e.t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, origin+path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func (e *emu) must(status int, method, path, token string, body any) map[string]any {
	e.t.Helper()
	got, out, _ := e.call(method, path, token, body)
	if got != status {
		e.t.Fatalf("%s %s: %d %v, want %d", method, path, got, out, status)
	}
	return out
}

func (e *emu) signUp(email string) map[string]any {
	return e.must(200, "POST", "/auth/v1/signup", "", map[string]string{"email": email, "password": "correct horse"})
}

// claimsOf verifies an access token against the emulator's JWKS the way the
// SDK verifiers do and returns its claims.
func (e *emu) claimsOf(token string) map[string]any {
	e.t.Helper()
	jwks := e.must(200, "GET", "/auth/v1/.well-known/jwks.json", "", nil)
	key := jwks["keys"].([]any)[0].(map[string]any)
	parts := strings.Split(token, ".")
	var head map[string]any
	raw, _ := base64.RawURLEncoding.DecodeString(parts[0])
	_ = json.Unmarshal(raw, &head)
	if head["alg"] != "ES256" || head["kid"] != key["kid"] {
		e.t.Fatalf("header %v does not match key %v", head, key["kid"])
	}
	x, _ := base64.RawURLEncoding.DecodeString(key["x"].(string))
	y, _ := base64.RawURLEncoding.DecodeString(key["y"].(string))
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	if err != nil {
		e.t.Fatalf("jwks key: %v", err)
	}
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		e.t.Fatal("signature does not verify")
	}
	var claims map[string]any
	raw, _ = base64.RawURLEncoding.DecodeString(parts[1])
	_ = json.Unmarshal(raw, &claims)
	return claims
}

func TestPasswordSessionLifecycle(t *testing.T) {
	e := newEmu(t)
	session := e.signUp("Ann@Example.com")
	claims := e.claimsOf(session["access_token"].(string))
	for key, want := range map[string]any{"iss": origin + "/auth/v1", "aud": "authenticated", "role": "authenticated", "email": "ann@example.com", "aal": "aal1"} {
		if claims[key] != want {
			t.Errorf("claim %s = %v, want %v", key, claims[key], want)
		}
	}
	if claims["exp"].(float64)-claims["iat"].(float64) != 600 || claims["session_id"] == nil || claims["sub"] == nil {
		t.Errorf("claims %v: want a 10-minute token with session_id and sub", claims)
	}
	if code, out, _ := e.call("POST", "/auth/v1/token?grant_type=password", "", map[string]string{"email": "ann@example.com", "password": "wrong"}); code != 400 || out["error_code"] != "invalid_credentials" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	signedIn := e.must(200, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"email": "ann@example.com", "password": "correct horse"})
	token := signedIn["access_token"].(string)
	if user := e.must(200, "GET", "/auth/v1/user", token, nil); user["email"] != "ann@example.com" || len(user["identities"].([]any)) != 1 {
		t.Fatalf("user %v", user)
	}
	refreshed := e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": signedIn["refresh_token"].(string)})
	if refreshed["refresh_token"] == signedIn["refresh_token"] {
		t.Fatal("refresh token was not rotated")
	}
	// Past the reuse interval the rotated token is refused.
	e.now = e.now.Add(time.Minute)
	e.must(400, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": signedIn["refresh_token"].(string)})
	sessions := e.must(200, "GET", "/authz/v1/sessions", token, nil)["sessions"].([]any)
	if len(sessions) != 2 {
		t.Fatalf("want 2 sessions, got %v", sessions)
	}
	e.must(204, "POST", "/auth/v1/logout?scope=others", token, nil)
	if got := e.must(200, "GET", "/authz/v1/sessions", token, nil)["sessions"].([]any); len(got) != 1 {
		t.Fatalf("logout others left %v", got)
	}
	e.must(204, "POST", "/auth/v1/logout?scope=local", token, nil)
	e.must(401, "GET", "/auth/v1/user", token, nil)
	e.must(422, "POST", "/auth/v1/signup", "", map[string]string{"email": "ann@example.com", "password": "correct horse"})
	e.must(422, "POST", "/auth/v1/signup", "", map[string]string{"email": "bob@example.com", "password": "short"})
}

var linkPattern = regexp.MustCompile(`open (http://\S+)`)

func TestTestAddressesGetTheTestCodeAndLinksReturnWithASession(t *testing.T) {
	e := newEmu(t)
	e.must(200, "POST", "/auth/v1/otp?redirect_to="+url.QueryEscape("http://localhost:5173/callback/x"), "", map[string]any{"email": "ann@shop.test", "create_user": true})
	if !strings.Contains(e.out.String(), "code 424242") {
		t.Fatalf("a test address gets the test code: %s", e.out)
	}
	session := e.must(200, "POST", "/auth/v1/verify", "", map[string]string{"type": "email", "email": "ann@shop.test", "token": "424242"})
	if session["access_token"] == nil {
		t.Fatal("code did not sign in")
	}
	// The test code keeps working for an existing test user, as on a real app.
	e.must(200, "POST", "/auth/v1/verify", "", map[string]string{"type": "email", "email": "ann@shop.test", "token": "424242"})

	e.out.Reset()
	e.must(200, "POST", "/auth/v1/otp?redirect_to="+url.QueryEscape("https://evil.example/"), "", map[string]any{"email": "bob@example.com", "create_user": true})
	if strings.Contains(e.out.String(), "424242") {
		t.Fatal("a real address got the test code")
	}
	link := linkPattern.FindStringSubmatch(e.out.String())[1]
	req := httptest.NewRequest("GET", link, nil)
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	location := rec.Header().Get("Location")
	if rec.Code != 303 || !strings.HasPrefix(location, "http://localhost:3000#access_token=") || !strings.Contains(location, "type=magiclink") {
		t.Fatalf("link: %d %s (a disallowed redirect returns to the site URL)", rec.Code, location)
	}
	e.must(422, "POST", "/auth/v1/otp", "", map[string]any{"email": "nobody@example.com", "create_user": false})
}

func TestPhoneCodes(t *testing.T) {
	e := newEmu(t)
	e.must(200, "POST", "/auth/v1/otp", "", map[string]any{"phone": "+1 555 555 0142", "channel": "sms", "create_user": true})
	session := e.must(200, "POST", "/auth/v1/verify", "", map[string]string{"type": "sms", "phone": "+15555550142", "token": "424242"})
	if e.claimsOf(session["access_token"].(string))["phone"] != "15555550142" {
		t.Fatal("phone claim")
	}
}

func TestAuthenticatorAppRaisesTheSessionToAAL2(t *testing.T) {
	e := newEmu(t)
	signedUp := e.signUp("ann@example.com")
	token := signedUp["access_token"].(string)
	enrolled := e.must(200, "POST", "/auth/v1/factors", token, map[string]string{"factor_type": "totp"})
	secret := enrolled["totp"].(map[string]any)["secret"].(string)
	if !strings.HasPrefix(enrolled["totp"].(map[string]any)["qr_code"].(string), "data:image/png;base64,") {
		t.Fatal("qr_code is not an image URL")
	}
	id := enrolled["id"].(string)
	challenge := e.must(200, "POST", "/auth/v1/factors/"+id+"/challenge", token, map[string]any{})
	e.must(422, "POST", "/auth/v1/factors/"+id+"/verify", token, map[string]string{"challenge_id": challenge["id"].(string), "code": "000000"})
	// Codes are checked at the emulator's clock, not the wall clock.
	code, _ := totp.GenerateCode(secret, e.now)
	verified := e.must(200, "POST", "/auth/v1/factors/"+id+"/verify", token, map[string]string{"challenge_id": challenge["id"].(string), "code": code})
	if e.claimsOf(verified["access_token"].(string))["aal"] != "aal2" {
		t.Fatal("verify did not raise the session to aal2")
	}
	// Another tab holding the pre-MFA refresh token keeps working briefly.
	e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": signedUp["refresh_token"].(string)})
	factors := e.must(200, "GET", "/auth/v1/user", token, nil)["factors"].([]any)
	if len(factors) != 1 || factors[0].(map[string]any)["status"] != "verified" {
		t.Fatalf("factors %v", factors)
	}
	fresh := e.must(200, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"email": "ann@example.com", "password": "correct horse"})["access_token"].(string)
	e.must(403, "DELETE", "/auth/v1/factors/"+id, fresh, nil)
	e.must(200, "DELETE", "/auth/v1/factors/"+id, verified["access_token"].(string), nil)
}

func TestOrganizationsInvitationsClaimsAndAuthorize(t *testing.T) {
	e := newEmu(t)
	owner := e.signUp("owner@example.com")
	ownerToken := owner["access_token"].(string)
	org := e.must(201, "POST", "/authz/v1/orgs", ownerToken, map[string]string{"slug": "acme", "name": "Acme"})
	orgID := org["id"].(string)
	e.must(409, "POST", "/authz/v1/orgs", ownerToken, map[string]string{"slug": "acme", "name": "Acme"})
	e.must(201, "POST", "/authz/v1/orgs/"+orgID+"/invitations", ownerToken, map[string]string{"email": "ed@example.com", "role": "editor"})
	token := regexp.MustCompile(`invitation#token=([0-9a-f]+)`).FindStringSubmatch(e.out.String())[1]
	ed := e.signUp("ed@example.com")
	edToken := ed["access_token"].(string)
	if joined := e.must(200, "POST", "/authz/v1/invitations/accept", edToken, map[string]string{"token": token}); joined["role"] != "editor" {
		t.Fatalf("joined %v", joined)
	}
	e.must(403, "POST", "/authz/v1/orgs/"+orgID+"/invitations", edToken, map[string]string{"email": "x@example.com", "role": "member"})
	e.must(200, "POST", "/authz/v1/active-organization", edToken, map[string]string{"org": orgID})
	refreshed := e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": ed["refresh_token"].(string)})
	claims := e.claimsOf(refreshed["access_token"].(string))
	if claims["org_id"] != orgID || claims["org_slug"] != "acme" || claims["org_role"] != "editor" {
		t.Fatalf("org claims %v", claims)
	}
	for _, c := range []struct {
		token, action string
		want          bool
	}{{edToken, "write", true}, {edToken, "delete", false}, {ownerToken, "write", true}} {
		got := e.must(200, "POST", "/authz/v1/authorize", c.token, map[string]string{"action": c.action, "resource": "org/" + orgID + "/doc/1"})
		if got["allowed"] != c.want {
			t.Errorf("authorize %s: %v, want %v", c.action, got, c.want)
		}
	}
	members := e.must(200, "GET", "/authz/v1/orgs/"+orgID+"/members", edToken, nil)["members"].([]any)
	if len(members) != 2 {
		t.Fatalf("members %v", members)
	}
	ownerID := e.claimsOf(ownerToken)["sub"].(string)
	e.must(409, "DELETE", "/authz/v1/orgs/"+orgID+"/members/"+ownerID, ownerToken, nil)
	if got, out, _ := e.call("DELETE", "/authz/v1/account", ownerToken, nil); got != 409 || out["code"] != "last_owner" {
		t.Fatalf("last owner deleting the account: %d %v", got, out)
	}
}

func TestTestSessionsOnlyForTestAddresses(t *testing.T) {
	e := newEmu(t)
	session := e.must(200, "POST", "/admin/v1/test-sessions", "", map[string]string{"email": "ci@shop.test"})
	if e.claimsOf(session["access_token"].(string))["email"] != "ci@shop.test" {
		t.Fatal("test session for the wrong user")
	}
	e.must(400, "POST", "/admin/v1/test-sessions", "", map[string]string{"email": "ann@example.com"})
	e.must(200, "POST", "/admin/v1/test-sessions", "", map[string]string{"phone": "+15555550199"})
	e.must(400, "POST", "/admin/v1/test-sessions", "", map[string]string{"phone": "+15555550200"})
	// Exactly one address, as on a real Auth app.
	e.must(400, "POST", "/admin/v1/test-sessions", "", map[string]string{"email": "ann@example.com", "phone": "+15555550100"})
	e.must(400, "POST", "/admin/v1/test-sessions", "", map[string]string{})
}

func TestStateSurvivesARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	first := newEmu(t, func(o *authdev.Options) { o.StatePath = path })
	token := first.signUp("ann@example.com")["access_token"].(string)
	second := newEmu(t, func(o *authdev.Options) { o.StatePath = path })
	if second.srv.KeyID() != first.srv.KeyID() {
		t.Fatal("signing key changed across a restart")
	}
	second.must(200, "GET", "/auth/v1/user", token, nil)
	reset := newEmu(t, func(o *authdev.Options) { o.StatePath = path; o.Reset = true })
	reset.must(401, "GET", "/auth/v1/user", token, nil)
}

func TestUnsupportedFeaturesSay501AndCORSIsLoopbackOnly(t *testing.T) {
	e := newEmu(t)
	if code, out, _ := e.call("POST", "/auth/v1/sso", "", map[string]string{"domain": "acme.com"}); code != 501 || out["code"] != "not_in_emulator" {
		t.Fatalf("sso: %d %v", code, out)
	}
	for originHeader, allowed := range map[string]bool{"http://localhost:3000": true, "http://127.0.0.1:5173": true, "https://evil.example": false} {
		req := httptest.NewRequest("OPTIONS", origin+"/auth/v1/token", nil)
		req.Header.Set("Origin", originHeader)
		rec := httptest.NewRecorder()
		e.srv.ServeHTTP(rec, req)
		if got := rec.Header().Get("Access-Control-Allow-Origin") == originHeader; got != allowed {
			t.Errorf("CORS for %s: %v, want %v", originHeader, got, allowed)
		}
	}
	for path, want := range map[string]int{"/ui/sign-in": 200, "/ui/app.js": 200, "/ui/nope": 404} {
		if code, _, h := e.call("GET", path, "", nil); code != want || (code == 200 && h.Get("Content-Security-Policy") == "") {
			t.Errorf("%s: %d, want %d with a CSP", path, code, want)
		}
	}
	settings := e.must(200, "GET", "/settings/v1", "", nil)
	if settings["emulator"] != true || settings["keys"].(map[string]any)["signing"] == "" {
		t.Fatalf("settings %v", settings)
	}
}

func TestNewRefusesAShortTestCode(t *testing.T) {
	if _, err := authdev.New(authdev.Options{Origin: origin, TestCode: "123"}); err == nil {
		t.Fatal("a test code shorter than six digits was accepted")
	}
}

func TestPhonePasswordFindsTheNumberAndRefusalsChangeNothing(t *testing.T) {
	e := newEmu(t)
	for _, phone := range []string{"+15555550100", "+15555550142"} {
		e.must(200, "POST", "/auth/v1/otp", "", map[string]any{"phone": phone, "create_user": true})
	}
	session := e.must(200, "POST", "/auth/v1/verify", "", map[string]string{"type": "sms", "phone": "+15555550142", "token": "424242"})
	token := session["access_token"].(string)
	e.must(200, "PUT", "/auth/v1/user", token, map[string]any{"password": "pw123456"})
	signedIn := e.must(200, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"phone": "+15555550142", "password": "pw123456"})
	if e.claimsOf(signedIn["access_token"].(string))["phone"] != "15555550142" {
		t.Fatal("a phone sign-in checked another user's password")
	}
	// A refused email leaves the password and metadata as they were.
	e.must(400, "PUT", "/auth/v1/user", token, map[string]any{"password": "other12345", "email": "not-an-email", "data": map[string]any{"plan": "pro"}})
	e.must(200, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"phone": "+15555550142", "password": "pw123456"})
	if user := e.must(200, "GET", "/auth/v1/user", token, nil); user["user_metadata"] != nil {
		if meta, ok := user["user_metadata"].(map[string]any); ok && meta["plan"] != nil {
			t.Fatal("metadata was written by a refused update")
		}
	}
	// A phone without a number makes no user.
	e.must(400, "POST", "/auth/v1/otp", "", map[string]any{"phone": "abc", "create_user": true})
}

func TestOnlyLoopbackHostsAreAnswered(t *testing.T) {
	e := newEmu(t)
	for host, want := range map[string]int{"localhost:9999": 200, "127.0.0.1:9999": 200, "[::1]:9999": 200, "evil.example": 421, "evil.example:9999": 421} {
		req := httptest.NewRequest("GET", "http://localhost:9999/healthz", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		e.srv.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Host %s: %d, want %d", host, rec.Code, want)
		}
	}
}

func TestARefreshTokenMayBeReusedBriefly(t *testing.T) {
	e := newEmu(t)
	first := e.signUp("ann@shop.test")
	old := first["refresh_token"].(string)
	a := e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": old})
	b := e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": old})
	if a["refresh_token"] != b["refresh_token"] {
		t.Fatal("a reused token did not answer with the current one")
	}
	e.now = e.now.Add(time.Minute)
	e.must(400, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": old})
	e.must(200, "POST", "/auth/v1/token?grant_type=refresh_token", "", map[string]string{"refresh_token": a["refresh_token"].(string)})
}

func TestAnEmailChangeTakenMeanwhileIsRefused(t *testing.T) {
	e := newEmu(t)
	token := e.signUp("ann@example.com")["access_token"].(string)
	e.out.Reset()
	e.must(200, "PUT", "/auth/v1/user", token, map[string]any{"email": "x@app.test"})
	link, err := url.Parse(linkPattern.FindStringSubmatch(e.out.String())[1])
	if err != nil {
		t.Fatal(err)
	}
	// A real Auth app does not take the test code for an email change.
	e.must(403, "POST", "/auth/v1/verify", "", map[string]string{"type": "email_change", "email": "x@app.test", "token": "424242"})
	e.signUp("x@app.test")
	e.must(422, "POST", "/auth/v1/verify", "", map[string]string{"type": "email_change", "token_hash": link.Query().Get("token")})
	if email := e.must(200, "GET", "/auth/v1/user", token, nil)["email"]; email != "ann@example.com" {
		t.Fatalf("the change went through to a taken address: %v", email)
	}
}

func TestCrossSiteRequestsAreRefused(t *testing.T) {
	e := newEmu(t)
	for origin, want := range map[string]int{"https://evil.example": http.StatusForbidden, "http://localhost:5173": http.StatusOK} {
		req := httptest.NewRequest("POST", "http://localhost:9999/admin/v1/test-sessions", strings.NewReader(`{"email":"x@a.test"}`))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		e.srv.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("Origin %s: status %d, want %d", origin, rec.Code, want)
		}
	}
}

func TestPasswordsAreNotTrimmedAndInvitationLifetimesAreBounded(t *testing.T) {
	e := newEmu(t)
	// Eight characters with the trailing space, as GoTrue counts them.
	e.must(200, "POST", "/auth/v1/signup", "", map[string]string{"email": "sp@example.com", "password": "1234567 "})
	e.must(400, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"email": "sp@example.com", "password": "1234567"})
	token := e.must(200, "POST", "/auth/v1/token?grant_type=password", "", map[string]string{"email": "sp@example.com", "password": "1234567 "})["access_token"].(string)
	org := e.must(201, "POST", "/authz/v1/orgs", token, map[string]string{"slug": "acme", "name": "Acme"})
	path := "/authz/v1/orgs/" + org["id"].(string) + "/invitations"
	e.must(201, "POST", path, token, map[string]any{"email": "a@example.com", "role": "member", "expires_in": 3600})
	for _, ttl := range []float64{1e10, 299} {
		e.must(400, "POST", path, token, map[string]any{"email": "b@example.com", "role": "member", "expires_in": ttl})
	}
}

func TestTheOwnerRoleIsFixed(t *testing.T) {
	newEmu(t, func(o *authdev.Options) { o.Roles = map[string][]string{"member": {"org:read", "projects:write"}} })
	if _, err := authdev.New(authdev.Options{TestCode: "424242", Roles: map[string][]string{"owner": {"org:read"}}}); err == nil {
		t.Fatal("an owner role in the authz file was accepted")
	}
}

func TestLogoutRefusesAnUnknownScope(t *testing.T) {
	e := newEmu(t)
	token := e.signUp("ann@example.com")["access_token"].(string)
	e.must(400, "POST", "/auth/v1/logout?scope=all", token, nil)
	e.must(200, "GET", "/auth/v1/user", token, nil)
	e.must(204, "POST", "/auth/v1/logout?scope=local", token, nil)
}

func TestTheTestCodeSignsInAnExistingTestUserWithoutASend(t *testing.T) {
	e := newEmu(t)
	e.must(200, "POST", "/admin/v1/test-sessions", "", map[string]string{"email": "ci@shop.test"})
	e.must(200, "POST", "/auth/v1/verify", "", map[string]string{"type": "email", "email": "ci@shop.test", "token": "424242"})
	// Never for a test address with no user, nor with another code.
	e.must(403, "POST", "/auth/v1/verify", "", map[string]string{"type": "email", "email": "new@shop.test", "token": "424242"})
	e.must(403, "POST", "/auth/v1/verify", "", map[string]string{"type": "email", "email": "ci@shop.test", "token": "111111"})
}

func TestPhoneSignUpAndChangeSay501(t *testing.T) {
	e := newEmu(t)
	e.must(501, "POST", "/auth/v1/signup", "", map[string]string{"phone": "+12025550123", "password": "correct horse"})
	token := e.signUp("ann@example.com")["access_token"].(string)
	e.must(501, "PUT", "/auth/v1/user", token, map[string]string{"phone": "+12025550123"})
}
