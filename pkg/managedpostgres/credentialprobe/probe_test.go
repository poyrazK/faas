package credentialprobe

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

func TestConnectCredentialSQLDistinguishesRejectedLogin(t *testing.T) {
	cluster := pgtest.OpenTLSCluster(t)
	t.Setenv("PGSSLROOTCERT", cluster.CAPath)
	_, err := cluster.Admin.Exec(t.Context(), "CREATE ROLE review_probe LOGIN PASSWORD 'fixture-password'")
	if err != nil {
		t.Fatal(err)
	}
	dsn := cluster.URL("review_probe", "fixture-wrong-password")
	conn, err := ConnectCredentialSQL(t.Context(), dsn)
	if conn != nil {
		_ = conn.Close(t.Context())
	}
	if !errors.Is(err, pgerrors.ErrAuthenticationFailed) || !errors.Is(err, pgerrors.ErrUnavailable) {
		t.Fatalf("expected a sanitized authentication error: %v", err)
	}
	cluster.Stop()
	if _, err := ConnectCredentialSQL(t.Context(), dsn); !errors.Is(err, pgerrors.ErrUnavailable) {
		t.Fatalf("expected temporary unavailability for a stopped server: %v", err)
	}
}
