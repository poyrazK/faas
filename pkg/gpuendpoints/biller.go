package gpuendpoints

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/gpuendpoints/gpudb"
)

// closeWindow is how long after a month ends its late usage is still billed.
const closeWindow = 7 * 24 * time.Hour

// ChargeStep bills Target minus Delivered for one account and UTC month.
type ChargeStep struct {
	AccountID           string
	Month               time.Time
	DeliveredMillicents int64
	TargetMillicents    int64
	At                  time.Time
}

// ID is the idempotency key. It names where the step starts, not where it
// ends: usage grows between tries, so a retry after a lost answer has a new
// target and must still count as the same charge.
func (c ChargeStep) ID() string {
	return fmt.Sprintf("faas-gpu-endpoints-%s-%s-from-%d", c.AccountID, c.Month.Format("2006-01"), c.DeliveredMillicents)
}

// Bill publishes what each account owes beyond what was already delivered,
// for this month and, during its close window, the previous one. Months before
// from are never charged.
func (s *Service) Bill(ctx context.Context, from time.Time, publish func(context.Context, ChargeStep) error) error {
	now := s.now()
	months := []time.Time{monthStart(now)}
	if now.Sub(months[0]) < closeWindow {
		months = append(months, months[0].AddDate(0, -1, 0))
	}
	var failures []error
	for _, month := range months {
		if month.Before(from) {
			continue
		}
		rows, err := s.store.queries.OwedMonths(ctx, s.store.pool, gpudb.OwedMonthsParams{Month: month, NextMonth: month.AddDate(0, 1, 0)})
		if err != nil {
			return fmt.Errorf("gpu endpoints: read owed charges: %w", err)
		}
		for _, row := range rows {
			step := ChargeStep{AccountID: row.AccountID.String(), Month: month, DeliveredMillicents: row.DeliveredMillicents, TargetMillicents: row.OwedMillicents, At: now}
			if err := publish(ctx, step); err != nil {
				failures = append(failures, fmt.Errorf("charge account %s: %w", step.AccountID, err))
				continue
			}
			if _, err := s.store.queries.RecordDelivered(ctx, s.store.pool, gpudb.RecordDeliveredParams{
				AccountID: row.AccountID, Month: month, PreviousMillicents: row.DeliveredMillicents, TargetMillicents: row.OwedMillicents, Now: now,
			}); err != nil {
				failures = append(failures, fmt.Errorf("record charge of account %s: %w", step.AccountID, err))
			}
		}
	}
	return errors.Join(failures...)
}
