package journeys

// adr: 20261209184216 — consumer teams for sold APIs, the way a customer's
// team uses one: the seller gives a plan seats, the customer's owner invites
// a colleague with their consumer key, the colleague joins and calls the API
// with their own key, a member cap refuses only that member, and removing
// the member revokes their key.
//
// It needs API monetization and consumer teams released to the account
// (platform flags api_monetization and api_consumer_teams); without them
// the journey skips.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestConsumerTeams(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	// The app is created here, not in a step: tg.app deletes it when the
	// test it was given ends, and every step uses it.
	j := &consumerTeamsJourney{tg: tg, app: tg.app(t, "teams")}
	s := newStory(t)
	s.step("api_deployed", j.apiDeployed)
	s.step("plan_has_seats", j.planHasSeats)
	s.step("owner_subscribed", j.ownerSubscribed)
	s.step("member_invited", j.memberInvited)
	s.step("member_joined", j.memberJoined)
	s.check("member_key_calls", j.memberKeyCalls)
	s.step("member_cap_refuses", j.memberCapRefuses)
	s.step("member_removed", j.memberRemoved)
}

type consumerTeamsJourney struct {
	tg                  *target
	app, base           string
	consumer, ownerKey  string
	joinURL, memberID   string
	memberKey, memberAt string // memberAt: the invited address
}

func (j *consumerTeamsJourney) memberCLI(t *testing.T, args ...string) cliResult {
	t.Helper()
	return j.tg.runWithEnv(t, append(mcpSellerEnv, consumerKeyEnvVar+"="+j.ownerKey), time.Minute, args...)
}

const consumerKeyEnvVar = "GREGALE_CONSUMER_KEY"

// call calls the API with a consumer key.
func (j *consumerTeamsJourney) call(key string) httpResult {
	return fetch(http.MethodGet, j.base+"/", map[string]string{"Authorization": "Bearer " + key})
}

// apiDeployed: a probe app that requires a consumer key. The app does not
// exist when monetization is checked, so a released route answers not found.
func (j *consumerTeamsJourney) apiDeployed(t *testing.T) {
	res := j.tg.run(t, time.Minute, "api", "consumer", "plans", j.tg.slug("teams-missing"))
	if strings.Contains(res.problem(), "no such API route") {
		t.Skip("API monetization is not released to this account (platform flag api_monetization)")
	}
	receipt := j.tg.deployVersion(t, j.app, "v1")
	if j.base = strings.TrimRight(str(receipt, "app_url"), "/"); j.base == "" {
		j.base = j.tg.appURL(j.app)
	}
	j.tg.ok(t, time.Minute, "app", j.app, "--no-require-authn")
	j.tg.ok(t, time.Minute, "app", j.app, "--consumer-auth-mode", "required")
	eventually(t, "the gateway requires a consumer key", 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := get(j.base + "/")
		return r.status == http.StatusUnauthorized && strings.Contains(string(r.body), "consumer_key_required"), r.String()
	})
}

// planHasSeats: a plan with three seats; teams not released skips.
func (j *consumerTeamsJourney) planHasSeats(t *testing.T) {
	j.tg.ok(t, time.Minute, "api", "consumer", "plan-create", j.app, "--name", "team", "--max-units-per-month", "1000")
	j.tg.ok(t, time.Minute, "api", "consumer", "rate-card-create", j.app, "--plan", "team",
		"--currency", "USD", "--price-millicents", "0")
	res := j.tg.runWithEnv(t, mcpSellerEnv, time.Minute, "api", "consumer", "plan-update", j.app, "--plan", "team", "--members", "3")
	if res.problemCode() == "consumer_teams_not_released" {
		t.Skip("consumer teams are not released to this account (platform flag api_consumer_teams)")
	}
	if res.exit != 0 {
		t.Fatalf("plan-update --members: exit %d: %s", res.exit, res.problem())
	}
}

// ownerSubscribed: the customer's consumer on the team plan, with the
// owner's key.
func (j *consumerTeamsJourney) ownerSubscribed(t *testing.T) {
	c := object(t, j.tg.ok(t, time.Minute, "api", "consumer", "create", j.app, "--external-ref", j.tg.slug("team"),
		"--name", "Teams journey").stdout)
	j.consumer = str(c, "id")
	j.tg.ok(t, time.Minute, "api", "consumer", "set-plan", j.app, j.consumer, "--plan", "team")
	j.ownerKey = str(object(t, j.tg.ok(t, time.Minute, "api", "consumer", "key-create", j.app, j.consumer,
		"--name", "owner", "--scopes", "read").stdout), "key")
	if j.ownerKey == "" {
		t.Fatal("key-create returned no key")
	}
	j.tg.addSensitive(j.ownerKey)
	eventually(t, "the owner's key calls the API", 2*time.Minute, 3*time.Second, func() (bool, string) {
		r := j.call(j.ownerKey)
		return r.status == http.StatusOK, r.String()
	})
}

