package managedpostgres

// adr: 20261203140817

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func localLoginFixture(t *testing.T, class ServiceClass) (*LocalLoginService, *bindingProvider, *MemoryStore, Database, *time.Time) {
	t.Helper()
	provider := &bindingProvider{}
	provider.capabilities = testCapabilities()
	// Developer databases get a migration login too (devPostgresBindings).
	provider.capabilities.CredentialAccess = append(provider.capabilities.CredentialAccess, CredentialMigration)
	provider.provisionStatus = ProviderStatusReady
	provider.material = bindingTestMaterial()
	registry := testRegistry(t, provider, func(config *Config) { config.ProvisioningEnabled = true })
	store := NewMemoryStore()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	databases, err := NewService(registry, store, ServiceOptions{
		LeaseDuration: time.Minute, ProviderTimeout: time.Second, ProvisioningEnabled: func() bool { return true },
		Now: func() time.Time { return now }, NewID: func() string { return "database-dev" }, NewLeaseToken: func() string { return "lease" },
	})
	if err != nil {
		t.Fatal(err)
	}
	spec := testSpec()
	spec.Class = class
	database, err := databases.Create(context.Background(), CreateRequest{AccountID: "account-a", Name: "dev-app", Spec: spec})
	if err != nil || database.State != StateReady {
		t.Fatalf("create database: %+v %v", database, err)
	}
	ids := 0
	service, err := NewLocalLoginService(registry, store, store, LocalLoginServiceOptions{
		ProviderTimeout: time.Second, Now: func() time.Time { return now },
		NewID: func() string { ids++; return fmt.Sprintf("login-%d", ids) },
	})
	if err != nil {
		t.Fatal(err)
	}
	return service, provider, store, database, &now
}

func localLoginRequest(database Database, now time.Time) IssueLocalLoginRequest {
	return IssueLocalLoginRequest{AccountID: "account-a", DatabaseID: database.ID, AppID: "app-dev", WorkspaceID: "ws-1",
		ActorUserID: "user-a", ExpiresAt: now.Add(time.Hour), MaxLive: 2}
}

// A local login is a read_write and a migration login on the developer
// database, under identity keys derived from its id; revoking it drops both.
func TestLocalLoginIssueAndRevoke(t *testing.T) {
	service, provider, _, database, now := localLoginFixture(t, ClassDevelopment)
	issued, err := service.Issue(context.Background(), localLoginRequest(database, *now))
	if err != nil {
		t.Fatal(err)
	}
	if issued.Login.State != LocalLoginOpen || issued.ReadWrite.Password == "" || issued.Migration.Password == "" {
		t.Fatalf("issued = %+v", issued.Login)
	}
	if provider.issueCalls != 2 || provider.lastIssueRequest.Access != CredentialMigration ||
		provider.lastIssueRequest.IdentityKey != issued.Login.IdentityKey(CredentialMigration) {
		t.Fatalf("provider issue calls=%d last=%+v", provider.issueCalls, provider.lastIssueRequest)
	}
	revoked, err := service.Revoke(context.Background(), "account-a", issued.Login.ID)
	if err != nil || revoked.State != LocalLoginRevoked {
		t.Fatalf("revoke = %+v %v", revoked, err)
	}
	if provider.revokeCalls != 2 || provider.lastRevokeRequest.IdentityKey != issued.Login.IdentityKey(CredentialMigration) {
		t.Fatalf("provider revoke calls=%d last=%+v", provider.revokeCalls, provider.lastRevokeRequest)
	}
	if _, err := service.Revoke(context.Background(), "account-b", issued.Login.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another account revoked the login: %v", err)
	}
}

// Only a development-class database gets local logins, so this cannot hand
// out credentials for a real environment's database.
func TestLocalLoginRefusesNonDevelopmentDatabases(t *testing.T) {
	service, provider, _, database, now := localLoginFixture(t, ClassBurstable)
	if _, err := service.Issue(context.Background(), localLoginRequest(database, *now)); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("production database issue = %v, want ErrUnsupported", err)
	}
	if provider.issueCalls != 0 {
		t.Fatalf("provider called %d times", provider.issueCalls)
	}
}

