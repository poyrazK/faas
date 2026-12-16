package neon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

var _ managedpostgres.ConsoleLoginIssuer = (*Provider)(nil)

// IssueConsoleLogin turns on a database's console login (ADR-20261204214006
// §4) with a new password. The login is an ordinary credential role of the
// fixed console identity, so Ensure gives it, and verifies, exactly the
// privileges of a binding of the same access.
func (p *Provider) IssueConsoleLogin(ctx context.Context, request managedpostgres.ConsoleLoginRequest) (managedpostgres.CredentialMaterial, error) {
	credential, err := request.Credential()
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	if err := validateCredentialRequest(credential); err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	ref, branchID, err := p.credentialBranch(ctx, credential.ProviderResourceID)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	owner, err := p.ownerCredentials(ctx, ref.projectID, branchID)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	role := p.credentialRole(credential)
	password, err := p.roles.IssueConsole(ctx, owner, role)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, credentialSQLError(err)
	}
	// The endpoints come from Neon; the password is the one just set, which
	// PostgreSQL checks whatever Neon has recorded for the role.
	material, err := p.credentialMaterial(ctx, ref.projectID, branchID, role.name, credential.Access)
	if err != nil {
		return managedpostgres.CredentialMaterial{}, err
	}
	material.Password = password
	if material.Validate() != nil {
		return managedpostgres.CredentialMaterial{}, managedpostgres.ErrUnavailable
	}
	return material, nil
}

// DisableConsoleLogin turns a database's console login off and ends its
// sessions. A database or branch that no longer exists has no login.
func (p *Provider) DisableConsoleLogin(ctx context.Context, request managedpostgres.ConsoleLoginRequest) error {
	credential, err := request.Credential()
	if err != nil {
		return err
	}
	if err := validateCredentialRequest(credential); err != nil {
		return err
	}
	ref, branchID, err := p.credentialBranch(ctx, credential.ProviderResourceID)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	owner, err := p.ownerCredentials(ctx, ref.projectID, branchID)
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return credentialSQLError(p.roles.DisableConsole(ctx, owner, p.credentialRole(credential)))
}

// credentialBranch is the branch a credential of the resource lives on: the
// one it names, else the project's default branch.
func (p *Provider) credentialBranch(ctx context.Context, providerResourceID string) (resourceRef, string, error) {
	ref, err := parseResourceRef(providerResourceID)
	if err != nil {
		return resourceRef{}, "", err
	}
	if ref.branchID != "" {
		return ref, ref.branchID, nil
	}
	branchID, err := p.defaultBranch(ctx, ref.projectID)
	return ref, branchID, err
}

// IssueConsole turns a console login on with a new password and returns the
// password. A login that exists, turned off by the last task, is turned on
// with the new password before Ensure checks it, so a password an earlier
// task held never works again. A login Ensure creates gets the new password
// right after.
func (m *sqlCredentialRoles) IssueConsole(ctx context.Context, material managedpostgres.CredentialMaterial, role credentialRole) (string, error) {
	password, err := newRolePassword()
	if err != nil {
		return "", err
	}
	conn, err := m.connection(ctx, material)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(ctx) }()
	existed, err := enableConsoleRole(ctx, conn, role, password)
	if err != nil {
		return "", err
	}
	if err := m.Ensure(ctx, material, role); err != nil {
		return "", err
	}
	if !existed {
		if _, err := conn.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" PASSWORD '"+password+"'"); err != nil {
			return "", err
		}
	}
	return password, nil
}

// enableConsoleRole turns an existing console login on with password and
// reports whether it existed. A role of that name with another marker is not
// this database's console login.
func enableConsoleRole(ctx context.Context, conn *pgx.Conn, role credentialRole, password string) (bool, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, advisoryLockSQL, role.schemaOwner); err != nil {
		return false, err
	}
	info, err := credentialRoleInfo(ctx, tx, role.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.marker != role.marker {
		return false, managedpostgres.ErrConflict
	}
	if _, err := tx.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" LOGIN PASSWORD '"+password+"'"); err != nil {
		return false, err
	}
	return true, tx.Commit(ctx)
}

// DisableConsole turns a console login off and ends its sessions. Unlike
// Revoke it keeps the role, its grants and its comment, so the next task
// turns the same login on again.
func (m *sqlCredentialRoles) DisableConsole(ctx context.Context, material managedpostgres.CredentialMaterial, role credentialRole) error {
	conn, err := m.connection(ctx, material)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, advisoryLockSQL, role.schemaOwner); err != nil {
		return err
	}
	info, err := credentialRoleInfo(ctx, tx, role.name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.marker != role.marker {
		return managedpostgres.ErrConflict
	}
	if _, err := tx.Exec(ctx, "ALTER ROLE "+roleIdentifier(role.name)+" NOLOGIN"); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return terminateCredentialSessions(ctx, conn, role.name)
}

// newRolePassword is a password in the form createLoginStatements uses:
// hex only, so it can be quoted in DDL.
func newRolePassword() (string, error) {
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	return "Ga!" + hex.EncodeToString(entropy[:]), nil
}
