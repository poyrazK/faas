package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/retry"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// configQuotaLockScope names the app-wide lock that serializes the value
// quota across scopes. No customer scope can have this name.
const configQuotaLockScope = "__env_quota__"

// lockAppSecretWrite takes the locks of a secret write in the one order every
// config writer uses: the binding target, the config scope, the app's quota.
// Only after them may the caller lock the apps row. Trigger
// atomic_config_value_write takes the last two when the row is written, which
// was after the apps row and deadlocked with a concurrent env write or
// bookkeeping of the same scope (prod hunt r199, r209).
func lockAppSecretWrite(ctx context.Context, tx pgx.Tx, appID, scope, key string) error {
	if err := lockAppSecretTarget(ctx, tx, appID, scope, key); err != nil {
		return err
	}
	return lockAppConfigWrite(ctx, tx, appID, scope)
}

func lockAppConfigWrite(ctx context.Context, tx pgx.Tx, appID string, scopes ...string) error {
	for _, scope := range append(scopes, configQuotaLockScope) {
		if err := sqlc.New().LockAppConfigScope(ctx, tx, sqlc.LockAppConfigScopeParams{AppID: mustPgUUID(appID), Scope: scope}); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// retryConfigDeadlock runs one whole config transaction again when PostgreSQL
// chose it as a deadlock victim. Writers outside this package's lock order
// (older daemons, multi-scope copies) can still cause one, and a victim is
// rolled back in full.
func retryConfigDeadlock[T any](ctx context.Context, run func() (T, error)) (T, error) {
	for attempt := 0; ; attempt++ {
		if err := retry.Wait(ctx, 25*time.Millisecond, 500*time.Millisecond, attempt); err != nil {
			var zero T
			return zero, err
		}
		out, err := run()
		var pgErr *pgconn.PgError
		if attempt >= 2 || !errors.As(err, &pgErr) ||
			pgErr.Code != pgerrcode.DeadlockDetected && pgErr.Code != pgerrcode.SerializationFailure {
			return out, err
		}
	}
}
