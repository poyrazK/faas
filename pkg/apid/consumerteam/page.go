package consumerteam

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Hosted team page (ADR-20261209184216 §6). The link names the app,
// consumer and member, says it is for the team page, and expires after
// api.ConsumerTeamLinkTTL; it grants no other access. The member's role is
// read again on every call, so a link outlives no demotion or removal.

const (
	linkTokenPrefix = "ctm1"
	linkKeyInfo     = "gregale consumer team v1"
	linkPurpose     = "team"
)

var errLinkToken = errors.New("consumerteam: invalid link token")

// LinkKey derives the link key from secret, apid's session binding key, so
// every apid replica verifies every replica's links.
func LinkKey(secret []byte) ([]byte, error) {
	if len(secret) < 32 {
		return nil, errors.New("consumerteam: link signing secret must be at least 32 bytes")
	}
	return hkdf.Key(sha256.New, secret, nil, linkKeyInfo, 32)
}

type linkClaims struct {
	AppID      string `json:"p"`
	ConsumerID string `json:"c"`
	MemberID   string `json:"m"`
	Purpose    string `json:"u"`
	Expires    int64  `json:"x"`
}

func (s *Service) sign(c linkClaims) (string, error) {
	if len(s.LinkKey) == 0 {
		return "", errors.New("consumerteam: no link key")
	}
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := linkTokenPrefix + "." + base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.LinkKey)
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verify(token string) (linkClaims, error) {
	parts := strings.Split(token, ".")
	if len(s.LinkKey) == 0 || len(parts) != 3 || parts[0] != linkTokenPrefix {
		return linkClaims{}, errLinkToken
	}
	mac := hmac.New(sha256.New, s.LinkKey)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return linkClaims{}, errLinkToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return linkClaims{}, errLinkToken
	}
	var c linkClaims
	if json.Unmarshal(body, &c) != nil || c.AppID == "" || c.ConsumerID == "" || c.MemberID == "" || c.Purpose != linkPurpose ||
		!time.Unix(c.Expires, 0).After(s.now()) {
		return linkClaims{}, errLinkToken
	}
	return c, nil
}

// link returns the team page URL for the caller.
func (s *Service) link(c caller) (string, time.Time, error) {
	expires := s.now().Add(api.ConsumerTeamLinkTTL)
	token, err := s.sign(linkClaims{AppID: c.app.ID, ConsumerID: c.consumer.ID, MemberID: c.member.ID, Purpose: linkPurpose,
		Expires: expires.Unix()})
	if err != nil {
		return "", time.Time{}, err
	}
	page := s.Host.PublicOrigin() + "/v1/consumer-signup/" + url.PathEscape(c.app.Slug) + "/team"
	return page + "?token=" + url.QueryEscape(token), expires, nil
}

func linkInvalid(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Link invalid",
		"this team link is invalid or expired; ask for a new one with your key"))
}

// pageCaller verifies a page token for the route's app and loads its member,
// who must still be an active owner or admin. On false it has written the
// problem.
func (s *Service) pageCaller(w http.ResponseWriter, r *http.Request, token string) (state.APIConsumerTeamStore, caller, bool) {
	if !s.allow("ip:" + s.Host.ClientIP(r)) {
		rateLimited(w)
		return nil, caller{}, false
	}
	st, ok := s.store(w)
	if !ok {
		return nil, caller{}, false
	}
	ctx := r.Context()
	app, err := s.Host.Store().AppBySlug(ctx, r.PathValue("slug"))
	claims, terr := s.verify(token)
	if err != nil || terr != nil || claims.AppID != app.ID {
		linkInvalid(w)
		return nil, caller{}, false
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, app.AccountID, claims.ConsumerID)
	if err != nil || consumer.AppID != app.ID || !consumer.Active() {
		linkInvalid(w)
		return nil, caller{}, false
	}
	member, err := st.GetAPIConsumerMember(ctx, app.AccountID, claims.MemberID)
	if err != nil || member.ConsumerID != consumer.ID || member.Status != state.APIConsumerMemberActive || !manages(member.Role) {
		linkInvalid(w)
		return nil, caller{}, false
	}
	return st, caller{app: app, consumer: consumer, member: member}, true
}

//go:embed team.html
var teamHTML []byte

//go:embed team.js
var teamJS []byte

// Page serves GET /v1/consumer-signup/{slug}/team.
func (s *Service) Page(w http.ResponseWriter, _ *http.Request) { writePage(w, teamHTML) }

// Script serves the team page's script.
func (s *Service) Script(w http.ResponseWriter, _ *http.Request) { writeScript(w, teamJS) }

// pageRequest is a page write: the link token and the change.
type pageRequest struct {
	Token          string  `json:"token"`
	Email          string  `json:"email,omitempty"`
	Role           *string `json:"role,omitempty"`
	MonthlyUnitCap *int64  `json:"monthly_unit_cap,omitempty"`
	MemberID       string  `json:"member_id,omitempty"`
}

// pageWrite decodes a page write and verifies its token. On false it has
// written the problem.
func (s *Service) pageWrite(w http.ResponseWriter, r *http.Request) (pageRequest, state.APIConsumerTeamStore, caller, bool) {
	var req pageRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		badRequest(w, "send the link token and the change")
		return req, nil, caller{}, false
	}
	st, c, ok := s.pageCaller(w, r, req.Token)
	return req, st, c, ok
}

// PageState answers GET /v1/consumer-signup/{slug}/team/state?token=.
func (s *Service) PageState(w http.ResponseWriter, r *http.Request) {
	st, c, ok := s.pageCaller(w, r, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	s.writeTeam(w, r, st, c, false, false)
}

// PageUsage answers GET /v1/consumer-signup/{slug}/team/usage?token=&months=.
func (s *Service) PageUsage(w http.ResponseWriter, r *http.Request) {
	months, ok := parseMonths(w, r)
	if !ok {
		return
	}
	st, c, ok := s.pageCaller(w, r, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	s.usage(w, r, st, c, months)
}

// PageInvite answers POST /v1/consumer-signup/{slug}/team/members.
func (s *Service) PageInvite(w http.ResponseWriter, r *http.Request) {
	req, st, c, ok := s.pageWrite(w, r)
	if !ok {
		return
	}
	role := ""
	if req.Role != nil {
		role = *req.Role
	}
	s.invite(w, r, st, c, api.InviteConsumerTeamMemberRequest{Email: req.Email, Role: role})
}

// PageUpdate answers PATCH /v1/consumer-signup/{slug}/team/members/{member_id}.
func (s *Service) PageUpdate(w http.ResponseWriter, r *http.Request) {
	req, st, c, ok := s.pageWrite(w, r)
	if !ok {
		return
	}
	s.update(w, r, st, c, r.PathValue("member_id"), api.UpdateConsumerTeamMemberRequest{Role: req.Role, MonthlyUnitCap: req.MonthlyUnitCap})
}

// PageRemove answers DELETE /v1/consumer-signup/{slug}/team/members/{member_id}.
func (s *Service) PageRemove(w http.ResponseWriter, r *http.Request) {
	_, st, c, ok := s.pageWrite(w, r)
	if !ok {
		return
	}
	s.remove(w, r, st, c, r.PathValue("member_id"))
}

// PageTransfer answers POST /v1/consumer-signup/{slug}/team/transfer.
func (s *Service) PageTransfer(w http.ResponseWriter, r *http.Request) {
	req, st, c, ok := s.pageWrite(w, r)
	if !ok {
		return
	}
	if req.MemberID == "" {
		badRequest(w, "name the member who becomes owner")
		return
	}
	s.transfer(w, r, st, c, req.MemberID)
}
