package datamove

import (
	"fmt"
	"strings"
)

// AuthShimSQL gives the target Supabase's auth.uid(), auth.jwt(),
// auth.role() and auth.email(), read from the claims the Data API sets.
// auth.role() maps gregale_access: user → authenticated, anonymous → anon,
// server → service_role. A server request acting as a subject (sub) is that
// user, so authenticated; only the owner's own server keys (slots a and b)
// with no listed agent are service_role, never apid's MCP slot m or an
// agent. Any other access kind (cron, hooks) has no Supabase role and
// matches no role-scoped policy. A sub that is not a UUID
// gives a NULL auth.uid() instead of an error.
const AuthShimSQL = `CREATE SCHEMA IF NOT EXISTS auth;
GRANT USAGE ON SCHEMA auth TO PUBLIC;
CREATE OR REPLACE FUNCTION auth.jwt() RETURNS jsonb LANGUAGE sql STABLE AS
$$ SELECT coalesce(nullif(current_setting('request.jwt.claims', true), ''), '{}')::jsonb $$;
CREATE OR REPLACE FUNCTION auth.uid() RETURNS uuid LANGUAGE sql STABLE AS
$$ SELECT CASE WHEN auth.jwt() ->> 'sub' ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' THEN (auth.jwt() ->> 'sub')::uuid END $$;
CREATE OR REPLACE FUNCTION auth.role() RETURNS text LANGUAGE sql STABLE AS
$$ SELECT CASE auth.jwt() ->> 'gregale_access' WHEN 'user' THEN 'authenticated' WHEN 'anonymous' THEN 'anon' WHEN 'server' THEN CASE
    WHEN auth.jwt() ->> 'sub' IS NOT NULL THEN 'authenticated'
    WHEN auth.jwt() ->> 'gregale_server_key' IN ('a', 'b') AND auth.jwt() -> 'gregale_agent' IS NULL THEN 'service_role' END END $$;
CREATE OR REPLACE FUNCTION auth.email() RETURNS text LANGUAGE sql STABLE AS
$$ SELECT auth.jwt() ->> 'email' $$;
GRANT EXECUTE ON FUNCTION auth.jwt(), auth.uid(), auth.role(), auth.email() TO PUBLIC;
`

// supabaseRoles are the API roles a policy may name; on Gregale every
// request runs as one login, so the role becomes an auth.role() condition.
var supabaseRoles = map[string]bool{"anon": true, "authenticated": true, "service_role": true}

