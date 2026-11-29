package authdev

import (
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// invitationTTL is the Auth app's default (limits.invitationSeconds).
const invitationTTL = api.AuthInvitationTTLSeconds * time.Second

var (
	slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
)

func authzRoutes() []route {
	p := regexp.MustCompile
	a := func(h func(*Server, *request) (int, any)) func(*Server, *request) (int, any) { return authed(h) }
	return []route{
		{"GET", p(`^/authz/v1/sessions$`), a((*Server).listSessions)},
		{"DELETE", p(`^/authz/v1/sessions/([^/]+)$`), a((*Server).revokeSession)},
		{"GET", p(`^/authz/v1/orgs$`), a((*Server).listOrgs)},
		{"POST", p(`^/authz/v1/orgs$`), a((*Server).createOrg)},
		{"PATCH", p(`^/authz/v1/orgs/([^/]+)$`), a((*Server).updateOrg)},
		{"GET", p(`^/authz/v1/orgs/([^/]+)/members$`), a((*Server).listMembers)},
		{"PATCH", p(`^/authz/v1/orgs/([^/]+)/members/([^/]+)$`), a((*Server).setMemberRole)},
		{"DELETE", p(`^/authz/v1/orgs/([^/]+)/members/([^/]+)$`), a((*Server).removeMember)},
		{"GET", p(`^/authz/v1/orgs/([^/]+)/invitations$`), a((*Server).listInvitations)},
		{"POST", p(`^/authz/v1/orgs/([^/]+)/invitations$`), a((*Server).invite)},
		{"DELETE", p(`^/authz/v1/orgs/([^/]+)/invitations/([^/]+)$`), a((*Server).revokeInvitation)},
		{"POST", p(`^/authz/v1/invitations/accept$`), a((*Server).acceptInvitation)},
		{"POST", p(`^/authz/v1/active-organization$`), a((*Server).setActiveOrg)},
		{"POST", p(`^/authz/v1/authorize$`), a((*Server).authorize)},
		{"GET", p(`^/authz/v1/suggested-organizations$`), a(func(*Server, *request) (int, any) { return 200, map[string]any{"organizations": []any{}} })},
		{"DELETE", p(`^/authz/v1/account$`), a((*Server).deleteAccount)},
		{"POST", p(`^/admin/v1/test-sessions$`), (*Server).testSession},
	}
}

func (s *Server) listSessions(req *request) (int, any) {
	list := []map[string]any{}
	for _, sess := range s.st.Sessions {
		if sess.UserID != req.user.ID {
			continue
		}
		list = append(list, map[string]any{"id": sess.ID, "created_at": sess.CreatedAt, "last_active_at": sess.LastActive,
			"user_agent": nullable(sess.UserAgent), "ip": nullable(sess.IP), "aal": sess.AAL, "current": sess.ID == req.sess.ID, "impersonated": false})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i]["last_active_at"].(time.Time).After(list[j]["last_active_at"].(time.Time))
	})
	return 200, map[string]any{"sessions": list}
}

