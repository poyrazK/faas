package postgresprobe

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Invoked by test-native-postgres-restore-timeline.sh against the promoted
// restore. The verifier must reject data from the other point on the timeline.
func TestRecoveryHTTPRestoredRows(t *testing.T) {
	socket := os.Getenv("FAAS_RESTORE_REHEARSAL_PGSOCKET")
	if socket == "" {
		t.Skip("use scripts/test-native-postgres-restore-timeline.sh to prepare a restored cluster")
	}
	want := os.Getenv("FAAS_RESTORE_REHEARSAL_ROWS")
	other := os.Getenv("FAAS_RESTORE_REHEARSAL_OTHER_ROWS")
	if want == "" || other == "" || want == other {
		t.Fatal("recovery fixture needs distinct witnesses")
	}
	config, err := pgx.ParseConfig("host=/tmp user=rehearsal_reader dbname=postgres sslmode=disable")
	if err != nil {
		t.Fatal("could not construct recovery fixture connection settings")
	}
	config.Host = socket
	for _, tc := range []struct {
		name, rows, user, failure string
	}{
		{name: "selected_point", rows: want},
		{name: "different_point", rows: other, failure: "different rows"},
		{name: "sql_unavailable", rows: want, user: "absent_rehearsal_reader", failure: "HTTP 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := config.Copy()
			if tc.user != "" {
				connection.User = tc.user
			}
			err := VerifyRecoveryHTTP(t.Context(), socket, connection, tc.rows)
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("unexpected recovery HTTP result: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(filepath.Join(socket, "recovery.sock")); !os.IsNotExist(err) {
				t.Fatalf("recovery HTTP socket was not removed: %v", err)
			}
		})
	}
}
