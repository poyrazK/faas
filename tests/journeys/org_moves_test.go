package journeys

import (
	"strings"
	"testing"
	"time"
)

// Moving a project or a standalone app into another organization
// (ADR-20261129140000) needs a recent browser sign-in by an owner or admin of
// both organizations. The CLI hands off to the confirm page, which runs the
// move as a dry run, lists what moves and moves on confirmation; it never
// sends the move with its key.
func TestOrgMoveBrowserHandoff(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"project", []string{"project", "move", "shop", "--to-org", "acme"}, "/dashboard/orgs/acme/move?kind=project&name=shop"},
		{"app", []string{"app", "move", "api", "--to-org", "acme", "--from-org", "labs"}, "/dashboard/orgs/acme/move?from=labs&kind=app&name=api"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := object(t, tg.ok(t, time.Minute, tc.args...).stdout)
			if field(result, "requires_browser") != true || !strings.HasSuffix(str(result, "url"), tc.want) {
				t.Fatalf("move browser handoff = %s", compact(result))
			}
		})
	}
}
