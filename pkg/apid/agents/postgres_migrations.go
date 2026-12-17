// adr: 20261216175400
package agents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type postgresPlan struct {
	binding                                PostgresBinding
	deployment, review, statement, summary string
	script                                 []byte
}

// The mutation has no SQL argument. Both identifiers have already passed
// the lowercase identifier grammar. Qualify types to avoid search_path.
func (args postgresArgs) addition() (string, []byte) {
	types := map[string]string{"text": "text", "integer": "int4", "bigint": "int8", "boolean": "bool", "uuid": "uuid", "date": "date", "timestamp with time zone": "timestamptz"}
	statement := fmt.Sprintf(`ALTER TABLE ONLY public."%s" ADD COLUMN "%s" pg_catalog.%s;`, args.Table, args.Column, types[args.Type])
	return statement, []byte("BEGIN; SET LOCAL lock_timeout = '1s'; SET LOCAL statement_timeout = '5s'; " + statement + " COMMIT;")
}

func postgresSchemaFingerprint(rows []schemaRow) string {
	hash := sha256.New()
	for _, row := range rows {
		for _, field := range []string{row.Relation, row.Kind, row.Name, row.Definition} {
			fmt.Fprintf(hash, "%d:%s", len(field), field)
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// The reviewed catalog is checked under the DDL lock, in the same transaction
// as the ALTER. The byte ordering and length encoding match schemaRows and
// postgresSchemaFingerprint without relying on the database collation.
func guardedPostgresAddition(table, statement string, rows []schemaRow) []byte {
	return []byte(fmt.Sprintf(`BEGIN;
SET LOCAL lock_timeout = '1s';
SET LOCAL statement_timeout = '5s';
SET LOCAL search_path = pg_catalog;
LOCK TABLE ONLY public."%s" IN ACCESS EXCLUSIVE MODE;
DO $gregale_schema$
DECLARE fingerprint text;
BEGIN
	SELECT encode(sha256(convert_to(coalesce(string_agg(
		octet_length(convert_to(relation, 'UTF8'))::text || ':' || relation ||
		octet_length(convert_to(kind, 'UTF8'))::text || ':' || kind ||
		octet_length(convert_to(name, 'UTF8'))::text || ':' || name ||
		octet_length(convert_to(definition, 'UTF8'))::text || ':' || definition,
		'' ORDER BY convert_to(relation, 'UTF8'), convert_to(kind, 'UTF8'),
			convert_to(name, 'UTF8'), convert_to(definition, 'UTF8')), ''), 'UTF8')), 'hex')
	INTO fingerprint
	FROM (%s) AS catalog;
	IF fingerprint IS DISTINCT FROM '%s' THEN
		RAISE EXCEPTION 'Reviewed PostgreSQL schema changed' USING ERRCODE = '55000';
	END IF;
END
$gregale_schema$;
%s
COMMIT;`, table, api.ManagedPostgresSchemaSQL, postgresSchemaFingerprint(rows), statement))
}

func (a *PostgresAccess) plan(ctx context.Context, app state.App, args postgresArgs) (postgresPlan, error) {
	b, err := a.binding(ctx, app, args.Database, true)
	if err != nil {
		return postgresPlan{}, err
	}
	rows, truncated, err := a.schemaRows(ctx, b.ID)
	if err != nil || truncated {
		return postgresPlan{}, state.ErrNotFound
	}
	table := false
	for _, row := range rows {
		if row.Relation != args.Table {
			continue
		}
		if row.Kind == "relation" && row.Definition == "r" {
			table = true
		}
		if row.Kind == "column" && row.Name == args.Column {
			return postgresPlan{}, state.ErrConflict
		}
	}
	if !table {
		return postgresPlan{}, state.ErrNotFound
	}
	statement, reviewedScript := args.addition()
	script := guardedPostgresAddition(args.Table, statement, rows)
	deployment, err := a.Prepare(ctx, app, b, script)
	if err != nil || deployment == "" {
		return postgresPlan{}, state.ErrNotFound
	}
	summary := fmt.Sprintf("%s / %s: %s Nullable. Requires an exclusive table lock.", app.Slug, b.Name, statement)
	if len(summary) > api.MaxAgentReasonChars {
		return postgresPlan{}, state.ErrInvalidArgument
	}
	// Preserve existing review IDs for the same statement and catalog. The
	// task admission pins the bytes of the guarded script independently.
	raw, _ := json.Marshal([]any{"hosted-postgres-column-v1", app.ID, app.Slug, b, deployment, rows, reviewedScript})
	digest := sha256.Sum256(raw)
	return postgresPlan{b, deployment, hex.EncodeToString(digest[:]), statement, summary, script}, nil
}

func (h *Handler) postgresMigration(ctx context.Context, g CallbackToken, inv rapInvocation, c *CallbackCaller, app state.App, args postgresArgs) (any, error) {
	a := c.Postgres
	if a.Prepare == nil || a.Run == nil || a.Schema == nil || app.ProjectID != "" ||
		!c.Observe(ctx, app, pgTaskRoute) || !c.Observe(ctx, app, pgAttachRoute) {
		return nil, state.ErrNotFound
	}
	org, err := c.personalProduction(ctx, app, g)
	if err != nil {
		return nil, err
	}
	if inv.Operation == pgPlan {
		p, err := a.plan(ctx, app, args)
		if err != nil {
			return nil, err
		}
		return map[string]any{"status": "planned", "review_id": p.review, "requires_approval": true, "app": app.Slug,
			"database_id": p.binding.ID, "database": p.binding.Name, "deployment_id": p.deployment, "statement": p.statement,
			"nullable": true, "lock": "ACCESS EXCLUSIVE", "lock_timeout_ms": 1000, "statement_timeout_ms": 5000}, nil
	}
	want := c.Production.approval(g, org, inv.ID, "hosted-postgres-approval-v1")
	resume := args.Approval != ""
	if resume {
		if args.Approval == want.ID {
			return nil, state.ErrInvalidArgument
		}
		want.ID = args.Approval
	}
	want.Method, want.Path = http.MethodPost, "/v1/apps/"+app.Slug+"/tasks"
	args.App, args.Approval = app.Slug, ""
	raw, _ := json.Marshal([]any{"hosted-postgres-write-v1", want.ID, want.KeyID, want.AccountID, org, app.ID, args,
		g.EndpointID, g.ThreadID, g.IssuedAt.UTC().Format(time.RFC3339Nano), g.ExpiresAt.UTC().Format(time.RFC3339Nano)})
	digest := sha256.Sum256(raw)
	want.BodySHA256 = digest[:]
	return h.submitPostgres(ctx, g, c, app, args, want, resume)
}

func (h *Handler) submitPostgres(ctx context.Context, g CallbackToken, c *CallbackCaller, app state.App, args postgresArgs, want state.AgentApproval, resume bool) (any, error) {
	var plan postgresPlan
	check := func() *api.Problem {
		next, err := c.Postgres.plan(ctx, app, args)
		if err != nil || next.review != args.Review {
			return api.NewProblem(409, "review_changed", "Review required", "Check the binding, deployment and schema before replanning.")
		}
		plan = next
		return nil
	}
	if !resume {
		return c.Production.propose(ctx, want, func(request *state.AgentApproval) *api.Problem {
			if p := check(); p != nil {
				return p
			}
			request.Reason = plan.summary
			return nil
		})
	}
	// After consumption even a lost reply cannot authorize a second task.
	progress := func() (any, error) {
		return map[string]string{"status": "unknown", "approval_id": want.ID, "hint": "Inspect the public schema and task history before proposing another change."}, nil
	}
	return h.resumeProduction(ctx, g, c, app, want, productionWrite{
		route: pgTaskRoute, check: check, progress: progress,
		execute: func() (any, error) {
			// Admission can queue behind other work. Recheck after the VM has
			// attached, before sending even one byte of the reviewed script.
			current := func() bool {
				if check() != nil || !h.now().Before(g.ExpiresAt) || !c.Observe(ctx, app, pgBindingsRoute) ||
					!c.Observe(ctx, app, pgTaskRoute) || !c.Observe(ctx, app, pgAttachRoute) {
					return false
				}
				live, err := h.threadExists(ctx, g)
				return err == nil && live
			}
			status, task := c.Postgres.Run(ctx, app, plan.binding, plan.deployment, plan.script, current)
			return map[string]string{"status": status, "task_id": task, "approval_id": want.ID}, nil
		},
	})
}
