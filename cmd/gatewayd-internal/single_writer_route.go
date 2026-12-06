package main

import (
	"context"
	"errors"
	"os"

	"github.com/onebox-faas/faas/pkg/gateway"
)

func (r pgRouter) SingleWriterRouteTarget(ctx context.Context, app gateway.App, deployment string) (string, error) {
	account := os.Getenv("FAAS_SINGLE_WRITER_PREVIEW_ACCOUNT")
	if account == "" || app.AccountID != account {
		return "", nil
	}
	store, ok := r.store.(interface {
		SingleWriterPublicTarget(context.Context, string, string) (string, error)
	})
	if !ok {
		return "", errors.New("single-writer release route policy unavailable")
	}
	return store.SingleWriterPublicTarget(ctx, app.ID, deployment)
}
