package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// loginCloneRelease makes a table only signed-in users read, so a token the
// Data API accepts is visible as a 200 with the row.
const loginCloneRelease = `import pg from 'pg'

const client = new pg.Client({ connectionString: process.env.MIGRATION_DATABASE_URL, connectionTimeoutMillis: 30000 })
await client.connect()
try {
  await client.query(` + "`" + `
    CREATE SCHEMA IF NOT EXISTS api;
    CREATE TABLE IF NOT EXISTS api.member_notes (id text PRIMARY KEY, body text NOT NULL);
    ALTER TABLE api.member_notes ENABLE ROW LEVEL SECURITY;
    DROP POLICY IF EXISTS members_read ON api.member_notes;
    CREATE POLICY members_read ON api.member_notes FOR SELECT
      USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'user');` + "`" + `)
  await client.query('INSERT INTO api.member_notes (id, body) VALUES ($1, $2) ON CONFLICT (id) DO NOTHING', ['run', 'members only'])
} finally {
  await client.end()
}
`

// loginClone is the state TestDataAPIAuthLoginClone's steps share.
type loginClone struct {
	tg                    *target
	project, database     string
	web, auth, api        string
	email, password       string
	prodToken, stageToken string
	stageAuth, stageAPI   string
	prodKeys              map[string]bool
}

// TestDataAPIAuthLoginClone is ADR-590's amendment 2026-12-18 as a customer
// sees it: a project whose Auth app and Data API share one managed database
// (an `auth` and a `data_api` login), with the Data API trusting the Auth
// app's tokens. A full clone of production must give the stage its own
// signing keys, point the stage's Data API at the stage's Auth, and start the
// stage's Auth without an email provider. Tokens then never cross between the
// environments, and a user copied with the database signs in on the stage.
//
// `auth create` and `data-api create` make apps outside any project, so the
// journey creates both apps in the project through the API and lets the CLI
// configure them with --resume.
//
// It skips while full environment clones are not admitted on the target or
// Auth is not released to the account.
func TestDataAPIAuthLoginClone(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "application-auth")
	j := &loginClone{tg: tg, project: tg.slug("lclone"), database: tg.slug("lclone-db"),
		password: "Journey-" + tg.runID + "-Clone-Staple-7"}
	j.email = "clone-journey-" + strings.ToLower(tg.runID) + "@example.com"
	tg.addSensitive(j.password)
	const stage = "lclone"
	j.web, j.auth, j.api = tg.app(t, "lcweb"), tg.app(t, "lcauth"), tg.app(t, "lcapi")
	t.Cleanup(func() { j.cleanupProject(t) })
	t.Cleanup(func() { j.cleanupDatabase(t) })
	// Apps holding a database binding refuse a plain delete; tg.app's
	// cleanups then find them gone.
	t.Cleanup(func() {
		for _, app := range []string{j.api, j.auth} {
			j.deleteBound(t, app)
		}
	})
	t.Cleanup(func() { j.cleanupStage(t, stage) })
	s := newStory(t)

	s.step("deploy_project", j.deployProject)
	s.step("create_database", j.createDatabase)
	s.step("create_auth_in_project", j.createAuth)
	s.step("create_data_api_in_project", j.createAPI)
	s.step("production_token_reads", func(t *testing.T) {
		j.prodToken = j.signUp(t)
		j.readsWith(t, j.tg.appURL(j.api), j.prodToken, http.StatusOK)
	})
	s.step("record_production_keys", func(t *testing.T) { j.prodKeys = j.keyIDs(t, j.tg.appURL(j.auth)) })

	cloneOff := ""
	s.step("full_clone_production", func(t *testing.T) {
		res := tg.runWithEnv(t, append(fullClonesCLI, applicationAuthCLI...), 45*time.Minute, "env", "create", stage, "--from", "production",
			"--project", j.project, "--full", "--wait", "--timeout", "40m")
		if fullCloneUnavailable(res) {
			cloneOff = res.problem()
			t.Skipf("full environment clones are not admitted on this target: %s", tg.redact(res.problem()))
		}
		if res.exit != 0 {
			t.Fatalf("full clone failed (exit %d): %s\noutput: %s", res.exit, tg.redact(res.problem()), tg.redact(tail(string(res.stdout), 2000)))
		}
		t.Logf("metric login_full_clone_s=%.1f", res.elapsed.Seconds())
		doc := object(t, res.stdout)
		if str(doc, "succeeded") != "true" || str(doc, "clone_operation.status") != "ready" {
			t.Fatalf("full clone did not finish ready: %s", compact(doc))
		}
	})
	if cloneOff != "" {
		t.Skipf("full environment clones are not admitted on this target: %s", cloneOff)
	}

	s.step("stage_names_its_urls", func(t *testing.T) {
		doc := object(t, tg.ok(t, time.Minute, "environment", "get", j.project, stage).stdout)
		for _, w := range asSlice(field(doc, "workloads")) {
			switch str(w, "workload_slug") {
			case j.auth:
				j.stageAuth = strings.TrimSuffix(str(w, "url"), "/")
			case j.api:
				j.stageAPI = strings.TrimSuffix(str(w, "url"), "/")
			}
		}
		if j.stageAuth == "" || j.stageAPI == "" || j.stageAuth == tg.appURL(j.auth) || j.stageAPI == tg.appURL(j.api) {
			t.Fatalf("stage urls auth=%q api=%q in %s; want each app's own stage address", j.stageAuth, j.stageAPI, compact(doc))
		}
		eventually(t, "the stage's Auth serves", 5*time.Minute, 5*time.Second, func() (bool, string) {
			r := get(j.stageAuth + "/auth/v1/health")
			return r.status == http.StatusOK, r.String()
		})
	})

	s.check("stage_signs_with_its_own_keys", func(t *testing.T) {
		for kid := range j.keyIDs(t, j.stageAuth) {
			if j.prodKeys[kid] {
				t.Fatalf("the stage's JWKS publishes production key %s", kid)
			}
		}
	})

	s.check("stage_auth_names_its_own_host", func(t *testing.T) {
		doc := jsonBody(t, get(j.stageAuth+"/settings/v1"))
		if issuer := str(doc, "issuer"); issuer != "" && !strings.HasPrefix(issuer, j.stageAuth) {
			t.Fatalf("the stage's Auth issues tokens as %q, want its own host %s", issuer, j.stageAuth)
		}
	})

	s.check("stage_email_is_held", func(t *testing.T) {
		if doc := jsonBody(t, get(tg.appURL(j.auth)+"/settings/v1")); str(doc, "email.configured") != "true" {
			t.Fatalf("production's Auth has no email provider, so the hold proves nothing: %s", compact(field(doc, "email")))
		}
		if doc := jsonBody(t, get(j.stageAuth+"/settings/v1")); str(doc, "email.configured") != "false" {
			t.Fatalf("the stage's Auth kept an email provider: %s", compact(field(doc, "email")))
		}
	})

	s.step("copied_user_signs_in_on_stage", func(t *testing.T) {
		eventually(t, "sign-in on the stage", 3*time.Minute, 5*time.Second, func() (bool, string) {
			r := send(http.MethodPost, j.stageAuth+"/auth/v1/token?grant_type=password", map[string]string{"Content-Type": "application/json"},
				mustJSON(map[string]string{"email": j.email, "password": j.password}))
			if r.status != http.StatusOK {
				return false, tg.redact(r.String())
			}
			j.stageToken = str(jsonBody(t, r), "access_token")
			return j.stageToken != "", "no access_token"
		})
		tg.addSensitive(j.stageToken)
	})

	s.check("stage_data_api_trusts_stage_auth", func(t *testing.T) {
		eventually(t, "the stage's Data API serves", 5*time.Minute, 5*time.Second, func() (bool, string) {
			r := j.read(j.stageAPI, j.stageToken)
			return r.status == http.StatusOK, tg.redact(r.String())
		})
		j.readsWith(t, j.stageAPI, j.stageToken, http.StatusOK)
	})

	s.check("tokens_do_not_cross", func(t *testing.T) {
		j.readsWith(t, j.stageAPI, j.prodToken, http.StatusUnauthorized)
		j.readsWith(t, tg.appURL(j.api), j.stageToken, http.StatusUnauthorized)
	})
}

