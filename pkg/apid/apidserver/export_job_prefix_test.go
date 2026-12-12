package apidserver

import "context"

// ListOneJobPrefix runs one step of the prefix lister: it claims a due
// listing and lists it. False when none was due.
func (r *server) ListOneJobPrefix(ctx context.Context) bool {
	st, ok := r.jobPrefixStore()
	return ok && r.listOneJobPrefix(ctx, st)
}
