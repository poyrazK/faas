package api

import (
	"context"
	"mime/multipart"
)

type projectAdoptContextKey struct{}

// ContextWithProjectAdopt makes the next project scan send adopt
// (`gregale deploy --project --adopt`, ADR-20261219113705 slice 3): a new
// service whose name one of the caller's standalone apps holds moves that
// app into the project. The plan token carries it to apply.
func ContextWithProjectAdopt(ctx context.Context) context.Context {
	return context.WithValue(ctx, projectAdoptContextKey{}, true)
}

// ProjectAdoptFromContext reports whether ContextWithProjectAdopt marked ctx.
func ProjectAdoptFromContext(ctx context.Context) bool {
	adopt, _ := ctx.Value(projectAdoptContextKey{}).(bool)
	return adopt
}

func writeProjectAdopt(ctx context.Context, w *multipart.Writer) error {
	if !ProjectAdoptFromContext(ctx) {
		return nil
	}
	return w.WriteField("adopt", "true")
}