// TranslatePolicy rewrites a source policy for the target. Policies for
// PUBLIC keep their expressions; policies for anon, authenticated or
// service_role apply to every role with the matching auth.role() condition
// added. A policy naming any other role is reported and not applied.
func TranslatePolicy(p Policy, kind Kind) (string, *Problem) {
	var mapped []string
	public := false
	for _, role := range p.Roles {
		switch {
		case role == "public":
			public = true
		case supabaseRoles[role]:
			mapped = append(mapped, literal(role))
		default:
			return "", &Problem{Object: p.String(), Reason: fmt.Sprintf("applies to role %s, which does not exist on Gregale; every request runs as the Data API's login, so rewrite it with auth.role() or a claim", role)}
		}
	}
	condition := ""
	if !public && len(mapped) > 0 {
		if len(mapped) == 1 {
			condition = "auth.role() = " + mapped[0]
		} else {
			condition = "auth.role() IN (" + strings.Join(mapped, ", ") + ")"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE POLICY %s ON %s.%s", ident(p.Name), ident(p.Schema), ident(p.Table))
	if !p.Permissive {
		b.WriteString(" AS RESTRICTIVE")
	}
	fmt.Fprintf(&b, " FOR %s", p.Command)
	using, check := p.Using, p.Check
	if !p.Permissive {
		// A restrictive policy must stay out of the way of every request
		// it did not apply to: roles it did not name, and on Supabase
		// service_role, which bypasses row-level security altogether.
		var exempt []string
		if kind == Supabase {
			exempt = append(exempt, "auth.role() IS NOT DISTINCT FROM 'service_role'")
		}
		if condition != "" {
			exempt = append(exempt, "auth.role() IS NULL OR NOT ("+condition+")")
		}
		if len(exempt) > 0 {
			prefix := strings.Join(exempt, " OR ") + " OR "
			if using != nil {
				using = ptr(prefix + "(" + *using + ")")
			}
			if check != nil {
				check = ptr(prefix + "(" + *check + ")")
			}
		}
	} else if condition != "" {
		switch {
		case using != nil:
			using = ptr(condition + " AND (" + *using + ")")
		case p.Command != "INSERT" && check == nil:
			using = ptr(condition)
		}
		switch {
		case check != nil:
			check = ptr(condition + " AND (" + *check + ")")
		case p.Command == "INSERT":
			check = ptr(condition)
		}
	}
	if using != nil {
		fmt.Fprintf(&b, " USING (%s)", *using)
	}
	if check != nil {
		fmt.Fprintf(&b, " WITH CHECK (%s)", *check)
	}
	b.WriteString(";\n")
	return b.String(), nil
}

// ServiceRolePolicySQL gives service_role on Gregale what it has on
// Supabase, where it bypasses row-level security: full access to a table
// with RLS on, for server-key requests only.
func ServiceRolePolicySQL(t Table) string {
	return fmt.Sprintf("CREATE POLICY gregale_service_role ON %s USING (auth.role() = 'service_role') WITH CHECK (auth.role() = 'service_role');\n", t.Source())
}

// KeepExistingSQL records what the target's public and api schemas already
// hold before the move creates anything. MoveSchemaSQL leaves those objects
// in public alone (an app that shares the database keeps its own tables),
// and GrantDefaultsSQL does not re-grant what the owner revoked on tables
// already in api.
const KeepExistingSQL = `CREATE TEMP TABLE gregale_move_kept ON COMMIT DROP AS
  SELECT 'pg_class'::regclass AS classid, oid AS objid FROM pg_class WHERE relnamespace IN (to_regnamespace('public'), to_regnamespace('api'))
  UNION ALL SELECT 'pg_proc'::regclass, oid FROM pg_proc WHERE pronamespace = to_regnamespace('public')
  UNION ALL SELECT 'pg_type'::regclass, oid FROM pg_type WHERE typnamespace = to_regnamespace('public');
`

// MoveSchemaSQL moves every object the move created in public into api,
// where the Data API serves it. Tables take their indexes, constraints,
// policies, triggers and owned sequences along; references by OID (foreign
// keys, views, defaults) follow. Extension members stay where they are.
const MoveSchemaSQL = `CREATE SCHEMA IF NOT EXISTS api;
DO $gregale_move$
DECLARE
  item record;
  moved oid[] := '{}';
BEGIN
  FOR item IN
    SELECT c.oid, c.relkind, c.relname FROM pg_class c
    WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p', 'v', 'm', 'f', 'S')
      -- Extension members stay put; owned sequences move with their table.
      -- (A partitioned table depends on itself, a partition on its parent:
      -- both move.)
      AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid
        AND (d.deptype = 'e' OR (c.relkind = 'S' AND d.deptype IN ('a', 'i'))))
      AND NOT EXISTS (SELECT 1 FROM pg_temp.gregale_move_kept k WHERE k.classid = 'pg_class'::regclass AND k.objid = c.oid)
    ORDER BY c.relkind = 'S', c.oid
  LOOP
    EXECUTE format('ALTER %s public.%I SET SCHEMA api',
      CASE item.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW' WHEN 'f' THEN 'FOREIGN TABLE' WHEN 'S' THEN 'SEQUENCE' ELSE 'TABLE' END,
      item.relname);
  END LOOP;
  FOR item IN
    SELECT p.oid FROM pg_proc p
    WHERE p.pronamespace = 'public'::regnamespace
      AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_proc'::regclass AND d.objid = p.oid AND d.deptype = 'e')
      AND NOT EXISTS (SELECT 1 FROM pg_temp.gregale_move_kept k WHERE k.classid = 'pg_proc'::regclass AND k.objid = p.oid)
  LOOP
    EXECUTE format('ALTER ROUTINE %s SET SCHEMA api', item.oid::regprocedure);
    moved := moved || item.oid;
  END LOOP;
  FOR item IN
    SELECT t.oid FROM pg_type t
    WHERE t.typnamespace = 'public'::regnamespace AND t.typtype IN ('e', 'd', 'c', 'r')
      AND (t.typtype <> 'c' OR (SELECT relkind FROM pg_class WHERE oid = t.typrelid) = 'c')
      AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_type'::regclass AND d.objid = t.oid AND d.deptype IN ('e', 'i'))
      AND NOT EXISTS (SELECT 1 FROM pg_temp.gregale_move_kept k WHERE k.classid = 'pg_type'::regclass AND k.objid = t.oid)
  LOOP
    EXECUTE format('ALTER TYPE %s SET SCHEMA api', item.oid::regtype);
  END LOOP;
  -- Functions moved here that pinned search_path to public now look in
  -- api first.
  FOR item IN
    SELECT p.oid, cfg FROM pg_proc p CROSS JOIN LATERAL unnest(p.proconfig) cfg
    WHERE p.pronamespace = 'api'::regnamespace AND p.oid = ANY (moved) AND cfg ~* '^search_path=.*\mpublic\M'
  LOOP
    EXECUTE format('ALTER ROUTINE %s SET search_path = %s', item.oid::regprocedure,
      regexp_replace(substr(item.cfg, length('search_path=') + 1), '\mpublic\M', 'api, public', 'gi'));
  END LOOP;
END
$gregale_move$;
`

// GrantDefaultsSQL grants moved objects what the api schema's default
// privileges would have granted had they been created there: the Data API's
// login reads and writes tables and uses sequences. Default privileges
// apply at creation, and SET SCHEMA is not creation.
const GrantDefaultsSQL = `DO $gregale_grant$
DECLARE
  item record;
  rel record;
BEGIN
  FOR item IN
    SELECT d.defaclobjtype AS kind, a.privilege_type, a.grantee::regrole::text AS grantee
    FROM pg_default_acl d CROSS JOIN LATERAL aclexplode(d.defaclacl) a
    WHERE d.defaclnamespace = 'api'::regnamespace AND d.defaclrole = current_user::regrole
      AND d.defaclobjtype IN ('r', 'S') AND a.grantee <> 0 AND a.grantee <> d.defaclrole
  LOOP
    -- Only what this move put in api: a table that was already there keeps
    -- the privileges its owner left it with.
    FOR rel IN
      SELECT c.oid FROM pg_class c
      WHERE c.relnamespace = 'api'::regnamespace
        AND c.relkind = ANY (CASE item.kind WHEN 'r' THEN ARRAY['r', 'p', 'v', 'm', 'f']::"char"[] ELSE ARRAY['S']::"char"[] END)
        AND NOT EXISTS (SELECT 1 FROM pg_temp.gregale_move_kept k WHERE k.classid = 'pg_class'::regclass AND k.objid = c.oid)
    LOOP
      EXECUTE format('GRANT %s ON %s %s TO %s', item.privilege_type,
        CASE item.kind WHEN 'r' THEN 'TABLE' ELSE 'SEQUENCE' END, rel.oid::regclass, item.grantee);
    END LOOP;
  END LOOP;
END
$gregale_grant$;
`

func ptr(s string) *string { return &s }
