package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	recoveryAlertSweepLimit = 32
	recoveryAlertRetryLimit = 6
	recoveryAlertLifetime   = 24 * time.Hour
)

type recoveryAlertPolicy struct {
	api.ManagedPostgresRecoveryAlertPolicy
	enabledAt, blockedSince, blockedDue time.Time
	blockedScheduleID                   string
}

func (p recoveryAlertPolicy) requiresScheduledChecks() bool {
	return p.RequireScheduledChecks != nil && *p.RequireScheduledChecks
}

type recoveryAlertChange struct {
	condition, code, nextAction, runID, resolution string
	archiveID                                      string
	lastBackupPass                                 time.Time
	failedCheckNames                               []string
}

// RecoveryAlertNotice is addressed by the catalog to the current verified owner.
type RecoveryAlertNotice struct {
	api.ManagedPostgresRecoveryAlert
	DatabaseID, DatabaseName, Organization, Email string
}

type recoveryAlertDelivery struct {
	api.ManagedPostgresRecoveryAlert
	lease    string
	attempts int16
}

type recoveryAlertStore interface {
	readRecoveryAlerts(context.Context, Database) (api.ManagedPostgresRecoveryAlerts, error)
	setRecoveryAlertPolicy(context.Context, Database, api.ManagedPostgresRecoveryAlertPolicy, time.Time) error
	disableRecoveryAlertPolicy(context.Context, Database, time.Time) error
	evaluateRecoveryAlert(context.Context, time.Time) error
	claimRecoveryAlertDelivery(context.Context, time.Time) (recoveryAlertDelivery, error)
	readRecoveryAlertOwner(context.Context, recoveryAlertDelivery) (RecoveryAlertNotice, error)
	settleRecoveryAlertDelivery(context.Context, recoveryAlertDelivery, string, time.Time) error
	pruneRecoveryAlerts(context.Context, time.Time) error
}

func (s *Service) GetRecoveryAlerts(ctx context.Context, accountID, sourceID string) (api.ManagedPostgresRecoveryAlerts, error) {
	store, ok := s.store.(recoveryAlertStore)
	if !ok {
		return api.ManagedPostgresRecoveryAlerts{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRecoveryAlerts{}, err
	}
	return store.readRecoveryAlerts(ctx, source)
}

func (s *Service) SetRecoveryAlertPolicy(ctx context.Context, accountID, sourceID string, policy api.ManagedPostgresRecoveryAlertPolicy) (api.ManagedPostgresRecoveryAlerts, error) {
	store, ok := s.store.(recoveryAlertStore)
	if !ok {
		return api.ManagedPostgresRecoveryAlerts{}, ErrUnsupported
	}
	if policy.MaxAgeSeconds < api.ManagedPostgresRecoveryAlertMinAgeSeconds || policy.MaxAgeSeconds > api.ManagedPostgresRecoveryAlertMaxAgeSeconds ||
		policy.BlockedAfterSeconds < api.ManagedPostgresRecoveryAlertMinBlockedSeconds || policy.BlockedAfterSeconds > api.ManagedPostgresRecoveryAlertMaxBlockedSeconds {
		return api.ManagedPostgresRecoveryAlerts{}, fmt.Errorf("%w: use a maximum age from 5m to 30d and a blocker grace period from 1m to 24h", ErrInvalid)
	}
	if seconds := policy.BackupGraceSeconds; seconds != nil && *seconds != 0 &&
		(*seconds < api.ManagedPostgresRecoveryAlertMinBlockedSeconds || *seconds > api.ManagedPostgresRecoveryAlertMaxBlockedSeconds) {
		return api.ManagedPostgresRecoveryAlerts{}, fmt.Errorf("%w: use a backup grace period from 1m to 24h or 0 to turn off backup alerts", ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRecoveryAlerts{}, err
	}
	if !source.Preview.IsZero() {
		return api.ManagedPostgresRecoveryAlerts{}, ErrPreviewDatabase
	}
	if source.State == StateDeleting || source.State == StateDeleted {
		return api.ManagedPostgresRecoveryAlerts{}, ErrNotReady
	}
	if err := store.setRecoveryAlertPolicy(ctx, source, policy, s.now()); err != nil {
		return api.ManagedPostgresRecoveryAlerts{}, err
	}
	return store.readRecoveryAlerts(ctx, source)
}

func (s *Service) DisableRecoveryAlertPolicy(ctx context.Context, accountID, sourceID string) (api.ManagedPostgresRecoveryAlerts, error) {
	store, ok := s.store.(recoveryAlertStore)
	if !ok {
		return api.ManagedPostgresRecoveryAlerts{}, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
	defer cancel()
	source, err := customerDatabase(ctx, s.store, accountID, sourceID)
	if err != nil {
		return api.ManagedPostgresRecoveryAlerts{}, err
	}
	if err := store.disableRecoveryAlertPolicy(ctx, source, s.now()); err != nil {
		return api.ManagedPostgresRecoveryAlerts{}, err
	}
	return store.readRecoveryAlerts(ctx, source)
}

func (s *Service) EvaluateRecoveryAlerts(ctx context.Context) error {
	store, ok := s.store.(recoveryAlertStore)
	if !ok {
		return nil
	}
	for range recoveryAlertSweepLimit {
		evalCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
		err := store.evaluateRecoveryAlert(evalCtx, s.now())
		cancel()
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) DeliverRecoveryAlerts(ctx context.Context, send func(context.Context, RecoveryAlertNotice) error) error {
	store, ok := s.store.(recoveryAlertStore)
	if !ok || send == nil {
		return nil
	}
	var deliveryFailed bool
	for range recoveryAlertSweepLimit {
		claimCtx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
		delivery, err := store.claimRecoveryAlertDelivery(claimCtx, s.now())
		cancel()
		if errors.Is(err, ErrNotFound) {
			break
		}
		if err != nil {
			return err
		}
		status := deliverRecoveryAlert(ctx, s.now(), store, delivery, send)
		deliveryFailed = deliveryFailed || status == "pending" || status == "failed"
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
		err = store.settleRecoveryAlertDelivery(settleCtx, delivery, status, s.now())
		cancel()
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if deliveryFailed {
		return errors.New("managed postgres recovery alert email delivery failed")
	}
	return nil
}

func deliverRecoveryAlert(ctx context.Context, now time.Time, store recoveryAlertStore, delivery recoveryAlertDelivery, send func(context.Context, RecoveryAlertNotice) error) string {
	if delivery.attempts > recoveryAlertRetryLimit || now.Sub(delivery.OpenedAt) >= recoveryAlertLifetime {
		return "failed"
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	notice, err := store.readRecoveryAlertOwner(sendCtx, delivery)
	if errors.Is(err, ErrNotFound) {
		return "skipped"
	}
	if err == nil {
		err = send(sendCtx, notice)
	}
	if err == nil {
		return "sent"
	}
	if delivery.attempts >= recoveryAlertRetryLimit {
		return "failed"
	}
	return "pending"
}

func (s *Service) PruneRecoveryAlerts(ctx context.Context) error {
	if store, ok := s.store.(recoveryAlertStore); ok {
		ctx, cancel := context.WithTimeout(ctx, defaultStoreTimeout)
		defer cancel()
		return store.pruneRecoveryAlerts(ctx, s.now())
	}
	return nil
}
