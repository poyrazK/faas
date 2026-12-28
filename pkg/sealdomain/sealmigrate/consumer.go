package sealmigrate

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/state"
)

// ConsumerLister is the slice of *state.PgStore the consumer check reads.
type ConsumerLister interface {
	ListConsumerSealedCredentials(ctx context.Context, afterConsumerID, afterName string, limit int) ([]state.ConsumerSealedCredential, error)
}

// ConsumerStore is the slice of *state.PgStore the consumer re-seal uses.
type ConsumerStore interface {
	ConsumerLister
	ResealConsumerCredential(ctx context.Context, c state.ConsumerSealedCredential, sealed []byte, kid string) (bool, error)
}

// MigrateConsumer re-seals every stored consumer credential to the
// consumer domain's current identity after a key rotation
// (ADR-20261206150000 §2). The domain is new, so nothing was ever sealed to
// the fleet key: legacy is the previous consumer identity
// (consumer.age.previous). Each value keeps its namespace, which binds it
// to its account, consumer and field. A value the consumer replaced or
// removed meanwhile is left alone and counted as changed.
func MigrateConsumer(ctx context.Context, store ConsumerStore, domain *agekey.Identity, legacy []*agekey.Identity) (MigrationReport, error) {
	if store == nil || domain == nil || len(legacy) == 0 {
		return MigrationReport{}, errors.New("sealmigrate: consumer re-seal needs the store, the domain identity and the previous identity")
	}
	return walkConsumer(ctx, store, domain, legacy, store.ResealConsumerCredential)
}

// CheckConsumer counts, without writing, the consumer credentials the
// previous identity still opens: secretd may drop consumer.age.previous only
// once Pending is zero.
func CheckConsumer(ctx context.Context, store ConsumerLister, domain *agekey.Identity, legacy []*agekey.Identity) (MigrationReport, error) {
	if store == nil || domain == nil {
		return MigrationReport{}, errors.New("sealmigrate: consumer check needs the store and the domain identity")
	}
	return walkConsumer(ctx, store, domain, legacy, nil)
}

// walkConsumer visits every stored consumer credential. With reseal nil it
// only counts.
func walkConsumer(ctx context.Context, store ConsumerLister, domain *agekey.Identity, legacy []*agekey.Identity, reseal func(context.Context, state.ConsumerSealedCredential, []byte, string) (bool, error)) (MigrationReport, error) {
	kid := domain.Recipient().String()
	report := MigrationReport{Domain: sealdomain.Consumer, Target: kid}
	afterConsumer, afterName := "", ""
	for {
		page, err := store.ListConsumerSealedCredentials(ctx, afterConsumer, afterName, migrateBatch)
		if err != nil {
			return report, err
		}
		for _, c := range page {
			report.Scanned++
			afterConsumer, afterName = c.ConsumerID, c.Name
			namespace := api.ConsumerCredentialNamespace(c.AccountID, c.ConsumerID, c.Name)
			sealed, outcome, err := resealBlob(c.Sealed, namespace, api.ConsumerCredentialValueMaxBytes, domain, legacy)
			if err != nil {
				return report, fmt.Errorf("sealmigrate: reseal consumer credential %s/%s: %w", c.ConsumerID, c.Name, err)
			}
			if reseal == nil {
				report.checked(outcome)
				continue
			}
			replaced := false
			if outcome == resealWrite {
				if replaced, err = reseal(ctx, c, sealed, kid); err != nil {
					return report, err
				}
			}
			report.count(outcome, replaced)
		}
		if len(page) < migrateBatch {
			return report, nil
		}
	}
}
