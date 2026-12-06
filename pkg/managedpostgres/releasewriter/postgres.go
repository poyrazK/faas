package releasewriter

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Schema is the controller catalog DDL. Apply this once to its control
// PostgreSQL database, never to a customer's application database.
//
//go:embed journal.sql
var Schema string

type Queryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

type PostgresJournal struct{ DB Queryer }

func (j PostgresJournal) Reserve(ctx context.Context, i Intent) (Record, error) {
	if !i.Valid() || j.DB == nil {
		return Record{}, ErrConflict
	}
	r := Record{Intent: i, Phase: Reserved}
	data, err := json.Marshal(r)
	if err != nil {
		return Record{}, err
	}
	found, err := scanRecord(j.DB.QueryRow(ctx, `
INSERT INTO single_writer_release_intents(id,app_id,database_id,phase,receipt)
VALUES ($1::uuid,$2::uuid,$3::uuid,$4,$5::jsonb)
ON CONFLICT(id) DO NOTHING RETURNING receipt`, i.ID, i.App, i.Database, r.Phase, data))
	if errors.Is(err, pgx.ErrNoRows) {
		found, err = j.Read(ctx, i.ID)
		if err == nil && found.Intent != i {
			return Record{}, ErrConflict
		}
	}
	return found, journalConflict(err)
}

func (j PostgresJournal) Read(ctx context.Context, id string) (Record, error) {
	if j.DB == nil {
		return Record{}, ErrConflict
	}
	return scanRecord(j.DB.QueryRow(ctx, "SELECT receipt FROM single_writer_release_intents WHERE id=$1::uuid", id))
}

func (j PostgresJournal) Advance(ctx context.Context, before, after Record) (Record, error) {
	if j.DB == nil || !before.Intent.Valid() || before.Intent != after.Intent || !validTransition(before, after) {
		return Record{}, ErrConflict
	}
	a, err := json.Marshal(before)
	if err != nil {
		return Record{}, err
	}
	b, err := json.Marshal(after)
	if err != nil {
		return Record{}, err
	}
	out, err := scanRecord(j.DB.QueryRow(ctx, `
UPDATE single_writer_release_intents SET phase=$2,receipt=$3::jsonb
WHERE id=$1::uuid AND phase=$4 AND receipt=$5::jsonb
RETURNING receipt`, before.ID, after.Phase, b, before.Phase, a))
	if errors.Is(err, pgx.ErrNoRows) {
		return Record{}, ErrConflict
	}
	return out, journalConflict(err)
}

func validTransition(a, b Record) bool {
	unchangedFence := a.FenceReceipt == b.FenceReceipt && a.FenceReceipt != ""
	unchangedDelivery := a.DeliveryReceipt == b.DeliveryReceipt
	switch a.Phase {
	case Reserved:
		return b.Phase == Fenced && a.FenceReceipt == "" && b.FenceReceipt != "" && b.DeliveryReceipt == "" && b.PromotionReceipt == ""
	case Fenced:
		return b.Phase == Retired && unchangedFence && b.DeliveryReceipt == "" && b.PromotionReceipt == ""
	case Retired:
		return b.Phase == Delivered && unchangedFence && a.DeliveryReceipt == "" && b.DeliveryReceipt != "" && b.PromotionReceipt == ""
	case Delivered:
		return b.Phase == Published && unchangedFence && unchangedDelivery && a.DeliveryReceipt != "" && b.PromotionReceipt != ""
	default:
		return false
	}
}

func scanRecord(row pgx.Row) (Record, error) {
	var data []byte
	if err := row.Scan(&data); err != nil {
		return Record{}, err
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return Record{}, err
	}
	if !r.Intent.Valid() {
		return Record{}, ErrConflict
	}
	return r, nil
}

func journalConflict(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrConflict
	}
	return err
}
