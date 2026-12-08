package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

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
	if supabaseProjectRef.MatchString(project) {
		return "https://" + project + ".supabase.co", nil
	}
	// The service-role key goes with every request: plain http only to this
	// machine, judged by the parsed host (http://localhost.example.net is not).
	if u, err := url.Parse(project); err == nil && u.Host != "" && u.User == nil && (u.Scheme == "https" || (u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()))) {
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
	// Temporary policies let the server key write every file as its owner,
	// whatever the API's storage policies say. They go when the copy ends,
	// and stop granting by themselves if it dies: each carries a deadline
	// the copy keeps pushing forward.
	var deadline time.Time
	renew := func() error {
		if time.Until(deadline) > api.DataAPIMoveStorageGrantWindow/3 {
			return nil
		}
		// The deadline is the database's clock, which the policy reads.
		var serverDeadline time.Time
		if err := target.QueryRow(ctx, "SELECT statement_timestamp() + make_interval(secs => $1)", api.DataAPIMoveStorageGrantWindow.Seconds()).Scan(&serverDeadline); err != nil {
			return fmt.Errorf("read the database clock: %w", err)
		}
		if _, err := target.Exec(ctx, datamove.StorageGrantSQL(serverDeadline)); err != nil {
			return fmt.Errorf("allow the copy on api.storage_objects: %w", err)
		}
		deadline = time.Now().Add(api.DataAPIMoveStorageGrantWindow)
		return nil
	}
	if err := renew(); err != nil {
		return err
	}
	PrintWarn(osStderr, "While files copy, both of this API's server keys (slots a and b) can read and write every stored file; agents and MCP tools cannot")
	defer func() {
		if _, err := target.Exec(context.WithoutCancel(ctx), datamove.StorageRevokeSQL); err != nil {
			PrintWarn(osStderr, "Could not remove the temporary gregale_move_storage_* policies on api.storage_objects (they stop granting by %s); drop them: %v", deadline.Format(time.RFC3339), err)
		}
	}()
	copier := datamove.StorageCopy{SupabaseURL: supabaseURL, ServiceKey: serviceKey, DataAPIURL: dataAPIURL, ServerKey: serverKey,
		HTTP: &http.Client{Timeout: api.DataAPIStorageTransferTimeout + api.DataAPIStorageTransferTimeout/2}, Existing: existing, Buckets: inv.Buckets, Renew: renew}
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
