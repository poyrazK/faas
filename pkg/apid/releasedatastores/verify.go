// Package releasedatastores decides whether an atomic project release may
// include a Compose project's datastores (ADR-20261019120004 amendment 2).
//
// An atomic release changes only images and source. Datastores are not
// release members, so a release may carry them only when it leaves them
// exactly as they are: the Compose file declares the same datastore services
// the project's last deploy recorded, and every datastore Gregale provides is
// already bound to the services that use it. Datastores Gregale does not
// provide (mysql, mongo, a postgres the plan cannot hold) change nothing at
// deploy and stay listed with their usual warning.
package releasedatastores

import (
	"fmt"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/reposcan"
)

// Remedy is the way out of every refusal: a normal deploy provisions, binds
// or records what changed, and the next release can be atomic.
const Remedy = "deploy once without --atomic to apply the datastore change, then release atomically"

// Record is what the project's last non-atomic deploy declared.
type Record struct {
	Names []string
	// Known is false for a project last deployed before deploys recorded
	// their datastores.
	Known bool
}

// Verify returns nil when an atomic release leaves the project's datastores
// unchanged. pending names the datastores the deploy would still provide or
// bind.
func Verify(declared []reposcan.Managed, record Record, pending []string) error {
	names := Names(declared)
	if !record.Known {
		if len(names) == 0 {
			return nil
		}
		return fmt.Errorf("this project's datastores were last deployed before Gregale recorded them; %s", Remedy)
	}
	recorded := Names(nil, record.Names...)
	if added := missing(names, recorded); len(added) > 0 {
		return fmt.Errorf("datastore %s is new in the Compose file; %s", strings.Join(added, ", "), Remedy)
	}
	if removed := missing(recorded, names); len(removed) > 0 {
		return fmt.Errorf("datastore %s was removed from the Compose file; %s", strings.Join(removed, ", "), Remedy)
	}
	if len(pending) > 0 {
		return fmt.Errorf("datastore %s is not provided and bound yet; %s", strings.Join(Names(nil, pending...), ", "), Remedy)
	}
	return nil
}

// Names returns the datastore service names, lower-cased, sorted and
// de-duplicated, as the project records them.
func Names(managed []reposcan.Managed, extra ...string) []string {
	out := make([]string, 0, len(managed)+len(extra))
	for _, m := range managed {
		out = append(out, strings.ToLower(m.Name))
	}
	for _, name := range extra {
		out = append(out, strings.ToLower(name))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// missing lists the names of a not in b; both are sorted.
func missing(a, b []string) []string {
	var out []string
	for _, name := range a {
		if _, found := slices.BinarySearch(b, name); !found {
			out = append(out, name)
		}
	}
	return out
}
