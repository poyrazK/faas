// adr: 20261216175400
package agents

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPostgresApprovalReasonFitsLongIdentifiers(t *testing.T) {
	app, database := strings.Repeat("a", 40), strings.Repeat("d", 63)
	args := postgresArgs{Table: strings.Repeat("t", 63), Column: strings.Repeat("c", 63), Type: "timestamp with time zone"}
	statement := args.addition()
	reason := postgresApprovalReason(app, database, statement)
	if len(reason) > api.MaxAgentReasonChars || !strings.Contains(reason, database) ||
		!strings.Contains(reason, statement) || !strings.Contains(reason, "exclusive lock") {
		t.Fatalf("incomplete approval reason (%d characters): %q", len(reason), reason)
	}
}
