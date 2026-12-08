package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/datamove"
)

// `gregale data-api move supabase NAME --storage --project REF`: files go
// from Supabase's Storage API straight to the Data API's storage route, on
// the user's machine. The object list comes from the source database.

// supabaseStorageURL is the project's API URL: https://REF.supabase.co, or
// the URL itself for a self-hosted Supabase.
func supabaseStorageURL(project string) (string, error) {
	switch {
	case supabaseProjectRef.MatchString(project):
		return "https://" + project + ".supabase.co", nil
	case strings.HasPrefix(project, "https://"), strings.HasPrefix(project, "http://localhost"), strings.HasPrefix(project, "http://127.0.0.1"):
		return strings.TrimRight(project, "/"), nil
	}
	return "", fmt.Errorf("--project takes the 20-character project ref or an https:// API URL, not %q", project)
}

type dataAPIMoveStorageReceipt struct {
	Copied   int   `json:"copied"`
	Skipped  int   `json:"skipped"`
	Bytes    int64 `json:"bytes"`
	Failures int   `json:"failures"`
}

func moveDataAPIStorage(ctx context.Context, client *api.Client, opts dataAPIMoveOptions, source *pgx.Conn, r *dataAPIMoveReceipt) error {
	supabaseURL, err := supabaseStorageURL(opts.project)
	if err != nil {
		return err
	}
	serviceKey, serverKey := os.Getenv(opts.serviceKeyEnv), os.Getenv(opts.serverKeyEnv)
	if serviceKey == "" {
		return fmt.Errorf("put the Supabase service-role key in %s (Project Settings → API); it stays on this machine", opts.serviceKeyEnv)
	}
	if !strings.HasPrefix(serverKey, "gdsk_") {
		return fmt.Errorf("put a Data API server key in %s (gregale data-api server-key create %s)", opts.serverKeyEnv, opts.app)
	}
	app, err := client.GetApp(ctx, opts.app)
	if err != nil {
		return err
	}
	dataAPIURL := dataAPIAppURL(app)
	if dataAPIURL == "" {
		return fmt.Errorf("%s has no URL yet; deploy it first", opts.app)
	}
	stx, err := source.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin on the source: %w", err)
	}
	inv, err := datamove.InspectStorage(ctx, stx)
	_ = stx.Rollback(ctx)
	if err != nil {
		return err
	}
	target, closeTunnel, err := openDataAPIMigrationConn(ctx, client, opts.target())
	if err != nil {
		return err
	}
	defer closeTunnel()
	existing, err := datamove.ExistingObjects(ctx, target)
	if err != nil {
		return err
	}
	// A temporary policy lets the server key write every file as its owner,
	// whatever the API's storage policies say; it goes when the copy ends.
	if _, err := target.Exec(ctx, datamove.StorageGrantSQL); err != nil {
		return fmt.Errorf("allow the copy on api.storage_objects: %w", err)
	}
	defer func() {
		if _, err := target.Exec(context.WithoutCancel(ctx), datamove.StorageRevokeSQL); err != nil {
			PrintWarn(osStderr, "Could not remove the temporary policy gregale_move_storage on api.storage_objects; drop it: %v", err)
		}
	}()
	copier := datamove.StorageCopy{SupabaseURL: supabaseURL, ServiceKey: serviceKey, DataAPIURL: dataAPIURL, ServerKey: serverKey,
		HTTP: &http.Client{Timeout: api.DataAPIStorageTransferTimeout + api.DataAPIStorageTransferTimeout/2}, Existing: existing, Buckets: inv.Buckets}
	res, err := copier.Copy(ctx, inv.Objects, func(format string, args ...any) { PrintProgress(osStderr, format, args...) })
	if res != nil {
		r.Storage = &dataAPIMoveStorageReceipt{Copied: res.Copied, Skipped: res.Skipped, Bytes: res.Bytes, Failures: len(res.Failures)}
		r.Problems = append(r.Problems, res.Failures...)
	}
	if err != nil {
		return err
	}
	r.Problems = append(r.Problems, inv.Problems...)
	return nil
}