func (j *loginClone) deployProject(t *testing.T) {
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "web"), os.DirFS(probeSource(t, "login-clone"))); err != nil {
		t.Fatalf("copy probe app: %v", err)
	}
	compose := "services:\n  " + j.web + ":\n    build: ./web\n    ports: [\"8080:8080\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatalf("write compose.yaml: %v", err)
	}
	j.tg.deploySlots <- struct{}{}
	defer func() { <-j.tg.deploySlots }()
	res := j.tg.exec(t, j.tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--project",
		"--project-slug", j.project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes")
	if res.exit != 0 {
		t.Fatalf("project deploy failed (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
}

func (j *loginClone) createDatabase(t *testing.T) {
	region := os.Getenv("GREGALE_E2E_POSTGRES_REGION")
	if region == "" {
		region = "us-east-1"
	}
	j.tg.ok(t, 5*time.Minute, "postgres", "create", j.database, "--region", region, "--class", "development", "--scale-to-zero")
	eventually(t, "database "+j.database+" ready", 15*time.Minute, 15*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "postgres", "get", j.database)
		if res.exit != 0 {
			return false, res.problem()
		}
		doc := object(t, res.stdout)
		return str(doc, "state") == "ready", "state " + str(doc, "state")
	})
}

// createInProject makes an empty app in the project, the only way to put an
// Auth app or a Data API in one.
func (j *loginClone) createInProject(t *testing.T, slug string) {
	project := object(t, j.tg.ok(t, time.Minute, "project", "get", j.project).stdout)
	r := j.tg.apiCall(http.MethodPost, "/v1/apps", map[string]any{
		"slug": slug, "type": "app", "require_authn": false, "project_id": str(project, "id"),
	}, j.tg.scopedKey(t, "lclone-key", "deploy:write"))
	if r.status != http.StatusCreated && r.status != http.StatusOK {
		t.Fatalf("create %s in project %s: %s", slug, j.project, j.tg.redact(r.String()))
	}
}

