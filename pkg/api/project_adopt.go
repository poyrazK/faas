package api

import (
	"context"
	"mime/multipart"
	"strconv"
)

type projectAdoptContextKey struct{}

// ContextWithProjectAdopt makes the next project scan send adopt
// (`gregale deploy --project [--adopt]`, ADR-20261219113705 slice 3). With
// true, a new service whose name one of the caller's standalone apps holds
// moves that app into the project; with false the plan refuses such a
// service, where a client that sends no adopt field gets the old suffixed
// name. The plan token carries it to apply.
func ContextWithProjectAdopt(ctx context.Context, adopt bool) context.Context {
	return context.WithValue(ctx, projectAdoptContextKey{}, adopt)
}

// ProjectAdoptFromContext reports whether ContextWithProjectAdopt marked ctx.
func ProjectAdoptFromContext(ctx context.Context) bool {
	adopt, _ := ctx.Value(projectAdoptContextKey{}).(bool)
	return adopt
}

func writeProjectAdopt(ctx context.Context, w *multipart.Writer) error {
	adopt, set := ctx.Value(projectAdoptContextKey{}).(bool)
	if !set {
		return nil
	}
	return w.WriteField("adopt", strconv.FormatBool(adopt))
}
