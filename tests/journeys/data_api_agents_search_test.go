package journeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// GA inventory rows: MCP data tools on a Data API (ADR-20261129150000),
// embeddings done by the Data API (ADR-20261129170000 and amendment 1),
// scheduled jobs (ADR-20261130160000) and row history (ADR-20261130180000).
// One database serves every story,
// because creating one takes most of the run.

// dataAPISearchSQL is the journey's own table: rows a server key may read
// and write, seeded before search is added, so the backfill embeds them.
// It enables pgvector in SQL: `postgres extensions enable` is a native
// PostgreSQL operation that provider-backed installations do not offer.
const dataAPISearchSQL = `CREATE EXTENSION IF NOT EXISTS vector;
CREATE TABLE api.journey_docs (
  id text PRIMARY KEY,
  title text NOT NULL,
  body text NOT NULL
);
ALTER TABLE api.journey_docs ENABLE ROW LEVEL SECURITY;
CREATE POLICY servers_manage ON api.journey_docs
  USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server')
  WITH CHECK ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server');
INSERT INTO api.journey_docs (id, title, body) VALUES
  ('refunds', 'Refund policy', 'Refunds are paid within fourteen days of a return'),
  ('shipping', 'Shipping times', 'Parcels leave the warehouse every weekday morning'),
  ('privacy', 'Privacy notice', 'We keep account data only while the account is open');
`

// dataAPIStoragePolicySQL lets server keys manage every stored file.
const dataAPIStoragePolicySQL = `
CREATE POLICY servers_manage_files ON api.storage_objects
  USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server')
  WITH CHECK ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server');
`

// dataAPIAgentNotesSQL is the scoped agent's table (ADR-20261205134954):
// its policy reads the gregale_agent claim and the subject, so only the row
// for journey-bot as svc_journey comes back.
const dataAPIAgentNotesSQL = `CREATE TABLE api.journey_agent_notes (
  note text PRIMARY KEY,
  agent text NOT NULL,
  subject text NOT NULL
);
ALTER TABLE api.journey_agent_notes ENABLE ROW LEVEL SECURITY;
CREATE POLICY agent_reads_its_notes ON api.journey_agent_notes FOR SELECT
  USING (agent = current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_agent'
     AND subject = current_setting('request.jwt.claims', true)::jsonb ->> 'sub');
INSERT INTO api.journey_agent_notes (note, agent, subject) VALUES
  ('mine', 'journey-bot', 'svc_journey'), ('another-agents', 'other-bot', 'svc_journey'), ('another-subjects', 'journey-bot', 'svc_other');
`

// dataAPIJobsSQL is the scheduled job's table and functions
// (ADR-20261130160000): two expired sessions and one live one; the cleanup
// job deletes the expired ones as the cron identity, and the broken job
// raises so its run fails.
const dataAPIJobsSQL = `CREATE TABLE api.journey_sessions (
  id text PRIMARY KEY,
  expires_at timestamptz NOT NULL
);
ALTER TABLE api.journey_sessions ENABLE ROW LEVEL SECURITY;
CREATE POLICY servers_read ON api.journey_sessions
  USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'server');
CREATE POLICY cron_cleans ON api.journey_sessions FOR DELETE
  USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'cron');
CREATE POLICY cron_reads ON api.journey_sessions FOR SELECT
  USING ((current_setting('request.jwt.claims', true)::jsonb ->> 'gregale_access') = 'cron');
INSERT INTO api.journey_sessions (id, expires_at) VALUES
  ('old-1', now() - interval '40 days'), ('old-2', now() - interval '31 days'), ('live', now() + interval '1 day');
CREATE FUNCTION api.journey_expire_sessions(days int DEFAULT 30) RETURNS int
LANGUAGE sql AS $$
  WITH gone AS (DELETE FROM api.journey_sessions WHERE expires_at < now() - make_interval(days => days) RETURNING 1)
  SELECT count(*)::int FROM gone
$$;
CREATE FUNCTION api.journey_broken_job() RETURNS int
LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'journey job fails on purpose'; END $$;
COMMENT ON FUNCTION api.journey_expire_sessions(int) IS '@gregale:rpc';
COMMENT ON FUNCTION api.journey_broken_job() IS '@gregale:rpc';
`