func (j *loginClone) createAuth(t *testing.T) {
	j.createInProject(t, j.auth)
	// A provider that is never asked to send: the stage must start without it.
	res := j.tg.execInEnv(t, j.tg.token, j.tg.home, "re_journey_never_sends", applicationAuthCLI, 25*time.Minute, "auth", "create", j.auth,
		"--database", j.database, "--site-url", "https://example.com", "--autoconfirm", "--resume",
		"--email-provider", "resend", "--email-from", "Journey <journey@example.com>", "--email-api-key-stdin")
	if res.exit != 0 {
		t.Fatalf("auth create --resume failed (exit %d): %s", res.exit, j.tg.redact(res.problem()))
	}
	eventually(t, "Auth app "+j.auth+" serving", 5*time.Minute, 10*time.Second, func() (bool, string) {
		r := get(j.tg.appURL(j.auth) + "/auth/v1/health")
		return r.status == http.StatusOK, r.String()
	})
}

func (j *loginClone) createAPI(t *testing.T) {
	j.createInProject(t, j.api)
	dir := filepath.Join(t.TempDir(), "migrations")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "release.mjs"), []byte(loginCloneRelease), 0o644); err != nil {
		t.Fatal(err)
	}
	issuer := j.tg.appURL(j.auth) + "/auth/v1"
	j.tg.ok(t, 25*time.Minute, "data-api", "create", j.api, "--database", j.database, "--resume",
		"--issuer", issuer, "--jwks-url", issuer+"/.well-known/jwks.json", "--audience", "authenticated", "--migrations", dir)
	eventually(t, "Data API "+j.api+" healthy", 5*time.Minute, 10*time.Second, func() (bool, string) {
		res := j.tg.run(t, time.Minute, "data-api", "health", j.api)
		doc := object(t, res.stdout)
		return res.exit == 0 && str(doc, "status") == "healthy", "status " + str(doc, "status")
	})
}

func (j *loginClone) signUp(t *testing.T) string {
	r := send(http.MethodPost, j.tg.appURL(j.auth)+"/auth/v1/signup", map[string]string{"Content-Type": "application/json"},
		mustJSON(map[string]string{"email": j.email, "password": j.password}))
	token := str(jsonBody(t, r), "access_token")
	if r.status != http.StatusOK || token == "" {
		t.Fatalf("sign-up = %s, want 200 with a session", j.tg.redact(r.String()))
	}
	j.tg.addSensitive(token)
	return token
}

func (j *loginClone) read(base, token string) httpResult {
	return send(http.MethodGet, base+"/rest/v1/member_notes?select=id,body", map[string]string{"Authorization": "Bearer " + token}, nil)
}

// readsWith checks the API at base answers want for token: 200 with the
// members-only row, or a refusal of the token.
func (j *loginClone) readsWith(t *testing.T, base, token string, want int) {
	t.Helper()
	r := j.read(base, token)
	if r.status != want || (want == http.StatusOK && !strings.Contains(string(r.body), `"id":"run"`)) {
		t.Fatalf("GET %s/rest/v1/member_notes = %s, want %d", base, j.tg.redact(r.String()), want)
	}
}

func (j *loginClone) keyIDs(t *testing.T, base string) map[string]bool {
	t.Helper()
	doc := jsonBody(t, get(base+"/auth/v1/.well-known/jwks.json"))
	ids := map[string]bool{}
	for _, k := range asSlice(field(doc, "keys")) {
		if kid := str(k, "kid"); kid != "" {
			ids[kid] = true
		}
	}
	if len(ids) == 0 {
		t.Fatalf("%s publishes no signing keys: %s", base, compact(doc))
	}
	return ids
}

func (j *loginClone) deleteBound(t *testing.T, app string) {
	if j.tg.keep && t.Failed() {
		return
	}
	if res := j.tg.run(t, 5*time.Minute, "app", "delete", app, "--delete-bindings", "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete %s (%s)", app, res.problem())
	}
}

func (j *loginClone) cleanupStage(t *testing.T, stage string) {
	if j.tg.keep && t.Failed() {
		return
	}
	res := j.tg.run(t, 5*time.Minute, "environment", "delete", j.project, stage, "--yes")
	if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete environment %s/%s (%s)", j.project, stage, res.problem())
	}
}

func (j *loginClone) cleanupDatabase(t *testing.T) {
	if j.tg.keep && t.Failed() {
		return
	}
	if res := j.tg.run(t, 5*time.Minute, "postgres", "delete", j.database, "--purge", "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete database %s (%s)", j.database, res.problem())
	}
}

func (j *loginClone) cleanupProject(t *testing.T) {
	if j.tg.keep && t.Failed() {
		return
	}
	res := j.tg.run(t, 2*time.Minute, "project", "delete", j.project, "--yes")
	if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete project %s (%s)", j.project, res.problem())
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
