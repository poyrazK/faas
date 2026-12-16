package state

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ReadAppWakeLifecycle checks the app and its resource owner in one statement.
// The completion transaction still locks and verifies the transition separately.
func (s *PgStore) ReadAppWakeLifecycle(ctx context.Context, appID string) (AppWakeLifecycle, error) {
	if appID == "" {
		return AppWakeLifecycle{}, ErrNotFound
	}
	id, err := parsePgUUID(appID)
	if err != nil {
		return AppWakeLifecycle{}, err
	}
	row, err := sqlc.New().ReadAppWakeLifecycle(ctx, s.pool, id)
	if err != nil {
		return AppWakeLifecycle{}, fmt.Errorf("verify app lifecycle after boot: %w", mapErr(err))
	}
	app := App{Status: AppStatus(row.AppStatus), AccountID: pgUUIDString(row.AccountID), OrgID: pgUUIDString(row.OrgID)}
	return appWakeLifecycle(ctx, wakeLifecycleOwner(row), app)
}

// Adapt the joined row to AppResourceAccount so the personal owner check,
// legacy company policy and shared ownership rules have one implementation.
// Only the fields used by Active and InactiveProblem leave this reader.
type wakeLifecycleOwner sqlc.ReadAppWakeLifecycleRow

func (r wakeLifecycleOwner) AccountByID(_ context.Context, id string) (Account, error) {
	if !r.AccountStatus.Valid || id != pgUUIDString(r.AccountID) {
		return Account{}, ErrNotFound
	}
	return Account{ID: id, Status: AccountStatus(r.AccountStatus.String), AbuseHoldAt: resourceTime(r.AccountHoldAt)}, nil
}

func (r wakeLifecycleOwner) OrgByID(_ context.Context, id string) (Org, error) {
	if !r.OrgStatus.Valid || id != pgUUIDString(r.OrgID) {
		return Org{}, ErrNotFound
	}
	org := Org{
		ID: id, Status: OrgStatus(r.OrgStatus.String), DeletedPending: r.DeletedPending.Bool,
		Personal: r.PersonalOrg.Bool, ResourceOwnershipEnabled: r.ResourceOwnershipEnabled.Bool,
		AbuseHoldAt: resourceTime(r.OrgHoldAt),
	}
	if r.PersonalOwnerAccountID.Valid {
		ownerID := pgUUIDString(r.PersonalOwnerAccountID)
		org.PersonalOwnerAccountID = &ownerID
	}
	return org, nil
}
