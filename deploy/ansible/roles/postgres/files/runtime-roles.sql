-- ADR-20261023104734: daemons log in as members of faas_runtime, a NOLOGIN
-- group that holds row DML on the faas schema and owns nothing, so a daemon
-- cannot alter, drop, truncate or re-grant an object. The schema owner `faas`
-- stays the migration role. Run as a superuser in database faas; every
-- statement is idempotent. The first and last lines print a fingerprint of the
-- converged state so the caller can report whether anything changed.
\set ON_ERROR_STOP on
\set QUIET on
\pset tuples_only on
\pset format unaligned

\set fingerprint 'SELECT md5(concat_ws(''|'', (SELECT string_agg(r.rolname || '':'' || r.rolcanlogin || r.rolinherit, '','' ORDER BY r.rolname) FROM pg_catalog.pg_roles r WHERE r.rolname LIKE ''faas\\_%''), (SELECT string_agg(m.member::regrole::text, '','' ORDER BY m.member::regrole::text) FROM pg_catalog.pg_auth_members m WHERE m.roleid = to_regrole(''faas_runtime'')), (SELECT string_agg(c.relname || ''='' || coalesce(c.relacl::text, ''''), '','' ORDER BY c.relname) FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ''public''), (SELECT string_agg(d.defaclobjtype::text || ''='' || d.defaclacl::text, '','' ORDER BY d.defaclobjtype::text) FROM pg_catalog.pg_default_acl d), (SELECT n.nspacl::text FROM pg_catalog.pg_namespace n WHERE n.nspname = ''public''), (SELECT db.datacl::text FROM pg_catalog.pg_database db WHERE db.datname = current_database())))'
:fingerprint;

-- Peer-authenticated per-daemon roles, one per daemon OS user (pg_ident
-- faas_map). They have no password, so they cannot log in over TCP. The
-- password-authenticated faas_compute role is created by Ansible when the
-- operator provides its secret; it joins the group here.
DO $$
DECLARE
	r text;
BEGIN
	IF to_regrole('faas_runtime') IS NULL THEN
		CREATE ROLE faas_runtime NOLOGIN;
	END IF;
	ALTER ROLE faas_runtime NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
	FOREACH r IN ARRAY ARRAY['faas_apid', 'faas_schedd', 'faas_meterd', 'faas_githubd',
		'faas_outboundd', 'faas_bridged', 'faas_mcp_bridge', 'faas_shared', 'faas_signd', 'faas_secretd'] LOOP
		IF to_regrole(r) IS NULL THEN
			EXECUTE format('CREATE ROLE %I LOGIN', r);
		END IF;
		EXECUTE format('ALTER ROLE %I LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', r);
		IF NOT pg_has_role(r, 'faas_runtime', 'MEMBER') THEN
			EXECUTE format('GRANT faas_runtime TO %I', r);
		END IF;
	END LOOP;
	-- Password-authenticated compute roles: faas_compute, and the per-daemon
	-- compute roles of step 3 (scripts/ci/compute_db_roles.py UNIT_ROLES),
	-- each present only once Ansible has created it from its secret.
	FOREACH r IN ARRAY ARRAY['faas_compute', 'faas_vmmd', 'faas_node_schedd', 'faas_imaged',
		'faas_builderd', 'faas_gatewayd_internal', 'faas_gatewayd_edge'] LOOP
		IF to_regrole(r) IS NOT NULL THEN
			EXECUTE format('ALTER ROLE %I LOGIN INHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS', r);
			IF NOT pg_has_role(r, 'faas_runtime', 'MEMBER') THEN
				EXECUTE format('GRANT faas_runtime TO %I', r);
			END IF;
		END IF;
	END LOOP;
END
$$;

GRANT CONNECT ON DATABASE faas TO faas_runtime;
GRANT USAGE ON SCHEMA public TO faas_runtime;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO faas_runtime;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA public TO faas_runtime;
-- The migration ledger is the owner's: a daemon that could write it could mark
-- a migration applied without running it. Daemons only read it (db.MigrateUp).
-- The audit log is append-only for daemons: no code path updates or deletes
-- its rows (it outlives accounts, SOC 2 P5.1), so a compromised daemon cannot
-- rewrite or erase the record of what it did. Both are absent until the
-- migrations that create them run.
DO $$
BEGIN
	IF to_regclass('public.goose_db_version') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.goose_db_version FROM faas_runtime;
	END IF;
	IF to_regclass('public.audit_log') IS NOT NULL THEN
		REVOKE UPDATE, DELETE ON public.audit_log FROM faas_runtime;
	END IF;
	-- ADR-20261026163015: anchors seal the audit log; like it, they are
	-- appended, never changed.
	IF to_regclass('public.audit_log_anchors') IS NOT NULL THEN
		REVOKE UPDATE, DELETE ON public.audit_log_anchors FROM faas_runtime;
	END IF;
	-- Issue #574: deployctl writes the release history as the owner; daemons
	-- only read it, so none can rewrite what was deployed.
	-- Cost-control activation history is written only by the schema-owner
	-- trigger; a runtime bootstrap must not restore direct mutation rights.
	IF to_regclass('public.billing_plan_activations') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.billing_plan_activations FROM faas_runtime;
	END IF;
	IF to_regclass('public.platform_release_activations') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.platform_release_activations FROM faas_runtime;
	END IF;
	-- ADR-20261107180000: the apps domains' certificates are edgednsd's.
	-- Every compute node logs in as a faas_runtime member (faas_compute), and
	-- a row it wrote would be served by every edge and trusted by the
	-- Certificate Transparency watch. Only faas_shared, the control plane's
	-- `faas` OS user that edgednsd runs as, inserts and prunes them.
	IF to_regclass('public.edge_tls_certificates') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.edge_tls_certificates FROM faas_runtime;
		GRANT INSERT, DELETE ON public.edge_tls_certificates TO faas_shared;
	END IF;
	-- Sandbox preview domains' certificates: edgednsd's too.
	IF to_regclass('public.sandbox_preview_certificates') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.sandbox_preview_certificates FROM faas_runtime;
		GRANT INSERT, UPDATE, DELETE ON public.sandbox_preview_certificates TO faas_shared;
	END IF;
	-- ADR-20261109170000: a row in artifact_signatures is the control plane's
	-- word that a node built that layer for that deployment, and signd signs
	-- each key once. Only faas_signd, the control plane's signd, inserts one;
	-- nobody updates or deletes a row.
	IF to_regclass('public.artifact_signatures') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE ON public.artifact_signatures FROM faas_runtime;
		GRANT SELECT, INSERT ON public.artifact_signatures TO faas_signd;
	END IF;
	-- ADR-20261110210000 §4: the owner-authority mode and its record are the
	-- owner's; a compute login could otherwise switch the check off or erase
	-- what it did. The apps trigger writes the record as its definer.
	IF to_regclass('public.app_owner_authority') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.app_owner_authority FROM faas_runtime;
	END IF;
	IF to_regclass('public.app_owner_writes') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.app_owner_writes FROM faas_runtime;
	END IF;
	-- ADR-20261110210000 §3: secretd's grants decide which peer node may open
	-- an app's secrets, and its audit names every open. A compute login that
	-- could write either would grant itself or erase what it opened. Only
	-- faas_secretd, the control plane's secretd, writes grants (after
	-- checking the grantor owns the app) and appends to the audit, which
	-- nobody updates or deletes.
	IF to_regclass('public.secret_grants') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.secret_grants FROM faas_runtime;
		GRANT SELECT, INSERT, UPDATE, DELETE ON public.secret_grants TO faas_secretd;
	END IF;
	IF to_regclass('public.secret_open_audit') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.secret_open_audit FROM faas_runtime;
		GRANT SELECT, INSERT ON public.secret_open_audit TO faas_secretd;
	END IF;
	-- ADR-20261117190000: storage_grant_audit names every tenant object
	-- grant secretd signed for a node; compute must not erase it.
	IF to_regclass('public.storage_grant_audit') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.storage_grant_audit FROM faas_runtime;
		GRANT SELECT, INSERT ON public.storage_grant_audit TO faas_secretd;
	END IF;
	-- ADR-20261128195037 §3: env exec opens, appended by secretd only.
	IF to_regclass('public.secret_developer_open_audit') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.secret_developer_open_audit FROM faas_runtime;
		GRANT SELECT, INSERT ON public.secret_developer_open_audit TO faas_secretd;
		GRANT USAGE ON SEQUENCE public.secret_developer_open_audit_id_seq TO faas_secretd;
	END IF;
	-- ADR-20261208174206 §4: sandbox credential seals, appended by secretd only.
	IF to_regclass('public.sandbox_credential_seal_audit') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.sandbox_credential_seal_audit FROM faas_runtime;
		GRANT SELECT, INSERT ON public.sandbox_credential_seal_audit TO faas_secretd;
		GRANT USAGE ON SEQUENCE public.sandbox_credential_seal_audit_id_seq TO faas_secretd;
	END IF;
	IF to_regclass('public.secret_verification_audit') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.secret_verification_audit FROM faas_runtime;
		GRANT SELECT, INSERT ON public.secret_verification_audit TO faas_secretd;
		GRANT USAGE ON SEQUENCE public.secret_verification_audit_id_seq TO faas_secretd;
	END IF;
	-- ADR-20261110210000 slice 3h: basic-auth verifiers decide which
	-- password every node's edge accepts for an app. Only apid, which has the
	-- plaintext when the customer sets it, writes them.
	IF to_regclass('public.app_basic_auth_verifiers') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.app_basic_auth_verifiers FROM faas_runtime;
		GRANT SELECT, INSERT, DELETE ON public.app_basic_auth_verifiers TO faas_apid;
	END IF;
	-- ADR-20261110210000 slice 1c: which node a login belongs to decides
	-- which compute rows it may write. A login that could write the map
	-- could claim another node's rows; only the schema owner writes it.
	IF to_regclass('public.compute_node_db_logins') IS NOT NULL THEN
		REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON public.compute_node_db_logins FROM faas_runtime;
	END IF;
	-- ADR-20261112160000: neond holds the Neon keys and only needs to know
	-- which Neon projects and branches live databases run on. Its login is
	-- not a faas_runtime member: it reads managed_postgres_databases and
	-- nothing else.
	IF to_regrole('faas_neond') IS NULL THEN
		CREATE ROLE faas_neond LOGIN;
	END IF;
	ALTER ROLE faas_neond LOGIN NOINHERIT NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
	IF pg_has_role('faas_neond', 'faas_runtime', 'MEMBER') THEN
		REVOKE faas_runtime FROM faas_neond;
	END IF;
	GRANT USAGE ON SCHEMA public TO faas_neond;
	IF to_regclass('public.managed_postgres_databases') IS NOT NULL THEN
		GRANT SELECT ON public.managed_postgres_databases TO faas_neond;
	END IF;
	-- Project keys are neond's alone: no faas_runtime member reads them.
	IF to_regclass('public.neon_project_keys') IS NOT NULL THEN
		REVOKE ALL ON public.neon_project_keys FROM faas_runtime;
		GRANT SELECT, INSERT, UPDATE ON public.neon_project_keys TO faas_neond;
	END IF;
END
$$;

-- ADR-20261110210000 slice 1c-2: faas_node_logins (NOLOGIN) groups the
-- per-node compute logins node_join creates (compute-node-db-logins.sql).
-- pg_hba admits its members only by a fleet-CA client certificate whose CN is
-- the login; compute_node_db_logins maps each to its node. The group itself
-- holds no privilege: a login's row DML comes from faas_runtime.
DO $$
BEGIN
	IF to_regrole('faas_node_logins') IS NULL THEN
		CREATE ROLE faas_node_logins NOLOGIN;
	END IF;
	ALTER ROLE faas_node_logins NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
END
$$;

-- ADR-20261110210000 §4: faas_owner_authority (NOLOGIN) names the logins
-- that may set an app's owner node once app_owner_authority.mode is enforce:
-- the control plane's schedd (peer-authenticated, so it cannot log in from a
-- compute node) and the schema owner. No compute role is ever a member.
DO $$
DECLARE
	r text;
BEGIN
	IF to_regrole('faas_owner_authority') IS NULL THEN
		CREATE ROLE faas_owner_authority NOLOGIN;
	END IF;
	ALTER ROLE faas_owner_authority NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
	FOREACH r IN ARRAY ARRAY['faas_schedd', 'faas'] LOOP
		IF to_regrole(r) IS NOT NULL AND NOT pg_has_role(r, 'faas_owner_authority', 'MEMBER') THEN
			EXECUTE format('GRANT faas_owner_authority TO %I', r);
		END IF;
	END LOOP;
	-- A compute login that became a member by mistake is removed, per-node
	-- logins (faas_node_logins, slice 1c-2) included.
	FOREACH r IN ARRAY ARRAY['faas_compute', 'faas_vmmd', 'faas_node_schedd', 'faas_imaged',
		'faas_builderd', 'faas_gatewayd_internal', 'faas_gatewayd_edge', 'faas_runtime']
		|| ARRAY(SELECT m.member::regrole::text FROM pg_catalog.pg_auth_members m
		          WHERE m.roleid = to_regrole('faas_node_logins')) LOOP
		IF to_regrole(r) IS NOT NULL AND EXISTS (
			SELECT 1 FROM pg_catalog.pg_auth_members
			 WHERE roleid = to_regrole('faas_owner_authority') AND member = to_regrole(r)) THEN
			EXECUTE format('REVOKE faas_owner_authority FROM %I', r);
		END IF;
	END LOOP;
END
$$;
-- meterd keeps request_telemetry and log_events partitioned through two
-- owner-run functions (migration 20261118162630014); EXECUTE is revoked from
-- PUBLIC, so only meterd's login may call them. Absent before that migration.
DO $$
BEGIN
	IF to_regrole('faas_meterd') IS NOT NULL AND to_regprocedure('public.monthly_partitions_ensure(regclass)') IS NOT NULL THEN
		GRANT EXECUTE ON FUNCTION public.monthly_partitions_ensure(regclass) TO faas_meterd;
		GRANT EXECUTE ON FUNCTION public.monthly_partitions_drop_expired(regclass) TO faas_meterd;
	END IF;
END
$$;
-- Objects the next migrations create carry the same grants. Only objects the
-- owner creates are covered, which is every object: migrations run as faas.
ALTER DEFAULT PRIVILEGES FOR ROLE faas IN SCHEMA public
	GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO faas_runtime;
ALTER DEFAULT PRIVILEGES FOR ROLE faas IN SCHEMA public
	GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO faas_runtime;

:fingerprint;
