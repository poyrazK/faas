package main

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAppLogsOnlyTokenReadsOnlyBoundRuntimeSnapshot(t *testing.T) {
	store := state.NewMemStore()
	acct, err := store.CreateAccount(t.Context(), "logs-only@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"target-app", "different-app"} {
		if _, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	app, err := store.AppBySlug(t.Context(), "target-app")
	if err != nil {
		t.Fatal(err)
	}
	plain, hash, err := api.GenerateDeployToken()
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.CreateDeployToken(t.Context(), acct.ID, app.ID, hash, "test", []string{api.ScopeLogsRead}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	auth := authmw.New(store, nil, nil, nil, log, middleware.NewLimiter(middleware.AuthLimitConfig{}), nil)
	mux := http.NewServeMux()
	mux.Handle("GET /v1/apps/{slug}/logs", &AppLogsHandler{Auth: auth, Store: store, Log: log, ScheddFor: &fixedScheddResolver{c: &controllableScheddClient{stream: &replayLogStream{}}}})
	mux.HandleFunc("GET /v1/apps/{slug}/env", auth.RequireLimited(func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		t.Error("logs-only token must never reach the environment handler")
	}))
	check := func(path string, want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+plain)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("status=%d for %s; want %d: %s", w.Code, path, want, w.Body)
		}
	}
	check("/v1/apps/target-app/logs?follow=0", http.StatusOK)
	check("/v1/apps/different-app/logs?follow=0", http.StatusNotFound)
	check("/v1/apps/target-app/env", http.StatusForbidden)
	if _, err := store.RevokeDeployToken(t.Context(), acct.ID, app.ID, token.ID); err != nil {
		t.Fatal(err)
	}
	check("/v1/apps/target-app/logs?follow=0", http.StatusUnauthorized)
}