func nullable(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func (s *Server) revokeSession(req *request) (int, any) {
	sess := s.st.Sessions[req.params[0]]
	if sess == nil || sess.UserID != req.user.ID {
		return 404, problem(404, "not_found")
	}
	if sess.ID == req.sess.ID {
		return 400, problem(400, "current_session")
	}
	delete(s.st.Sessions, sess.ID)
	return 204, nil
}

// permits reports whether the caller holds permission in o: through its
// role, and from an aal2 session when o requires a second factor.
func (s *Server) permits(req *request, o *org, permission string) (bool, string) {
	m, ok := o.Members[req.user.ID]
	if !ok {
		return false, "forbidden"
	}
	if o.MFARequired && req.sess.AAL != "aal2" {
		return false, "mfa_required"
	}
	for _, p := range s.opts.Roles[m.Role] {
		if p == "*" || p == permission {
			return true, ""
		}
	}
	return false, "forbidden"
}

// orgFor finds the organization a path names (by ID) and checks the
// caller's permission in it; a missing organization reads as forbidden.
func (s *Server) orgFor(req *request, permission string) (*org, int, any) {
	o := s.st.Orgs[req.params[0]]
	if o == nil {
		return nil, 403, problem(403, "forbidden")
	}
	if ok, code := s.permits(req, o, permission); !ok {
		return nil, 403, problem(403, code)
	}
	return o, 0, nil
}

func orgJSON(o *org, role string) map[string]any {
	out := map[string]any{"id": o.ID, "slug": o.Slug, "name": o.Name, "created_at": o.CreatedAt, "mfa_required": o.MFARequired}
	if role != "" {
		out["role"] = role
	}
	return out
}

func (s *Server) listOrgs(req *request) (int, any) {
	list := []map[string]any{}
	for _, o := range s.st.Orgs {
		if m, ok := o.Members[req.user.ID]; ok {
			list = append(list, orgJSON(o, m.Role))
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["slug"].(string) < list[j]["slug"].(string) })
	return 200, map[string]any{"organizations": list}
}

func (s *Server) createOrg(req *request) (int, any) {
	slug, name := str(req.body, "slug"), str(req.body, "name")
	if !slugPattern.MatchString(slug) || name == "" || utf8.RuneCountInString(name) > api.AuthOrgNameMaxChars {
		return 400, problem(400, "invalid_organization")
	}
	for _, o := range s.st.Orgs {
		if o.Slug == slug {
			return 409, problem(409, "slug_taken")
		}
	}
	o := &org{ID: newUUID(), Slug: slug, Name: name, CreatedAt: req.now, Members: map[string]member{req.user.ID: {Role: "owner", JoinedAt: req.now}}}
	s.st.Orgs[o.ID] = o
	return 201, orgJSON(o, "")
}

func (s *Server) updateOrg(req *request) (int, any) {
	required, ok := req.body["mfa_required"].(bool)
	if !ok {
		return 400, problem(400, "invalid_request")
	}
	o, status, body := s.orgFor(req, "mfa:manage")
	if o == nil {
		return status, body
	}
	if req.sess.AAL != "aal2" {
		return 403, problem(403, "mfa_required")
	}
	o.MFARequired = required
	return 200, orgJSON(o, "")
}

func (s *Server) listMembers(req *request) (int, any) {
	o, status, body := s.orgFor(req, "org:read")
	if o == nil {
		return status, body
	}
	list := []map[string]any{}
	for id, m := range o.Members {
		u := s.st.Users[id]
		if u == nil {
			continue
		}
		list = append(list, map[string]any{"user_id": id, "email": u.Email, "role": m.Role, "created_at": m.JoinedAt, "mfa_enabled": hasVerifiedFactor(u)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i]["email"].(string) < list[j]["email"].(string) })
	return 200, map[string]any{"members": list}
}

func hasVerifiedFactor(u *user) bool {
	for _, f := range u.Factors {
		if f.Status == "verified" {
			return true
		}
	}
	return false
}

func owners(o *org) int {
	n := 0
	for _, m := range o.Members {
		if m.Role == "owner" {
			n++
		}
	}
	return n
}

func (s *Server) setMemberRole(req *request) (int, any) {
	o, status, body := s.orgFor(req, "members:manage")
	if o == nil {
		return status, body
	}
	role := str(req.body, "role")
	if _, known := s.opts.Roles[role]; !known {
		return 400, problem(400, "invalid_role")
	}
	m, ok := o.Members[req.params[1]]
	if !ok {
		return 404, problem(404, "not_found")
	}
	if (role == "owner" || m.Role == "owner") && o.Members[req.user.ID].Role != "owner" {
		return 403, problem(403, "forbidden")
	}
	if m.Role == "owner" && role != "owner" && owners(o) == 1 {
		return 409, problem(409, "last_owner")
	}
	m.Role = role
	o.Members[req.params[1]] = m
	return 200, map[string]any{"org_id": o.ID, "user_id": req.params[1], "role": role}
}

// removeMember lets members:manage remove others, and anyone leave.
func (s *Server) removeMember(req *request) (int, any) {
	target := req.params[1]
	o := s.st.Orgs[req.params[0]]
	if o == nil {
		return 403, problem(403, "forbidden")
	}
	if target != req.user.ID {
		var status int
		var body any
		if o, status, body = s.orgFor(req, "members:manage"); o == nil {
			return status, body
		}
	}
	m, ok := o.Members[target]
	if !ok {
		return 404, problem(404, "not_found")
	}
	if m.Role == "owner" && owners(o) == 1 {
		return 409, problem(409, "last_owner")
	}
	if m.Role == "owner" && target != req.user.ID && o.Members[req.user.ID].Role != "owner" {
		return 403, problem(403, "forbidden")
	}
	delete(o.Members, target)
	return 204, nil
}

func invitationJSON(inv *invitation) map[string]any {
	return map[string]any{"id": inv.ID, "email": inv.Email, "role": inv.Role, "expires_at": inv.ExpiresAt, "created_at": inv.CreatedAt}
}

func (s *Server) listInvitations(req *request) (int, any) {
	o, status, body := s.orgFor(req, "members:manage")
	if o == nil {
		return status, body
	}
	list := []map[string]any{}
	for _, inv := range s.st.Invitations {
		if inv.OrgID == o.ID && req.now.Before(inv.ExpiresAt) {
			list = append(list, invitationJSON(inv))
		}
	}
	return 200, map[string]any{"invitations": list}
}

// invite prints the invitation link a real Auth app would email.
func (s *Server) invite(req *request) (int, any) {
	o, status, body := s.orgFor(req, "members:manage")
	if o == nil {
		return status, body
	}
	email, role := strings.ToLower(str(req.body, "email")), str(req.body, "role")
	if !emailPattern.MatchString(email) {
		return 400, problem(400, "invalid_email")
	}
	if _, known := s.opts.Roles[role]; !known {
		return 400, problem(400, "invalid_role")
	}
	if role == "owner" && o.Members[req.user.ID].Role != "owner" {
		return 403, problem(403, "forbidden")
	}
	ttl := invitationTTL
	if v, ok := req.body["expires_in"].(float64); ok {
		// gregale_auth.invite accepts 300 s to the maximum lifetime.
		if v != float64(int64(v)) || v < api.AuthMinInvitationTTLSeconds || v > api.AuthMaxInvitationTTLSeconds {
			return 400, problem(400, "invalid_expires_in")
		}
		ttl = time.Duration(v) * time.Second
	}
	inv := &invitation{ID: newUUID(), OrgID: o.ID, Email: email, Role: role, Token: randomHex(24), CreatedAt: req.now, ExpiresAt: req.now.Add(ttl)}
	s.st.Invitations[inv.ID] = inv
	s.send(email, "Invitation to "+o.Name, "open "+s.opts.Origin+"/ui/invitation#token="+inv.Token)
	out := invitationJSON(inv)
	out["delivered"] = true
	return 201, out
}

func (s *Server) revokeInvitation(req *request) (int, any) {
	o, status, body := s.orgFor(req, "members:manage")
	if o == nil {
		return status, body
	}
	inv := s.st.Invitations[req.params[1]]
	if inv == nil || inv.OrgID != o.ID {
		return 404, problem(404, "not_found")
	}
	delete(s.st.Invitations, inv.ID)
	return 204, nil
}

func (s *Server) acceptInvitation(req *request) (int, any) {
	token := str(req.body, "token")
	for id, inv := range s.st.Invitations {
		if token == "" || inv.Token != token {
			continue
		}
		o := s.st.Orgs[inv.OrgID]
		if o == nil || req.now.After(inv.ExpiresAt) {
			break
		}
		if inv.Email != req.user.Email {
			return 403, problem(403, "invitation_email_mismatch")
		}
		if _, member := o.Members[req.user.ID]; member {
			return 409, problem(409, "already_member")
		}
		o.Members[req.user.ID] = member{Role: inv.Role, JoinedAt: req.now}
		delete(s.st.Invitations, id)
		return 200, map[string]any{"org_id": o.ID, "role": inv.Role, "mfa_required": o.MFARequired}
	}
	return 404, problem(404, "invitation_invalid")
}

func (s *Server) setActiveOrg(req *request) (int, any) {
	if !s.opts.OrgClaims {
		return 404, problem(404, "not_found")
	}
	if req.body["org"] == nil {
		req.sess.OrgID = ""
		return 200, map[string]any{"organization": nil}
	}
	id := str(req.body, "org")
	o := s.st.Orgs[id]
	if !uuidPattern.MatchString(id) || o == nil {
		return 403, problem(403, "forbidden")
	}
	m, ok := o.Members[req.user.ID]
	if !ok {
		return 403, problem(403, "forbidden")
	}
	if o.MFARequired && req.sess.AAL != "aal2" {
		return 403, problem(403, "mfa_required")
	}
	req.sess.OrgID = o.ID
	return 200, map[string]any{"organization": map[string]any{"id": o.ID, "slug": o.Slug, "role": m.Role}}
}

// orgClaims are the active organization's org_* claims, as the Auth app's
// hook adds them; none below aal2 for an organization requiring it.
func (s *Server) orgClaims(u *user, sess *session) map[string]any {
	if !s.opts.OrgClaims || sess.OrgID == "" {
		return nil
	}
	o := s.st.Orgs[sess.OrgID]
	if o == nil {
		return nil
	}
	m, ok := o.Members[u.ID]
	if !ok || (o.MFARequired && sess.AAL != "aal2") {
		return nil
	}
	perms := s.opts.Roles[m.Role]
	if perms == nil {
		perms = []string{}
	}
	return map[string]any{"org_id": o.ID, "org_slug": o.Slug, "org_role": m.Role, "org_permissions": perms}
}

// authorize answers whether the caller may do action on resource
// org/<org id>/<kind>/<name>, through the policies and its role there.
func (s *Server) authorize(req *request) (int, any) {
	action, resource := str(req.body, "action"), str(req.body, "resource")
	if action == "" || resource == "" {
		return 400, problem(400, "invalid_request")
	}
	parts := strings.Split(resource, "/")
	if len(parts) < 4 || parts[0] != "org" || !uuidPattern.MatchString(parts[1]) || !kindPattern.MatchString(parts[2]) || parts[3] == "" {
		return 200, map[string]bool{"allowed": false}
	}
	o := s.st.Orgs[parts[1]]
	if o == nil {
		return 200, map[string]bool{"allowed": false}
	}
	for _, pol := range s.opts.Policies {
		if pol.Resource != parts[2] || pol.Action != action {
			continue
		}
		if ok, _ := s.permits(req, o, pol.Permission); ok {
			return 200, map[string]bool{"allowed": true}
		}
	}
	return 200, map[string]bool{"allowed": false}
}

// deleteAccount needs a sign-in in the last ten minutes and refuses the
// last owner of an organization with other members.
func (s *Server) deleteAccount(req *request) (int, any) {
	if req.now.Sub(req.sess.SignedInAt) > recentSignIn {
		return 403, problem(403, "reauthentication_required")
	}
	blocking := []string{}
	for _, o := range s.st.Orgs {
		if m, ok := o.Members[req.user.ID]; ok && m.Role == "owner" && owners(o) == 1 && len(o.Members) > 1 {
			blocking = append(blocking, o.Slug)
		}
	}
	if len(blocking) > 0 {
		return 409, map[string]any{"status": 409, "code": "last_owner", "organizations": blocking}
	}
	deleted := 0
	for id, o := range s.st.Orgs {
		if _, ok := o.Members[req.user.ID]; ok {
			delete(o.Members, req.user.ID)
			if len(o.Members) == 0 {
				delete(s.st.Orgs, id)
				deleted++
			}
		}
	}
	for id, sess := range s.st.Sessions {
		if sess.UserID == req.user.ID {
			delete(s.st.Sessions, id)
		}
	}
	delete(s.st.Users, req.user.ID)
	return 200, map[string]any{"deleted": true, "organizations_deleted": deleted}
}

// testSession signs a test address in without a message
// (ADR-20261129091127): it creates the user if needed. The emulator needs no
// admin key; only test addresses are accepted, as on a real Auth app.
func (s *Server) testSession(req *request) (int, any) {
	email, phone := strings.ToLower(str(req.body, "email")), str(req.body, "phone")
	var u *user
	switch {
	case (email == "") == (phone == ""):
		return 400, problem(400, "email_or_phone_required")
	case email != "":
		if !testEmail(email) || !emailPattern.MatchString(email) {
			return 400, problem(400, "not_a_test_address")
		}
		if u = s.userByEmail(email); u == nil {
			u = s.newUser(email, "", req.now)
		}
	default:
		if !testPhone(phone) {
			return 400, problem(400, "not_a_test_address")
		}
		if u = s.userByPhone(phone); u == nil {
			u = s.newUser("", phone, req.now)
		}
	}
	return s.signIn(req, u, "otp")
}
