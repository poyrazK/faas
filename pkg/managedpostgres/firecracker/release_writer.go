package firecracker

import (
	"context"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// RetireReleaseWriter permanently disables an already issued, platform-owned
// runtime identity and removes its proxy verifier. It is an internal
// step, not a promotion. The caller must durably retain the exact generation
// and hold the replacement off until provider retirement and the runtime
// admission barrier have both completed. Never use it on a shared binding.
func (p *Provider) RetireReleaseWriter(ctx context.Context, req managedpostgres.CredentialRequest) (managedpostgres.SessionObservation, error) {
	if req.ProviderResourceID == "" || req.IdentityKey == "" || req.BindingID == "" ||
		req.Access != managedpostgres.CredentialReadWrite || len(req.CustomRoles.Names()) != 0 || req.CustomRoleDefault != "" {
		return managedpostgres.SessionObservation{}, managedpostgres.ErrInvalid
	}
	role := credentialRoleName(req.ProviderResourceID, req.IdentityKey, req.Access)
	batch, err := retireReleaseWriterSQL(p.cfg.Database, role, credentialScope(req.ProviderResourceID, p.cfg.Database))
	if err != nil {
		return managedpostgres.SessionObservation{}, err
	}
	// Require the exact live database and role; do not inherit the
	// deletion path's "database not found means nothing to drain" rule.
	if err := p.admin(ctx, req.ProviderResourceID, batch); err != nil {
		return managedpostgres.SessionObservation{}, err
	}
	if err := p.verifiers.Delete(ctx, req.ProviderResourceID, role); err != nil {
		return managedpostgres.SessionObservation{}, err
	}
	if err := p.terminateRoleSessions(ctx, req.ProviderResourceID, []string{role}); err != nil {
		return managedpostgres.SessionObservation{}, err
	}
	sessions, prepared, err := p.roleSessionsRemain(ctx, req.ProviderResourceID, []string{role})
	if err != nil {
		return managedpostgres.SessionObservation{}, err
	}
	var obs managedpostgres.SessionObservation
	if sessions {
		obs.Sessions = 1
	}
	if prepared {
		obs.PreparedTransactions = 1
	}
	return obs, nil
}

// CheckReleaseWriter simulates the exact retirement privilege checks in a
// bounded, rolled-back transaction. It neither removes the proxy verifier nor
// signals application sessions. Retirement repeats the checks before commit.
func (p *Provider) CheckReleaseWriter(ctx context.Context, req managedpostgres.CredentialRequest) error {
	if req.ProviderResourceID == "" || req.IdentityKey == "" || req.BindingID == "" ||
		req.Access != managedpostgres.CredentialReadWrite || len(req.CustomRoles.Names()) != 0 || req.CustomRoleDefault != "" {
		return managedpostgres.ErrInvalid
	}
	role := credentialRoleName(req.ProviderResourceID, req.IdentityKey, req.Access)
	batch, err := releaseWriterRetirementSQL(p.cfg.Database, role, credentialScope(req.ProviderResourceID, p.cfg.Database), true)
	if err != nil {
		return err
	}
	return p.admin(ctx, req.ProviderResourceID, batch)
}

func retireReleaseWriterSQL(database, role, scope string) (string, error) {
	return releaseWriterRetirementSQL(database, role, scope, false)
}

func releaseWriterRetirementSQL(database, role, scope string, preflight bool) (string, error) {
	if !identifierPattern.MatchString(database) || !rolePattern.MatchString(role) ||
		!strings.HasPrefix(role, "gregale_rt_") || !scopePattern.MatchString(scope) {
		return "", managedpostgres.ErrInvalid
	}
	limits, end, dryRun := "", "COMMIT", "false"
	if preflight {
		limits, end, dryRun = "SET LOCAL lock_timeout = '2s';\nSET LOCAL statement_timeout = '5s';\n", "ROLLBACK", "true"
	}
	return fmt.Sprintf(`\connect %[1]s
BEGIN;
%[5]sSET LOCAL synchronous_commit = 'remote_apply';
SELECT pg_advisory_xact_lock(hashtextextended('gregale-credentials', 0));
DO $gregale$ BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_roles r WHERE r.rolname = '%[2]s'
      AND (shobj_description(r.oid, 'pg_authid') = 'gregale:credential:v1:%[3]s:read_write'
           OR shobj_description(r.oid, 'pg_authid') ~ '^gregale:retired-release-writer:v1:%[3]s(:gregale_rt_[0-9a-f]{40})?$')
      AND (NOT %[6]s OR (r.rolcanlogin
           AND shobj_description(r.oid, 'pg_authid') = 'gregale:credential:v1:%[3]s:read_write'))
      AND NOT (r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
      AND NOT EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid OR m.roleid = r.oid)
  ) THEN
    RAISE EXCEPTION 'gregale: expected isolated runtime writer was not found' USING ERRCODE = 'P0001';
  END IF;
  ALTER ROLE %[2]s NOLOGIN PASSWORD NULL;
  REVOKE CONNECT ON DATABASE %[1]s FROM %[2]s;
  -- A delayed authentication that already passed the LOGIN/CONNECT check
  -- must still have no write authority when it reaches SQL execution.
  REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA public FROM %[2]s;
  REVOKE ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA public FROM %[2]s;
  REVOKE ALL PRIVILEGES ON ALL ROUTINES IN SCHEMA public FROM %[2]s;
  ALTER DEFAULT PRIVILEGES FOR ROLE %[4]s IN SCHEMA public REVOKE ALL ON TABLES FROM %[2]s;
  ALTER DEFAULT PRIVILEGES FOR ROLE %[4]s IN SCHEMA public REVOKE ALL ON SEQUENCES FROM %[2]s;
  ALTER DEFAULT PRIVILEGES FOR ROLE %[4]s IN SCHEMA public REVOKE ALL ON FUNCTIONS FROM %[2]s;
  IF has_database_privilege('%[2]s', '%[1]s', 'CONNECT')
     OR EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
      WHERE n.nspname NOT LIKE 'pg\_%%' AND n.nspname<>'information_schema'
      AND CASE WHEN c.relkind='S' THEN has_sequence_privilege('%[2]s',c.oid,'USAGE,UPDATE')
               WHEN c.relkind IN ('r','p','v','f','m') THEN
                has_table_privilege('%[2]s',c.oid,'INSERT,UPDATE,DELETE,TRUNCATE')
                OR has_any_column_privilege('%[2]s',c.oid,'INSERT,UPDATE')
               ELSE false END)
     OR EXISTS (SELECT 1 FROM pg_proc f JOIN pg_namespace n ON n.oid=f.pronamespace
      WHERE n.nspname NOT LIKE 'pg\_%%' AND n.nspname<>'information_schema'
        AND f.prosecdef AND has_function_privilege('%[2]s',f.oid,'EXECUTE')) THEN
    RAISE EXCEPTION 'gregale: runtime writer retains database access' USING ERRCODE = 'P0001';
  END IF;
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[2]s'
      AND shobj_description(oid, 'pg_authid') = 'gregale:credential:v1:%[3]s:read_write') THEN
    COMMENT ON ROLE %[2]s IS 'gregale:retired-release-writer:v1:%[3]s';
  END IF;
END $gregale$;
%[7]s;
`, database, role, scope, schemaOwner, limits, dryRun, end), nil
}