// memberInvited: the owner invites a colleague with their consumer key and
// gets the join URL to share.
func (j *consumerTeamsJourney) memberInvited(t *testing.T) {
	j.memberAt = j.tg.slug("ada") + "@e2e.gregale.invalid"
	// set-plan moves the consumer from the next minute; until then the default
	// plan's single seat is the owner's.
	var res cliResult
	eventually(t, "the team plan's seats are in effect", 90*time.Second, 5*time.Second, func() (bool, string) {
		res = j.memberCLI(t, "mcp", "server", "team", "invite", "--app", j.app, j.memberAt)
		return res.problemCode() != "consumer_team_member_cap", res.problem()
	})
	if res.exit != 0 {
		t.Fatalf("team invite: exit %d: %s", res.exit, res.problem())
	}
	out := object(t, res.stdout)
	j.joinURL, j.memberID = str(out, "join_url"), str(out, "member.id")
	if j.joinURL == "" || j.memberID == "" || str(out, "member.status") != "invited" {
		t.Fatalf("invite = %s; want a join URL and an invited member", compact(out))
	}
	j.tg.addSensitive(j.joinURL)
}

// memberJoined: the colleague opens the join URL; the page posts the token
// and shows their first key once.
func (j *consumerTeamsJourney) memberJoined(t *testing.T) {
	u, err := url.Parse(j.joinURL)
	if err != nil {
		t.Fatalf("join URL: %v", err)
	}
	token := u.Query().Get("token")
	u.RawQuery = ""
	body, _ := json.Marshal(map[string]string{"token": token})
	r := send(http.MethodPost, u.String(), map[string]string{"Content-Type": "application/json"}, body)
	if r.status != http.StatusOK {
		t.Fatalf("join: %s", r.String())
	}
	out := jsonBody(t, r)
	j.memberKey = str(out, "key")
	if j.memberKey == "" || str(out, "member.id") != j.memberID || str(out, "member.status") != "active" {
		t.Fatalf("join = status %d; want the active member and a key", r.status)
	}
	j.tg.addSensitive(j.memberKey)
	// A token works once.
	if again := send(http.MethodPost, u.String(), map[string]string{"Content-Type": "application/json"}, body); again.status == http.StatusOK {
		t.Fatalf("second join with the same token: %s; want a refusal", again.String())
	}
	list := object(t, j.memberCLI(t, "mcp", "server", "team", "list", "--app", j.app).stdout)
	if !strings.Contains(compact(list), j.memberID) {
		t.Fatalf("team list = %s; want the new member", compact(list))
	}
}

// memberKeyCalls: the member's own key calls the API.
func (j *consumerTeamsJourney) memberKeyCalls(t *testing.T) {
	eventually(t, "the member's key calls the API", 2*time.Minute, 3*time.Second, func() (bool, string) {
		r := j.call(j.memberKey)
		return r.status == http.StatusOK, r.String()
	})
}

// memberCapRefuses: a cap on the member refuses them with 429 while the
// owner keeps calling.
func (j *consumerTeamsJourney) memberCapRefuses(t *testing.T) {
	if res := j.memberCLI(t, "mcp", "server", "team", "cap", "--app", j.app, j.memberID, "1"); res.exit != 0 {
		t.Fatalf("team cap: exit %d: %s", res.exit, res.problem())
	}
	// The member has used at least one unit this month already; the gateway
	// picks the cap up when its plan cache refreshes.
	eventually(t, "the member cap refuses the member", 3*time.Minute, 3*time.Second, func() (bool, string) {
		r := j.call(j.memberKey)
		return r.status == http.StatusTooManyRequests && strings.Contains(string(r.body), "consumer_member_limit_exceeded"), r.String()
	})
	if r := j.call(j.ownerKey); r.status != http.StatusOK {
		t.Fatalf("owner call while the member is capped: %s; want 200", r.String())
	}
}

// memberRemoved: removing the member revokes their key.
func (j *consumerTeamsJourney) memberRemoved(t *testing.T) {
	res := j.memberCLI(t, "mcp", "server", "team", "remove", "--app", j.app, j.memberID)
	if res.exit != 0 {
		t.Fatalf("team remove: exit %d: %s", res.exit, res.problem())
	}
	if n := num(object(t, res.stdout), "keys_revoked"); n < 1 {
		t.Fatalf("team remove revoked %v keys; want the member's key", n)
	}
	eventually(t, "the removed member's key is refused", 2*time.Minute, 3*time.Second, func() (bool, string) {
		r := j.call(j.memberKey)
		return r.status == http.StatusUnauthorized, r.String()
	})
	if r := j.call(j.ownerKey); r.status != http.StatusOK {
		t.Fatalf("owner call after the removal: %s; want 200", r.String())
	}
}
