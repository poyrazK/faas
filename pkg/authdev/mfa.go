package authdev

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// challengeTTL matches GoTrue's MFA challenge expiry.
const challengeTTL = api.AuthMFAChallengeTTLSeconds * time.Second

// enrollFactor starts an authenticator app (TOTP) factor; it is verified by
// a challenge and code, as on a real Auth app.
func (s *Server) enrollFactor(req *request) (int, any) {
	if t := str(req.body, "factor_type"); t != "totp" {
		return 501, notInEmulator("factor_type=" + t)
	}
	account := firstNonEmpty(req.user.Email, "+"+req.user.Phone)
	key, err := totp.Generate(totp.GenerateOpts{Issuer: s.opts.App, AccountName: account})
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	qr, err := qrDataURL(key)
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	f := &factor{ID: newUUID(), FriendlyName: str(req.body, "friendly_name"), Secret: key.Secret(), Status: "unverified", CreatedAt: req.now, UpdatedAt: req.now}
	req.user.Factors = append(req.user.Factors, f)
	s.send(account, "Authenticator app (printed for local testing)", "secret "+key.Secret())
	return 200, map[string]any{"id": f.ID, "type": "totp", "friendly_name": f.FriendlyName, "totp": map[string]string{"qr_code": qr, "secret": key.Secret(), "uri": key.URL()}}
}

func qrDataURL(key *otp.Key) (string, error) {
	img, err := key.Image(200, 200)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

func (s *Server) factorOf(u *user, id string) *factor {
	for _, f := range u.Factors {
		if f.ID == id {
			return f
		}
	}
	return nil
}

func (s *Server) challengeFactor(req *request) (int, any) {
	f := s.factorOf(req.user, req.params[0])
	if f == nil {
		return 404, gotrueError(404, "mfa_factor_not_found", "Factor not found")
	}
	id := newUUID()
	s.st.Challenges[id] = &challenge{FactorID: f.ID, ExpiresAt: req.now.Add(challengeTTL)}
	return 200, map[string]any{"id": id, "type": "totp", "expires_at": req.now.Add(challengeTTL).Unix()}
}

// verifyFactor checks the code and raises the session to aal2, verifying
// the factor on first use. A test user's test code also passes, so tests
// can finish a second step without computing TOTP.
func (s *Server) verifyFactor(req *request) (int, any) {
	f := s.factorOf(req.user, req.params[0])
	if f == nil {
		return 404, gotrueError(404, "mfa_factor_not_found", "Factor not found")
	}
	id := str(req.body, "challenge_id")
	c := s.st.Challenges[id]
	if c == nil || c.FactorID != f.ID {
		return 404, gotrueError(404, "mfa_factor_not_found", "MFA factor with the provided challenge ID not found")
	}
	if req.now.After(c.ExpiresAt) {
		delete(s.st.Challenges, id)
		return 400, gotrueError(400, "mfa_challenge_expired", "MFA challenge has expired")
	}
	code := str(req.body, "code")
	test := (testEmail(req.user.Email) || testPhone(req.user.Phone)) && code == s.opts.TestCode
	if !test && !validTOTP(code, f.Secret, req.now) {
		return 422, gotrueError(422, "mfa_verification_failed", "Invalid TOTP code entered")
	}
	delete(s.st.Challenges, id)
	f.Status, f.UpdatedAt = "verified", req.now
	req.sess.AAL = "aal2"
	req.sess.AMR = append(req.sess.AMR, amr{Method: "totp", Timestamp: req.now.Unix()})
	// Rotate as a refresh does, so another tab holding the old token keeps
	// working for the reuse interval.
	req.sess.PrevRefresh, req.sess.PrevUntil = req.sess.Refresh, req.now.Add(refreshReuse)
	req.sess.Refresh = randomHex(16)
	body, err := s.tokenResponse(req.user, req.sess, req.now)
	if err != nil {
		return 500, gotrueError(500, "unexpected_failure", err.Error())
	}
	return 200, body
}

// deleteFactor removes a factor; a verified one only from an aal2 session.
func (s *Server) deleteFactor(req *request) (int, any) {
	f := s.factorOf(req.user, req.params[0])
	if f == nil {
		return 404, gotrueError(404, "mfa_factor_not_found", "Factor not found")
	}
	if f.Status == "verified" && req.sess.AAL != "aal2" {
		return 403, gotrueError(403, "insufficient_aal", "AAL2 required to unenroll verified factor")
	}
	kept := req.user.Factors[:0]
	for _, other := range req.user.Factors {
		if other.ID != f.ID {
			kept = append(kept, other)
		}
	}
	req.user.Factors = kept
	return 200, map[string]any{"id": f.ID}
}

// validTOTP checks a code at the emulator's clock (Options.Now), with GoTrue's
// parameters: 30 s period, one step of skew, six digits, SHA-1.
func validTOTP(code, secret string, now time.Time) bool {
	ok, err := totp.ValidateCustom(code, secret, now, totp.ValidateOpts{Period: 30, Skew: 1, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	return err == nil && ok
}
