package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// CreateAPIConsumerUnderQuota counts and inserts under the account row lock
// tenant creation takes, so concurrent creates cannot pass the cap.
func (s *PgStore) CreateAPIConsumerUnderQuota(ctx context.Context, accountID, appID, environment, externalRef, name string, limit int) (APIConsumer, error) {
	if err := validateAPIConsumerPgInput("CreateAPIConsumerUnderQuota", accountID, appID, externalRef, name); err != nil {
		return APIConsumer{}, err
	}
	var environmentID *string
	if !productionConsumerEnvironment(environment) {
		id, err := s.consumerEnvironmentIDDB(ctx, accountID, appID, environment)
		if err != nil {
			return APIConsumer{}, err
		}
		environmentID = &id
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return APIConsumer{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockPlatformTenantAccount(ctx, tx, accountID); err != nil {
		return APIConsumer{}, err
	}
	var count int
	if err := tx.QueryRow(ctx, `select count(*) from api_consumers where account_id = $1::uuid`, accountID).Scan(&count); err != nil {
		return APIConsumer{}, err
	}
	if count >= limit {
		return APIConsumer{}, &APIConsumerQuotaError{Limit: limit, Observed: count}
	}
	c, err := scanAPIConsumerRow(tx.QueryRow(ctx,
		`insert into api_consumers (account_id, app_id, external_ref, name, environment_id)
		 values ($1::uuid, $2::uuid, $3, $4, $5::uuid)
		 returning `+apiConsumerSelectCols,
		accountID, appID, externalRef, name, environmentID))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return APIConsumer{}, ErrConflict
		}
		return APIConsumer{}, err
	}
	return c, tx.Commit(ctx)
}