// dataAPIAgentsSearchJourney is the state the steps share.
type dataAPIAgentsSearchJourney struct {
	tg          *target
	root        *testing.T
	database    string
	app         string
	dir         string // the project holding migrations/
	integration string
	mcp         *mcpSession
	// mcpConnection is the agent key's id, the connection agent scopes name.
	mcpConnection string
	deleted       bool
	noAI          bool // GREGALE_E2E_DATA_API_NO_AI: the target offers no AI gateway
}

// TestDataAPIAgentsAndSearch is a customer's journey with a Data API that
// agents use and that searches its rows by meaning: start from the starter's
// migrations, add a table, add search with embeddings done by the Data API,
// create the API, bind an AI integration, redeploy, and wait for the rows
// that were there before search to be embedded. Then an agent reads the
// schema and the rows through MCP, searches by text through the match
// function, and finds a write waits for a person once the connection opts into approvals. Last, the
// drain schedule is set and removed, and the API and database are deleted.
//
// The run's shared probe is the AI provider: its /v1/embeddings answers
// bag-of-words vectors, so no real provider key is needed and a query that
// repeats a row's words finds that row first.
func TestDataAPIAgentsAndSearch(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &dataAPIAgentsSearchJourney{tg: tg, root: t}
	j.app = tg.app(t, "data-search")
	j.database = tg.slug("search-db")
	// The API goes before the database; the AI integration first of all.
	t.Cleanup(func() { j.cleanupDatabase(t) })
	t.Cleanup(func() { j.cleanupAPI(t) })
	t.Cleanup(func() { j.cleanupIntegration(t) })
	// With GREGALE_E2E_DATA_API_NO_AI=1 the steps that need an AI
	// integration report skipped, for targets whose AI gateway is off; the
	// search migration still ships, so release and schema checks cover it.
	j.noAI = os.Getenv("GREGALE_E2E_DATA_API_NO_AI") == "1"
	features := []string{"managed-postgres", "data-api", "ai-gateway"}
	if j.noAI {
		features = features[:2]
	}
	s := newStory(t)
	s.step("features_enabled", func(t *testing.T) { featureEnabled(t, tg, features...) })
	s.step("create_database", j.createDatabase)
	s.step("write_migrations", j.writeMigrations)
	s.step("create_api", j.createAPI)
	s.step("add_ai_and_redeploy", j.needsAI(j.addAIAndRedeploy))
	s.check("search_status_reports_backfill", j.needsAI(j.backfillReported))
	s.step("mcp_on", j.mcpOn)
	s.check("mcp_reads_schema_and_rows", j.mcpReads)
	s.check("mcp_searches_by_text", j.needsAI(j.mcpSearches))
	s.check("mcp_write_waits_once_approvals_opted_in", j.mcpWriteWaits)
	s.check("query_insights_rank_shapes", j.queryInsights)
	s.check("drain_schedule_set_and_removed", j.drainSchedule)
	s.check("scheduled_job_runs_as_cron_and_is_removed", j.scheduledJob)
	s.check("signed_file_link_lasts_and_ends_on_replace", j.signedFileLink)
	// Last of the MCP checks: the scope narrows the shared agent session.
	s.check("agent_scope_holds_tables_subject_and_claim", j.agentScope)
	s.step("data_api_delete", j.deleteAPI)
}

// needsAI skips fn when the run has no AI gateway.
func (j *dataAPIAgentsSearchJourney) needsAI(fn func(t *testing.T)) func(t *testing.T) {
	return func(t *testing.T) {
		if j.noAI {
			t.Skip("GREGALE_E2E_DATA_API_NO_AI=1: needs an AI integration")
		}
		fn(t)
	}
}

