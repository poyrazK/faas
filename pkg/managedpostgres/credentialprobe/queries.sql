-- name: ProbeManagedPostgresCredential :one
-- r is the login and e the role it works as. A login marked
-- gregale:credential:v1:<scope>:<access> may hold SET-only memberships of its
-- database's custom roles (marked gregale:custom-role:v1:<scope>), and a
-- runtime or read-only login may start as one of them (ADR-20261116213000).
-- Privileges are then checked on the login itself, as Ensure grants them; s
-- is the role whose privileges are checked. A migration login works as the
-- schema owner, which holds CREATE and TEMPORARY; the login itself never may. Capture tables belong to their
-- owner and relay only (commit.CaptureTables).
SELECT session_user::text AS login, current_user::text AS effective_user,
 x.effective_custom AS effective_custom_role,
 current_database()::text AS database_name, current_setting('server_version_num')::integer AS version_num,
 current_setting('transaction_read_only')::boolean AS read_only,
 current_setting('row_security')='on' AS row_security,
 has_schema_privilege(s.oid,'public','USAGE') AS schema_usage,
 (has_schema_privilege(s.oid,'public','CREATE') OR (x.effective_custom AND has_schema_privilege(e.oid,'public','CREATE'))) AS schema_create,
 (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls OR r.rolinherit
 OR e.rolsuper OR e.rolcreatedb OR e.rolcreaterole OR e.rolreplication
 OR (NOT x.effective_custom AND (e.rolbypassrls OR e.rolinherit))) AS unsafe_role,
 ((sqlc.arg(access)::text<>'migration' AND (has_database_privilege(s.oid,current_database(),'CREATE')
 OR has_database_privilege(s.oid,current_database(),'TEMPORARY')
 OR has_database_privilege(e.oid,current_database(),'CREATE')
 OR has_database_privilege(e.oid,current_database(),'TEMPORARY')))
 OR has_database_privilege(r.oid,current_database(),'TEMPORARY')
 OR EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members am WHERE am.member=r.oid
 AND NOT (sqlc.arg(access)::text='migration' AND am.roleid=e.oid)
 AND NOT (m.custom_marker IS NOT NULL AND NOT am.admin_option
 AND NOT COALESCE((to_jsonb(am)->>'inherit_option')::boolean, false)
 AND COALESCE(shobj_description(am.roleid,'pg_authid'),'')=m.custom_marker))
 OR EXISTS (SELECT 1 FROM pg_catalog.pg_auth_members am WHERE am.member=e.oid AND e.oid<>r.oid
 AND NOT (m.custom_marker IS NOT NULL AND NOT am.admin_option
 AND COALESCE(shobj_description(am.roleid,'pg_authid'),'')=m.custom_marker))) AS elevated_runtime,
 NOT EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND NOT (c.relname = ANY(sqlc.arg(capture_tables)::text[])) AND ((c.relkind IN ('r','p','v','m','f') AND NOT
 (has_table_privilege(s.oid,c.oid,'SELECT') AND
 ((sqlc.arg(access)::text='read_only' AND NOT (has_table_privilege(s.oid,c.oid,'INSERT')
 OR has_table_privilege(s.oid,c.oid,'UPDATE') OR has_table_privilege(s.oid,c.oid,'DELETE')))
 OR (sqlc.arg(access)::text<>'read_only' AND has_table_privilege(s.oid,c.oid,'INSERT')
 AND has_table_privilege(s.oid,c.oid,'UPDATE') AND has_table_privilege(s.oid,c.oid,'DELETE')))
 AND (sqlc.arg(access)::text='migration' OR
 (c.relowner<>s.oid AND NOT has_table_privilege(s.oid,c.oid,'TRUNCATE')))))
 OR (c.relkind='S' AND NOT (has_sequence_privilege(s.oid,c.oid,'SELECT') AND
 ((sqlc.arg(access)::text='read_only' AND NOT (has_sequence_privilege(s.oid,c.oid,'USAGE')
 OR has_sequence_privilege(s.oid,c.oid,'UPDATE'))) OR (sqlc.arg(access)::text<>'read_only'
 AND has_sequence_privilege(s.oid,c.oid,'USAGE')))))))
 AND (sqlc.arg(access)::text='migration' OR NOT EXISTS (SELECT 1 FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname='public' AND c.relname = ANY(sqlc.arg(capture_tables)::text[]) AND c.relowner<>s.oid
 AND (has_table_privilege(s.oid,c.oid,'SELECT,INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
 OR has_any_column_privilege(s.oid,c.oid,'SELECT,INSERT,UPDATE,REFERENCES'))))
 AND (sqlc.arg(access)::text<>'read_only' OR NOT (
 EXISTS (SELECT 1 FROM pg_catalog.pg_namespace n WHERE n.nspname !~ '^pg_' AND n.nspname<>'information_schema'
 AND has_schema_privilege(s.oid,n.oid,'CREATE'))
 OR EXISTS (SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname !~ '^pg_' AND n.nspname<>'information_schema' AND
 ((c.relkind IN ('r','p','v','m','f') AND (has_table_privilege(s.oid,c.oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER')
 OR has_any_column_privilege(s.oid,c.oid,'INSERT,UPDATE,REFERENCES')))
 OR (c.relkind='S' AND has_sequence_privilege(s.oid,c.oid,'USAGE,UPDATE'))))
 OR EXISTS (SELECT 1 FROM pg_catalog.pg_proc p JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
 WHERE n.nspname !~ '^pg_' AND n.nspname<>'information_schema' AND p.prosecdef AND has_function_privilege(s.oid,p.oid,'EXECUTE'))
 OR EXISTS (SELECT 1 FROM pg_catalog.pg_default_acl d, LATERAL aclexplode(d.defaclacl) a
 WHERE a.grantee IN (0,s.oid) AND
 ((d.defaclobjtype='r' AND a.privilege_type IN ('INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER'))
 OR (d.defaclobjtype='S' AND a.privilege_type IN ('USAGE','UPDATE')))))) AS data_access
FROM pg_catalog.pg_roles r JOIN pg_catalog.pg_roles e ON e.rolname=current_user
CROSS JOIN LATERAL (SELECT 'gregale:custom-role:v1:' || substring(COALESCE(shobj_description(r.oid,'pg_authid'),'')
 FROM '^gregale:credential:v1:([0-9a-f]{40}):') AS custom_marker) m
CROSS JOIN LATERAL (SELECT (e.oid<>r.oid AND sqlc.arg(access)::text<>'migration' AND m.custom_marker IS NOT NULL
 AND COALESCE(shobj_description(e.oid,'pg_authid'),'')=m.custom_marker) AS effective_custom) x
CROSS JOIN LATERAL (SELECT CASE WHEN x.effective_custom THEN r.oid ELSE e.oid END AS oid) s
WHERE r.rolname=session_user;
