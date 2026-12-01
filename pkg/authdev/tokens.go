package authdev

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// accessTokenTTL matches the Auth app (limits.accessTokenSeconds).
const accessTokenTTL = api.AuthAccessTokenTTLSeconds * time.Second

var b64 = base64.RawURLEncoding

func (st *state) kid() string { return "gregale-" + strings.ToLower(st.KeyID) }

// jwks is the key set the SDK verifiers fetch.
func (st *state) jwks() map[string]any {
	// Bytes is the uncompressed point: 0x04 || x (32) || y (32). It cannot
	// fail for a P-256 key the state generated or parsed.
	point, err := st.signer.PublicKey.Bytes()
	if err != nil || len(point) != 65 {
		return map[string]any{"keys": []map[string]any{}}
	}
	return map[string]any{"keys": []map[string]any{{
		"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "key_ops": []string{"verify"}, "kid": st.kid(),
		"x": b64.EncodeToString(point[1:33]), "y": b64.EncodeToString(point[33:]),
	}}}
}

func pad32(n *big.Int) []byte {
	out := make([]byte, 32)
	return n.FillBytes(out)
}

// sign returns an ES256 JWT with the state's key.
func (st *state) sign(claims map[string]any) (string, error) {
	head, err := json.Marshal(map[string]string{"alg": "ES256", "kid": st.kid(), "typ": "JWT"})
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := b64.EncodeToString(head) + "." + b64.EncodeToString(body)
	digest := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, st.signer, digest[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + b64.EncodeToString(append(pad32(r), pad32(s)...)), nil
}

var errBadToken = errors.New("invalid token")

// verify checks a token this emulator signed and returns its claims.
func (st *state) verify(token string, issuer string, now time.Time) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errBadToken
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		return nil, errBadToken
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(&st.signer.PublicKey, digest[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, errBadToken
	}
	raw, err := b64.DecodeString(parts[1])
	if err != nil {
		return nil, errBadToken
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, errBadToken
	}
	exp, _ := claims["exp"].(float64)
	if claims["iss"] != issuer || int64(exp) < now.Unix() {
		return nil, errBadToken
	}
	return claims, nil
}

// accessClaims are the claims GoTrue v2.197.0 puts in an access token, plus
// the Auth app's org_* claims for the session's active organization.
func (s *Server) accessClaims(u *user, sess *session, now time.Time) map[string]any {
	claims := map[string]any{
		"iss": s.issuer(), "sub": u.ID, "aud": "authenticated", "role": "authenticated",
		"iat": now.Unix(), "exp": now.Add(accessTokenTTL).Unix(),
		"email": u.Email, "phone": u.Phone, "aal": sess.AAL, "amr": sess.AMR, "session_id": sess.ID, "is_anonymous": false,
		"app_metadata": appMetadata(u), "user_metadata": userMetadata(u),
	}
	for k, v := range s.orgClaims(u, sess) {
		claims[k] = v
	}
	return claims
}

// tokenResponse is GoTrue's session JSON for sess, with a new access token.
func (s *Server) tokenResponse(u *user, sess *session, now time.Time) (map[string]any, error) {
	token, err := s.st.sign(s.accessClaims(u, sess, now))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"access_token": token, "token_type": "bearer", "expires_in": int(accessTokenTTL.Seconds()),
		"expires_at": now.Add(accessTokenTTL).Unix(), "refresh_token": sess.Refresh, "user": s.userJSON(u),
	}, nil
}