func (j *dataAPIAgentsSearchJourney) createDatabase(t *testing.T) {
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

// writeMigrations starts from the starter's migrations, adds the journey's
// table, then lets search add write the embedding migration after it.
func (j *dataAPIAgentsSearchJourney) writeMigrations(t *testing.T) {
	j.dir = filepath.Join(j.root.TempDir(), "project") // outlives this step: later steps deploy it
	j.tg.ok(t, 2*time.Minute, "init", "--template", "data-api-starter", "--path", j.dir)
	migrations := filepath.Join(j.dir, "migrations")
	if err := os.WriteFile(filepath.Join(migrations, "sql", "0100_journey_docs.sql"), []byte(dataAPISearchSQL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migrations, "sql", "0101_journey_jobs.sql"), []byte(dataAPIJobsSQL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migrations, "sql", "0103_journey_agent_notes.sql"), []byte(dataAPIAgentNotesSQL), 0o644); err != nil {
		t.Fatal(err)
	}
	// File storage, with files a server key manages (signed links,
	// ADR-20261021101510 amendment 4).
	storage := string(j.tg.ok(t, time.Minute, "data-api", "storage", "sql").stdout) + dataAPIStoragePolicySQL
	if err := os.WriteFile(filepath.Join(migrations, "sql", "0102_journey_storage.sql"), []byte(storage), 0o644); err != nil {
		t.Fatal(err)
	}
	// Row history (ADR-20261130180000) records what the cleanup job deletes.
	j.tg.ok(t, time.Minute, "data-api", "history", "add", "api.journey_sessions", "--migrations", migrations)
	j.tg.ok(t, time.Minute, "data-api", "search", "add", "api.journey_docs", "--embed-with", "text-embedding-3-small",
		"--source", "title,body", "--migrations", migrations)
	files, _ := filepath.Glob(filepath.Join(migrations, "sql", "*_search_journey_docs.sql"))
	if len(files) != 1 {
		t.Fatalf("search add wrote %d search migrations, want 1", len(files))
	}
}

// createAPI ships the migrations with the runtime. The API verifies user
// tokens against a real issuer's keys; the journey only uses server keys.
func (j *dataAPIAgentsSearchJourney) createAPI(t *testing.T) {
	j.tg.ok(t, 25*time.Minute, "data-api", "create", j.app, "--database", j.database,
		"--issuer", "https://accounts.google.com", "--jwks-url", "https://www.googleapis.com/oauth2/v3/certs",
		"--audience", "gregale-e2e", "--migrations", filepath.Join(j.dir, "migrations"))
}

// addAIAndRedeploy binds the probe as the app's OpenAI-compatible provider
// and redeploys, so the runtime starts with GREGALE_AI_BASE_URL.
func (j *dataAPIAgentsSearchJourney) addAIAndRedeploy(t *testing.T) {
	_, provider := j.tg.sharedProbe(t)
	key := "sk-e2e-" + randomHex(t, 24)
	j.tg.addSensitive(key)
	doc := object(t, j.tg.runWithEnvOK(t, []string{"OPENAI_API_KEY=" + key}, 2*time.Minute,
		"add", "ai", "--app", j.app, "--provider", "openai", "--name", j.tg.slug("search-ai"), "--origin", provider).stdout)
	j.integration = str(doc, "integration_id")
	if j.integration == "" || str(doc, "env.GREGALE_AI_BASE_URL") == "" {
		t.Fatalf("add ai should create an integration and set GREGALE_AI_BASE_URL: %s", compact(doc))
	}
	j.tg.ok(t, 25*time.Minute, "data-api", "deploy", j.app, "--migrations", filepath.Join(j.dir, "migrations"))
}

// backfillReported waits for search status to show the seeded rows embedded:
// the runtime reports progress through usage reporting at most once a
// minute, without the CLI waking the API.
func (j *dataAPIAgentsSearchJourney) backfillReported(t *testing.T) {
	// A request keeps the API awake while it embeds.
	eventually(t, "journey_docs embedded", 8*time.Minute, 20*time.Second, func() (bool, string) {
		get(j.tg.appURL(j.app) + "/rest/v1/")
		res := j.tg.run(t, time.Minute, "data-api", "search", "status", j.app)
		if res.exit != 0 {
			return false, res.problem()
		}
		doc := object(t, res.stdout)
		for _, table := range asList(field(doc, "tables")) {
			if str(table, "table") == "journey_docs" {
				return str(table, "pending") == "0" && str(table, "failed") == "0" && str(doc, "embeddings.last_embedded_at") != "", compact(table)
			}
		}
		return false, "no report for journey_docs yet: " + compact(doc)
	})
}

// mcpOn gives MCP agents the API's data and opens a session with a key that
// may read data and deploy (writes run without a person by default).
func (j *dataAPIAgentsSearchJourney) mcpOn(t *testing.T) {
	j.tg.ok(t, 5*time.Minute, "data-api", "configure", j.app, "--mcp", "on")
	key, id := j.tg.scopedKeyWithID(t, j.root, "data-agent", "agent", "data:read", "deploy:write")
	j.mcpConnection = id
	// The data reads are diagnose tools and the writes operate tools; a
	// session without toolsets lists only the core set.
	j.mcp = openMCP(t, strings.TrimRight(j.tg.api, "/")+"/mcp", key, "diagnose,operate")
	tools := j.mcp.toolNames(t)
	for _, want := range []string{"gregale_get_data_schema", "gregale_query_data", "gregale_call_data_function", "gregale_insert_data"} {
		if !tools[want] {
			t.Fatalf("the agent's session lists no %s", want)
		}
	}
}

func (j *dataAPIAgentsSearchJourney) mcpReads(t *testing.T) {
	schema := j.mcp.callTool(t, "gregale_get_data_schema", map[string]any{"app": j.app})
	for _, want := range []string{"journey_docs", "match_journey_docs"} {
		if !strings.Contains(schema, want) {
			t.Fatalf("gregale_get_data_schema does not name %s: %s", want, tail(schema, 400))
		}
	}
	if strings.Contains(schema, "gregale_embed_jobs") {
		t.Fatalf("the embedding queue is exposed to agents: %s", tail(schema, 400))
	}
	rows := j.mcp.callTool(t, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_docs", "query": "select=id,title&order=id"})
	for _, id := range []string{"privacy", "refunds", "shipping"} {
		if !strings.Contains(rows, `"`+id+`"`) {
			t.Fatalf("gregale_query_data lacks row %s under the server policy: %s", id, tail(rows, 400))
		}
	}
}

// mcpSearches calls the match function with query text: the Data API embeds
// it through the AI integration, and the row sharing its words comes first.
func (j *dataAPIAgentsSearchJourney) mcpSearches(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"query": "refund policy return days", "match_count": 2})
	out := j.mcp.callTool(t, "gregale_call_data_function", map[string]any{"app": j.app, "function": "match_journey_docs", "arguments": json.RawMessage(args)})
	first, refunds := strings.Index(out, `"id":"`), strings.Index(out, `"id":"refunds"`)
	if refunds < 0 || first != refunds {
		t.Fatalf("searching by text did not return the refunds row first: %s", tail(out, 600))
	}
}

