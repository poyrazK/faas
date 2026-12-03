// adr: 20261128195037
package state_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// The version trigger and the retained-versions query carry the history
// limits of pkg/api/limits.go as SQL literals; keep them in step.
func TestSecretVersionSQLMatchesLimits(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{"../../migrations/20261130124709200_secret_version_history.sql", fmt.Sprintf("ORDER BY id DESC LIMIT %d)", api.SecretVersionsPerKey)},
		{"config_revision_queries.sql", fmt.Sprintf("interval '%d days'", api.SecretVersionRetentionDays)},
	} {
		body, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), tc.want) {
			t.Errorf("%s does not contain %q", tc.file, tc.want)
		}
	}
}
