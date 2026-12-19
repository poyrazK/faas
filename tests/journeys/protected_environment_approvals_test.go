package journeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProtectedEnvironmentApprovals (ADR-20261205155648): in an
// organization's protected production environment, a developer's key deploy
// builds and waits staged without traffic; the key cannot approve it, and
// the owner's approval starts it. The owner deploys there directly from the
// CLI login (amendment 3). The developer is the second account
// (GREGALE_E2E_OTHER_TOKEN): a change requested with a key the owner minted
// would be the owner's own, which the owner may not approve. Minting it is an
// organization route, so that token must be the second account's sign-in key
// (`gregale login`), not a key it minted (ADR-20261129100000 amendment 1).
// Skips while
// protected_environment_approvals is off for the account (the change routes
// answer 404).
func TestProtectedEnvironmentApprovals(t *testing.T) {
	tg := needs(t, tierFull, true)
	if tg.otherToken == "" {
		t.Skip("needs a second account as the developer: set GREGALE_E2E_OTHER_TOKEN")
	}
	t.Parallel()
	org := tg.slug("apr-org")
	project := tg.slug("apr")
	web := tg.app(t, "aprweb")
	production := tg.appURL(web)

	res := tg.run(t, time.Minute, "org", "create", "--slug", org, "--name", "E2E approvals "+tg.runID)
	if res.exit != 0 && strings.Contains(string(res.stderr)+string(res.stdout), "org_free_limit_exceeded") {
		t.Skip("the account has used its Free organization this month")
	}
	if res.exit != 0 {
		t.Fatalf("gregale org create failed (exit %d): %s", res.exit, tg.redact(res.problem()))
	}
	var keyID string
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		tg.run(t, time.Minute, "--org", org, "environment", "unprotect", "production", "--project", project)
		if keyID != "" {
			tg.run(t, time.Minute, "org", "keys", "rm", "--org", org, keyID)
		}
		if res := tg.run(t, 2*time.Minute, "--org", org, "project", "delete", project, "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
		if res := tg.run(t, time.Minute, "org", "delete", org, "--yes"); res.exit != 0 {
			t.Logf("warning: cleanup could not delete org %s (%s); delete it in the browser", org, res.problem())
		}
	})

	dir := shopServices(t)
	compose := "services:\n  " + web + ":\n    build: ./web\n    ports: [\"8080:8080\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	deploy := func(t *testing.T, token string) cliResult {
		t.Helper()
		tg.deploySlots <- struct{}{}
		defer func() { <-tg.deploySlots }()
		args := []string{"deploy", "--project", "--project-slug", project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes"}
		if token == tg.token {
			args = append([]string{"--org", org}, args...)
		}
		return tg.exec(t, token, t.TempDir(), deployLimit+5*time.Minute, args...)
	}
	var key, changeID string
	s := newStory(t)

	s.step("owner_deploys_project", func(t *testing.T) {
		if res := deploy(t, tg.token); res.exit != 0 {
			t.Fatalf("owner deploy failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
		}
		tg.ok(t, time.Minute, "app", web, "--no-require-authn")
		eventually(t, "production serves", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(production + "/")
			return r.status == 200 && strings.Contains(string(r.body), `"service":"web"`), r.String()
		})
	})

	s.step("protect_production", func(t *testing.T) {
		res := tg.run(t, time.Minute, "--org", org, "environment", "change", "list", project, "production")
		if res.exit != 0 && strings.Contains(res.problem(), "not_found") {
			s.blocked = "protect_production" // the later steps assume holds
			t.Skip("protected environment approvals are off for this account")
		}
		tg.ok(t, time.Minute, "--org", org, "environment", "protect", "production", "--project", project)
	})

	s.step("developer_joins", func(t *testing.T) {
		email := str(object(t, tg.runAs(t, tg.otherToken, time.Minute, "whoami").stdout), "email")
		if email == "" {
			t.Fatal("whoami for the second account printed no email")
		}
		inv := object(t, tg.ok(t, time.Minute, "org", "members", "invite", "--org", org, "--email", email, "--role", "developer", "--no-email").stdout)
		token := str(inv, "token")
		if token == "" {
			t.Fatalf("invite printed no token: %s", compact(inv))
		}
		tg.addSensitive(token)
		if res := tg.runAs(t, tg.otherToken, time.Minute, "org", "invitation", "accept", token); res.exit != 0 {
			t.Fatalf("second account could not accept (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
	})

	s.step("developer_key", func(t *testing.T) {
		res := tg.runAs(t, tg.otherToken, time.Minute, "org", "keys", "add", "--org", org, "--label", tg.slug("apr-dev"), "--role", "developer")
		if res.exit != 0 && strings.Contains(res.problem(), "bound to another application or organization") {
			// Only a sign-in key acts as the person in a company
			// organization (ADR-20261129100000 amendment 1).
			s.blocked = "developer_key"
			t.Skip("GREGALE_E2E_OTHER_TOKEN must be the second account's sign-in key: run `gregale login --insecure-storage` as that account with a private HOME and use the token file it writes")
		}
		if res.exit != 0 {
			t.Fatalf("developer could not mint an org key (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		key = apiKeyRe.FindString(string(res.stdout))
		keyID = str(object(t, res.stdout), "id")
		if key == "" || keyID == "" {
			t.Fatal("org key create printed no key or id")
		}
		tg.addSensitive(key)
	})

	s.step("developer_deploy_is_held", func(t *testing.T) {
		res := deploy(t, key)
		if res.exit != 0 {
			t.Fatalf("developer deploy failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
		}
		for _, change := range objects(t, tg.ok(t, time.Minute, "--org", org, "environment", "change", "list", project, "production").stdout) {
			if str(change, "state") == "pending" && str(change, "kind") == "deploy" {
				changeID = str(change, "id")
			}
		}
		if changeID == "" {
			t.Fatalf("no pending deploy change after the developer's deploy; deploy said: %s", tg.redact(tail(string(res.stdout), 1500)))
		}
	})

	s.step("production_unchanged_while_held", func(t *testing.T) {
		r := get(production + "/")
		if r.status != 200 || !strings.Contains(string(r.body), `"service":"web"`) {
			t.Fatalf("production while the deploy is held: %s", r.String())
		}
	})

	s.step("developer_cannot_approve", func(t *testing.T) {
		res := tg.runAs(t, key, time.Minute, "environment", "change", "approve", project, "production", changeID)
		if res.exit == 0 {
			t.Fatal("a developer key approved its own held change")
		}
	})

	s.step("owner_approves", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "--org", org, "environment", "change", "approve", project, "production", changeID, "--comment", "journey")
		doc := object(t, tg.ok(t, time.Minute, "--org", org, "environment", "change", "get", project, "production", changeID).stdout)
		if st := str(doc, "state"); st == "pending" || st == "rejected" {
			t.Fatalf("change after approval = %s", compact(doc))
		}
	})

	// Slice 2: the developer's rollback waits too, and approving it runs it.
	var rollbackID string
	s.step("developer_rollback_is_held", func(t *testing.T) {
		eventually(t, "the developer's rollback is held", 5*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.runAs(t, key, time.Minute, "rollback", web)
			if res.exit == 0 || res.problemCode() != "environment_change_approval_required" {
				return false, fmt.Sprintf("exit %d: %s", res.exit, tg.redact(res.problem()))
			}
			var p struct {
				EnvironmentChange struct{ ID, Kind, State string } `json:"environment_change"`
			}
			if json.Unmarshal(bytes.TrimSpace(res.stderr), &p) != nil || p.EnvironmentChange.Kind != "rollback" || p.EnvironmentChange.State != "pending" {
				return false, tg.redact(tail(string(res.stderr), 1500))
			}
			rollbackID = p.EnvironmentChange.ID
			return rollbackID != "", ""
		})
	})

	s.step("developer_repeats_approved_rollback", func(t *testing.T) {
		out := object(t, tg.ok(t, 3*time.Minute, "--org", org, "environment", "change", "approve", project, "production", rollbackID, "--comment", "journey").stdout)
		if out["started"] == true {
			t.Fatalf("approving the rollback ran it; the requester repeats it: %s", compact(out))
		}
		if res := tg.runAs(t, key, 3*time.Minute, "rollback", web); res.exit != 0 {
			t.Fatalf("the developer's approved rollback did not run: %s", tg.redact(res.problem()))
		}
		eventually(t, "production serves after the rollback", 3*time.Minute, 3*time.Second, func() (bool, string) {
			r := get(production + "/")
			return r.status == 200 && strings.Contains(string(r.body), `"service":"web"`), r.String()
		})
		if res := tg.runAs(t, key, time.Minute, "rollback", web); res.exit == 0 {
			t.Fatal("a second rollback ran without a new approval")
		}
	})
}