// mcpWriteWaits: approvals are opt-in (ADR-20261104140058 amendment
// 2026-12-06). The connection asks only before billing by default; once a
// person opts it into production approvals, an agent's insert waits, and a
// reset returns it to the default. Nothing is inserted, so later checks see
// the seeded rows only.
func (j *dataAPIAgentsSearchJourney) mcpWriteWaits(t *testing.T) {
	// Another run may have left an account default on the shared account.
	j.tg.ok(t, time.Minute, "mcp", "approval", "set", "--reset")
	before := object(t, j.tg.ok(t, time.Minute, "mcp", "connection", "approval", "get", j.mcpConnection).stdout)
	if str(before, "source") != "default" || compact(before["approval_categories"]) != `["billing"]` {
		t.Fatalf("a new connection's approvals: %s", compact(before))
	}
	on := object(t, j.tg.ok(t, time.Minute, "mcp", "connection", "approval", "set", j.mcpConnection, "production").stdout)
	if str(on, "source") != "connection" {
		t.Fatalf("approvals --set production: %s", compact(on))
	}
	defer func() {
		off := object(t, j.tg.ok(t, time.Minute, "mcp", "connection", "approval", "set", j.mcpConnection, "--reset").stdout)
		if str(off, "source") != "default" {
			t.Errorf("approvals --reset: %s", compact(off))
		}
	}()
	result := j.mcp.call(t, "tools/call", map[string]any{"name": "gregale_insert_data", "arguments": map[string]any{
		"app": j.app, "relation": "journey_docs", "rows": map[string]any{"id": "agent", "title": "Agent note", "body": "written by an agent"}}})
	raw, _ := json.Marshal(result)
	if !strings.Contains(string(raw), "approval_required") {
		t.Fatalf("an opted-in agent's insert ran without approval: %s", tail(string(raw), 600))
	}
}

