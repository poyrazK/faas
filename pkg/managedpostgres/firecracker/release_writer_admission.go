package firecracker

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// The reserved namespace ensures that ordinary binding issuance cannot open a
// release writer without the successor gate.
const releaseWriterIdentityPrefix = "release-writer/"

// AdmitReleaseWriter is the native provider-side half of a handoff. The
// release coordinator must first fence application/pooler admission for the
// predecessor, pin the database incarnation and exact release identities, and
// retire the predecessor. This method is not an admission barrier for clients
// already authenticating against a different database incarnation.
func (p *Provider) AdmitReleaseWriter(ctx context.Context, previous, successor managedpostgres.CredentialRequest) (managedpostgres.CredentialMaterial, error) {
	if previous.ProviderResourceID == "" || previous.ProviderResourceID != successor.ProviderResourceID ||
		previous.BindingID == "" || previous.BindingID != successor.BindingID ||
		previous.IdentityKey == "" || previous.IdentityKey == successor.IdentityKey ||
		previous.Access != managedpostgres.CredentialReadWrite || successor.Access != managedpostgres.CredentialReadWrite ||
		len(previous.CustomRoles.Names()) != 0 || previous.CustomRoleDefault != "" ||
		len(successor.CustomRoles.Names()) != 0 || successor.CustomRoleDefault != "" ||
		!releaseWriterIdentity(successor.IdentityKey) {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrInvalid
	}

	resource := previous.ProviderResourceID
	source := credentialRoleName(resource, previous.IdentityKey, previous.Access)
	target := credentialRoleName(resource, successor.IdentityKey, successor.Access)
	guard, err := releaseWriterAdmissionSQL(p.cfg.Database, source, target, credentialScope(resource, p.cfg.Database))
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	return p.issueCredentials(ctx, successor, guard)
}

func releaseWriterIdentity(key string) bool {
	raw, prefixed := strings.CutPrefix(key, releaseWriterIdentityPrefix)
	if !prefixed {
		return false
	}
	id, err := uuid.Parse(raw)
	return err == nil && id != uuid.Nil && raw == id.String()
}

// Runs after credentialSQL's transaction lock in the same database and before
// enabling the successor. The source marker doubles as the durable successor
// claim. A failed SQL transaction persists neither the claim nor the login.
// Repeating the same pair may recover a lost verifier publication, but cannot
// revive a successor that has itself since retired.
func releaseWriterAdmissionSQL(database, source, target, scope string) (string, error) {
	if !identifierPattern.MatchString(database) || !rolePattern.MatchString(source) ||
		!rolePattern.MatchString(target) || !strings.HasPrefix(source, "gregale_rt_") ||
		!strings.HasPrefix(target, "gregale_rt_") || source == target || !scopePattern.MatchString(scope) {
		return "", managedpostgres.ErrInvalid
	}
	return fmt.Sprintf(`DO $gregale$ BEGIN
  IF NOT EXISTS (
    SELECT 1 FROM pg_roles r WHERE r.rolname = '%[2]s'
      AND NOT (r.rolcanlogin OR r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls)
      AND shobj_description(r.oid, 'pg_authid') IN (
        'gregale:retired-release-writer:v1:%[4]s',
        'gregale:retired-release-writer:v1:%[4]s:%[3]s')
      AND NOT has_database_privilege(r.oid, '%[1]s', 'CONNECT')
      AND NOT EXISTS (SELECT 1 FROM pg_auth_members m WHERE m.member = r.oid OR m.roleid = r.oid)
  ) OR EXISTS (SELECT 1 FROM pg_stat_activity WHERE usename = '%[2]s')
    OR EXISTS (SELECT 1 FROM pg_prepared_xacts WHERE owner = '%[2]s') THEN
    RAISE EXCEPTION 'gregale: predecessor retirement is incomplete or claimed by another successor' USING ERRCODE = 'P0001';
  END IF;
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[3]s')
     AND NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[2]s'
       AND shobj_description(oid, 'pg_authid') = 'gregale:retired-release-writer:v1:%[4]s:%[3]s') THEN
    RAISE EXCEPTION 'gregale: successor identity already exists without this claim' USING ERRCODE = 'P0001';
  END IF;
  COMMENT ON ROLE %[2]s IS 'gregale:retired-release-writer:v1:%[4]s:%[3]s';
END $gregale$;
`, database, source, target, scope), nil
}