// An app holds at most MaxLive live logins; a revoked or expired one frees
// its place.
func TestLocalLoginLimit(t *testing.T) {
	service, _, _, database, now := localLoginFixture(t, ClassDevelopment)
	request := localLoginRequest(database, *now)
	first, err := service.Issue(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Issue(context.Background(), request); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Issue(context.Background(), request); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("third issue = %v, want ErrQuotaExceeded", err)
	}
	if _, err := service.Revoke(context.Background(), "account-a", first.Login.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Issue(context.Background(), request); err != nil {
		t.Fatalf("issue after a revoke: %v", err)
	}
}

// The reaper drops expired logins, logins whose issue was abandoned and
// logins whose revocation failed, retrying the provider until it succeeds.
func TestLocalLoginReap(t *testing.T) {
	service, provider, store, database, now := localLoginFixture(t, ClassDevelopment)
	issued, err := service.Issue(context.Background(), localLoginRequest(database, *now))
	if err != nil {
		t.Fatal(err)
	}
	// An abandoned issue: the row stayed issuing.
	abandoned := LocalLogin{ID: "login-abandoned", AccountID: "account-a", DatabaseID: database.ID, AppID: "app-dev", WorkspaceID: "ws-1",
		State: LocalLoginIssuing, ExpiresAt: now.Add(time.Hour), RetryAt: *now, CreatedAt: *now}
	if _, ok, err := store.InsertLocalLogin(context.Background(), abandoned, 4); err != nil || !ok {
		t.Fatalf("insert abandoned: %v %v", ok, err)
	}
	if n, err := service.Reap(context.Background(), 10); err != nil || n != 0 {
		t.Fatalf("reap before expiry = %d %v", n, err)
	}
	*now = now.Add(2 * time.Hour)
	provider.revokeErr = errors.New("provider down")
	if n, err := service.Reap(context.Background(), 10); err != nil || n != 0 {
		t.Fatalf("reap with a failing provider = %d %v", n, err)
	}
	provider.revokeErr = nil
	if n, _ := service.Reap(context.Background(), 10); n != 0 {
		t.Fatalf("reap before the retry time revoked %d", n)
	}
	*now = now.Add(localLoginRetryDelay)
	if n, err := service.Reap(context.Background(), 10); err != nil || n != 2 {
		t.Fatalf("reap = %d %v, want 2", n, err)
	}
	for _, id := range []string{issued.Login.ID, abandoned.ID} {
		login, err := store.GetLocalLogin(context.Background(), "account-a", id)
		if err != nil || login.State != LocalLoginRevoked {
			t.Fatalf("%s = %+v %v", id, login, err)
		}
	}
}

// Destroying a developer session revokes its app's logins.
func TestLocalLoginRevokeForApp(t *testing.T) {
	service, _, store, database, now := localLoginFixture(t, ClassDevelopment)
	issued, err := service.Issue(context.Background(), localLoginRequest(database, *now))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RevokeForApp(context.Background(), "account-a", "app-dev"); err != nil {
		t.Fatal(err)
	}
	if n, err := service.Reap(context.Background(), 10); err != nil || n != 1 {
		t.Fatalf("reap = %d %v", n, err)
	}
	if login, _ := store.GetLocalLogin(context.Background(), "account-a", issued.Login.ID); login.State != LocalLoginRevoked {
		t.Fatalf("login = %+v", login)
	}
}

// A session revokes only its own logins: another app's login is not found
// and stays open.
func TestLocalLoginRevokeSessionLoginIsScopedToItsApp(t *testing.T) {
	service, provider, store, database, now := localLoginFixture(t, ClassDevelopment)
	issued, err := service.Issue(context.Background(), localLoginRequest(database, *now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.RevokeSessionLogin(context.Background(), "account-a", "app-other", issued.Login.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke from another app = %v, want ErrNotFound", err)
	}
	if login, _ := store.GetLocalLogin(context.Background(), "account-a", issued.Login.ID); login.State != LocalLoginOpen || provider.revokeCalls != 0 {
		t.Fatalf("login after a foreign revoke = %s, provider revokes %d", login.State, provider.revokeCalls)
	}
	if login, err := service.RevokeSessionLogin(context.Background(), "account-a", "app-dev", issued.Login.ID); err != nil || login.State != LocalLoginRevoked {
		t.Fatalf("revoke from its app = %+v %v", login, err)
	}
}

// Renewing the session moves its logins to the new lease end, never past
// the login's own maximum lifetime; the limit error carries the live count.
func TestLocalLoginExtendForAppAndLimitCount(t *testing.T) {
	service, _, store, database, now := localLoginFixture(t, ClassDevelopment)
	issued, err := service.Issue(context.Background(), localLoginRequest(database, *now))
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ExtendForApp(context.Background(), "account-a", "app-dev", now.Add(5*time.Hour), 3*time.Hour); err != nil {
		t.Fatal(err)
	}
	login, _ := store.GetLocalLogin(context.Background(), "account-a", issued.Login.ID)
	if want := now.Add(3 * time.Hour); !login.ExpiresAt.Equal(want) {
		t.Fatalf("expires = %s, want the 3h cap %s", login.ExpiresAt, want)
	}
	if err := service.ExtendForApp(context.Background(), "account-a", "app-dev", now.Add(2*time.Hour), 3*time.Hour); err != nil {
		t.Fatal(err)
	}
	if login, _ := store.GetLocalLogin(context.Background(), "account-a", issued.Login.ID); !login.ExpiresAt.Equal(now.Add(2 * time.Hour)) {
		t.Fatalf("expires = %s, want the renewed lease end", login.ExpiresAt)
	}
	if _, err := service.Issue(context.Background(), localLoginRequest(database, *now)); err != nil {
		t.Fatal(err)
	}
	_, err = service.Issue(context.Background(), localLoginRequest(database, *now))
	var limit LocalLoginLimitError
	if !errors.As(err, &limit) || !errors.Is(err, ErrQuotaExceeded) || limit.Live != 2 || limit.Max != 2 {
		t.Fatalf("third issue = %v (%+v), want the limit with 2 live", err, limit)
	}
}