// drainSchedule sets the cron that wakes the parked API to embed, then
// removes it.
func (j *dataAPIAgentsSearchJourney) drainSchedule(t *testing.T) {
	on := object(t, j.tg.ok(t, time.Minute, "data-api", "search", "drain", j.app, "--every", "10m").stdout)
	if str(on, "drain_every") != "10m" {
		t.Fatalf("search drain --every 10m: %s", compact(on))
	}
	crons := j.tg.ok(t, time.Minute, "cron", "list", "--app", j.app).stdout
	if !strings.Contains(string(crons), "/__gregale/hooks/drain") {
		t.Fatalf("the drain cron is not listed: %s", tail(string(crons), 400))
	}
	off := object(t, j.tg.ok(t, time.Minute, "data-api", "search", "drain", j.app, "--every", "off").stdout)
	if str(off, "drain_every") != "" {
		t.Fatalf("search drain --every off: %s", compact(off))
	}
}

// scheduledJob schedules a cleanup job, runs it now and finds the expired
// sessions gone and the live one kept (the job's policy is for the cron
// identity only), sees a failing job's run fail, and removes both.
func (j *dataAPIAgentsSearchJourney) scheduledJob(t *testing.T) {
	j.tg.ok(t, 5*time.Minute, "data-api", "cron", "add", j.app, "cleanup", "--call", "api.journey_expire_sessions",
		"--schedule", "0 3 * * *", "--args", `{"days":30}`)
	t.Cleanup(func() { j.tg.run(t, time.Minute, "data-api", "cron", "remove", j.app, "cleanup") })
	listed := j.tg.ok(t, time.Minute, "data-api", "cron", "list", j.app).stdout
	if !strings.Contains(string(listed), "api.journey_expire_sessions") {
		t.Fatalf("cron list does not show the job: %s", tail(string(listed), 400))
	}
	eventually(t, "cleanup job run succeeds", 6*time.Minute, 20*time.Second, func() (bool, string) {
		res := j.tg.run(t, 3*time.Minute, "data-api", "cron", "run", j.app, "cleanup", "--wait", "2m")
		return res.exit == 0 && str(object(t, res.stdout), "outcome") == "success", res.problem() + " " + tail(string(res.stdout), 300)
	})
	rows := j.mcp.callTool(t, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_sessions", "query": "select=id&order=id"})
	if strings.Contains(rows, "old-1") || strings.Contains(rows, "old-2") || !strings.Contains(rows, `"live"`) {
		t.Fatalf("the cleanup job should delete only the expired sessions: %s", tail(rows, 400))
	}
	j.deletedSessionHistory(t)
	runs := j.tg.ok(t, time.Minute, "data-api", "cron", "runs", j.app, "cleanup").stdout
	if !strings.Contains(string(runs), "success") {
		t.Fatalf("cron runs does not show the successful run: %s", tail(string(runs), 400))
	}

	j.tg.ok(t, 5*time.Minute, "data-api", "cron", "add", j.app, "broken", "--call", "api.journey_broken_job", "--schedule", "0 4 * * *")
	t.Cleanup(func() { j.tg.run(t, time.Minute, "data-api", "cron", "remove", j.app, "broken") })
	failed := j.tg.run(t, 3*time.Minute, "data-api", "cron", "run", j.app, "broken", "--wait", "2m")
	if failed.exit == 0 || str(object(t, failed.stdout), "outcome") != "failed" {
		t.Fatalf("a job whose function raises should fail its run: %s", tail(string(failed.stdout), 400))
	}

	j.tg.ok(t, time.Minute, "data-api", "cron", "remove", j.app, "cleanup")
	j.tg.ok(t, time.Minute, "data-api", "cron", "remove", j.app, "broken")
	crons := j.tg.ok(t, time.Minute, "cron", "list", "--app", j.app).stdout
	if strings.Contains(string(crons), "/__gregale/jobs/") {
		t.Fatalf("removed jobs still have crons: %s", tail(string(crons), 400))
	}
}

// deletedSessionHistory reads a deleted session's history: the server key
// sees it, and the delete names the job that made it.
func (j *dataAPIAgentsSearchJourney) deletedSessionHistory(t *testing.T) {
	args, _ := json.Marshal(map[string]any{"row_key": map[string]any{"id": "old-1"}})
	out := j.mcp.callTool(t, "gregale_call_data_function", map[string]any{"app": j.app, "function": "history_journey_sessions", "arguments": json.RawMessage(args)})
	if !strings.Contains(out, `"op":"delete"`) || !strings.Contains(out, `"actor_access":"cron"`) || !strings.Contains(out, `"actor_job":"cleanup"`) {
		t.Fatalf("the deleted session's history should show the cleanup job's delete: %s", tail(out, 600))
	}
	shown := string(j.tg.ok(t, time.Minute, "data-api", "history", "show", j.app, "api.journey_sessions", "id=old-1").stdout)
	if !strings.Contains(shown, "delete") || !strings.Contains(shown, "cleanup") {
		t.Fatalf("history show does not show the delete by the job: %s", tail(shown, 600))
	}
	j.undoCleanupRun(t)
}

// undoCleanupRun undoes the cleanup job's run from row history (amendment
// 1): a dry run changes nothing, --yes brings both sessions back, and the
// restore is itself recorded.
func (j *dataAPIAgentsSearchJourney) undoCleanupRun(t *testing.T) {
	// The harness sets FAAS_JSON=1; these checks read the text output.
	text := []string{"FAAS_JSON=0"}
	dry := string(j.tg.runWithEnvOK(t, text, time.Minute, "data-api", "history", "restore", j.app, "--job", "cleanup").stdout)
	if !strings.Contains(dry, "Dry run") || !strings.Contains(dry, `id = "old-1": insert the row again`) {
		t.Fatalf("the dry run should show the sessions coming back: %s", tail(dry, 600))
	}
	sessions := func() string {
		return j.mcp.callTool(t, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_sessions", "query": "select=id&order=id"})
	}
	if rows := sessions(); strings.Contains(rows, "old-1") {
		t.Fatalf("a dry run restored rows: %s", tail(rows, 400))
	}
	done := string(j.tg.runWithEnvOK(t, text, time.Minute, "data-api", "history", "restore", j.app, "--job", "cleanup", "--yes").stdout)
	if !strings.Contains(done, "Restored") {
		t.Fatalf("restore did not apply: %s", tail(done, 600))
	}
	if rows := sessions(); !strings.Contains(rows, "old-1") || !strings.Contains(rows, "old-2") {
		t.Fatalf("undoing the cleanup run should bring both sessions back: %s", tail(rows, 400))
	}
	shown := string(j.tg.runWithEnvOK(t, text, time.Minute, "data-api", "history", "show", j.app, "api.journey_sessions", "id=old-1").stdout)
	if !strings.Contains(shown, "insert by server") || !strings.Contains(shown, "restoring #") {
		t.Fatalf("history show does not record the restore: %s", tail(shown, 600))
	}
}

// queryInsights reads the shapes of the MCP reads above (query shapes are
// on for new Data APIs) with the live indexes, from the CLI and the MCP tool
// (ADR-20261130200000).
func (j *dataAPIAgentsSearchJourney) queryInsights(t *testing.T) {
	var report string
	eventually(t, "insights to rank the journey_docs reads", 2*time.Minute, 5*time.Second, func() (bool, string) {
		out := j.tg.ok(t, time.Minute, "--json", "data-api", "insights", j.app, "--since", "1h", "--min-ms", "0").stdout
		// The CLI indents its JSON; compact it so the key check holds.
		var buf bytes.Buffer
		if err := json.Compact(&buf, out); err != nil {
			return false, "insights output is not JSON: " + tail(string(out), 600)
		}
		report = buf.String()
		return strings.Contains(report, ".journey_docs") && strings.Contains(report, `"indexes":"live"`), tail(report, 600)
	})
	// Each report reads the retained request log again, and one read can come
	// back partial ("log_gap") without the reads the previous one had.
	eventually(t, "gregale_get_data_insights to rank the journey_docs reads", time.Minute, 5*time.Second, func() (bool, string) {
		tool := j.mcp.callTool(t, "gregale_get_data_insights", map[string]any{"app": j.app, "since": "1h"})
		return strings.Contains(tool, "journey_docs"), tail(tool, 600)
	})
}

// signedFileLink stores a file with a server key, signs a 7-day download
// link with the CLI and the MCP tool, fetches it straight from the bucket,
// then replaces the file: the old link stops working, the new bytes have
// their own links (ADR-20261021101510 amendment 4).
func (j *dataAPIAgentsSearchJourney) signedFileLink(t *testing.T) {
	// Registered before enable: a bucket left behind makes the app
	// undeletable, so cleanup must run whichever check below fails.
	bucket := j.tg.slug("files")
	// The platform bucket's name: bucket below becomes the Data API's
	// storage name (e2ej_..._files), which bucket purge/delete do not know,
	// so cleanup left the bucket and the app could not be deleted.
	platformBucket := bucket
	t.Cleanup(func() { j.removeStorage(t, platformBucket) })
	enabled := object(t, j.tg.ok(t, 5*time.Minute, "data-api", "storage", "enable", j.app, "--bucket", bucket).stdout)
	buckets := asList(field(enabled, "buckets"))
	if len(buckets) == 1 && str(buckets[0], "name") != "" {
		bucket = str(buckets[0], "name")
	}
	if len(buckets) != 1 || str(buckets[0], "name") == "" {
		t.Fatalf("storage enable bound no bucket: %s", compact(enabled))
	}
	key := str(object(t, j.tg.ok(t, 5*time.Minute, "data-api", "server-key", "create", j.app).stdout), "key")
	if key == "" {
		t.Fatal("server-key create showed no key")
	}
	j.tg.addSensitive(key)
	fileURL := j.tg.appURL(j.app) + "/storage/v1/object/" + bucket + "/journey/report.txt"
	upload := func(body string) {
		eventually(t, "upload "+body, 5*time.Minute, 10*time.Second, func() (bool, string) {
			r := send(http.MethodPut, fileURL, map[string]string{"Authorization": "Bearer " + key, "Content-Type": "text/plain"}, []byte(body))
			return r.status == http.StatusOK, fmt.Sprintf("status %d %s", r.status, tail(string(r.body), 200))
		})
	}
	upload("first version")

	doc := object(t, j.tg.ok(t, time.Minute, "data-api", "storage", "link", j.app, bucket+"/journey/report.txt", "--expires", "7d", "--download-as", "Q4 report.txt").stdout)
	link := str(doc, "url")
	if parsed, err := url.Parse(link); err != nil || parsed.Query().Get("X-Amz-Expires") != "604800" {
		t.Fatalf("storage link did not sign for 7 days: %s", compact(doc))
	}
	got := get(link)
	if got.status != http.StatusOK || string(got.body) != "first version" || !strings.Contains(got.header.Get("Content-Disposition"), `filename="Q4 report.txt"`) {
		t.Fatalf("the signed link served %d %q with Content-Disposition %q", got.status, tail(string(got.body), 200), got.header.Get("Content-Disposition"))
	}
	viaMCP := j.mcp.callTool(t, "gregale_create_data_file_link", map[string]any{"app": j.app, "bucket": bucket, "file": "journey/report.txt", "expires_in_seconds": 600})
	if !strings.Contains(viaMCP, "X-Amz-Expires=600") {
		t.Fatalf("the MCP tool did not sign for 600 seconds: %s", tail(viaMCP, 400))
	}

	upload("second version")
	eventually(t, "the replaced file's link ends", 2*time.Minute, 10*time.Second, func() (bool, string) {
		r := get(link)
		return r.status != http.StatusOK, fmt.Sprintf("old link still answers %d %q", r.status, tail(string(r.body), 100))
	})
	fresh := str(object(t, j.tg.ok(t, time.Minute, "data-api", "storage", "link", j.app, bucket+"/journey/report.txt").stdout), "url")
	if r := get(fresh); r.status != http.StatusOK || string(r.body) != "second version" {
		t.Fatalf("a new link to the replaced file served %d %q", r.status, tail(string(r.body), 200))
	}
	if r := fetch(http.MethodDelete, fileURL, map[string]string{"Authorization": "Bearer " + key}); r.status != http.StatusNoContent {
		t.Fatalf("removing the file answered %d %s", r.status, tail(string(r.body), 200))
	}
}

// agentScope lists the agent's connection with one table, its own subject
// and reads only (ADR-20261205134954). It then sees only that table and only
// the row its claim and subject pick, is refused elsewhere, and the refusal
// shows in the activity. With only listed agents allowed, another agent
// connection is refused.
func (j *dataAPIAgentsSearchJourney) agentScope(t *testing.T) {
	j.tg.ok(t, time.Minute, "data-api", "agents", "add", j.app, "journey-bot", "--connection", j.mcpConnection,
		"--tables", "journey_agent_notes", "--subject", "svc_journey", "--read-only")
	t.Cleanup(func() {
		j.tg.run(t, time.Minute, "data-api", "agents", "mode", j.app, "all")
		j.tg.run(t, time.Minute, "data-api", "agents", "remove", j.app, "journey-bot")
	})
	rows := j.mcp.callTool(t, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_agent_notes", "query": "select=note"})
	if !strings.Contains(rows, `"mine"`) || strings.Contains(rows, "another-") {
		t.Fatalf("the scoped agent did not read as journey-bot and svc_journey: %s", tail(rows, 400))
	}
	if schema := j.mcp.callTool(t, "gregale_get_data_schema", map[string]any{"app": j.app}); strings.Contains(schema, "journey_docs") {
		t.Fatalf("the scoped agent's schema shows a table outside its scope: %s", tail(schema, 400))
	}
	if raw := toolCallText(t, j.mcp, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_docs"}); !strings.Contains(raw, "data_api_mcp_agent_scope") {
		t.Fatalf("a table outside the scope was not refused: %s", tail(raw, 600))
	}
	activity := string(j.tg.ok(t, time.Minute, "data-api", "agents", "activity", j.app, "--agent", "journey-bot").stdout)
	if !strings.Contains(activity, "outside_scope") || !strings.Contains(activity, `"journey_docs"`) {
		t.Fatalf("activity lacks the refusal: %s", tail(activity, 600))
	}

	j.tg.ok(t, time.Minute, "data-api", "agents", "mode", j.app, "only-listed")
	key, _ := j.tg.scopedKeyWithID(t, j.root, "data-agent-unlisted", "agent", "data:read")
	unlisted := openMCP(t, strings.TrimRight(j.tg.api, "/")+"/mcp", key, "diagnose")
	if raw := toolCallText(t, unlisted, "gregale_query_data", map[string]any{"app": j.app, "relation": "journey_docs"}); !strings.Contains(raw, "data_api_mcp_agent_not_listed") {
		t.Fatalf("an unlisted agent was not refused: %s", tail(raw, 600))
	}
}

// toolCallText calls a tool that may fail and returns its whole result.
func toolCallText(t *testing.T, s *mcpSession, name string, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(s.call(t, "tools/call", map[string]any{"name": name, "arguments": args}))
	return string(raw)
}

// removeStorage deletes the bucket storage enable created: data-api delete
// refuses an app that owns one. It empties and deletes it with the owner's
// CLI login; the scoped-key lookup it used found no bucket on prod (run on
// rc.398, 2026-12-06), leaving the app undeletable.
func (j *dataAPIAgentsSearchJourney) removeStorage(t *testing.T, bucket string) {
	if j.tg.keep && t.Failed() {
		t.Logf("keeping bucket %s of %s for debugging (GREGALE_E2E_KEEP=1)", bucket, j.app)
		return
	}
	for _, args := range [][]string{{"bucket", "purge", j.app, bucket, "--yes"}, {"bucket", "delete", j.app, bucket, "--yes"}} {
		if res := j.tg.run(t, 2*time.Minute, args...); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup %s: %s", strings.Join(args[:2], " "), res.problem())
		}
	}
}

func (j *dataAPIAgentsSearchJourney) deleteAPI(t *testing.T) {
	j.cleanupIntegration(t)
	doc := object(t, j.tg.ok(t, 5*time.Minute, "data-api", "delete", j.app, "--yes").stdout)
	if str(doc, "deleted") != "true" {
		t.Fatalf("data-api delete: %s", compact(doc))
	}
	j.deleted = true
}

func (j *dataAPIAgentsSearchJourney) cleanupIntegration(t *testing.T) {
	if j.integration == "" {
		return
	}
	if res := j.tg.run(t, time.Minute, "ai", "integrations", "rm", j.integration, "--yes"); res.exit == 0 || strings.Contains(res.problem(), "not_found") {
		j.integration = ""
	}
}

func (j *dataAPIAgentsSearchJourney) cleanupAPI(t *testing.T) {
	if j.deleted || (j.tg.keep && t.Failed()) {
		return
	}
	if res := j.tg.run(t, 5*time.Minute, "data-api", "delete", j.app, "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete the Data API %s (%s); the next run's sweeper removes it", j.app, res.problem())
	}
}

func (j *dataAPIAgentsSearchJourney) cleanupDatabase(t *testing.T) {
	if j.tg.keep && t.Failed() {
		return
	}
	if res := j.tg.run(t, 5*time.Minute, "postgres", "delete", j.database, "--purge", "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete the database %s (%s)", j.database, res.problem())
	}
}
