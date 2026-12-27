package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Files a customer sends along (ADR-20261222164500 amendment 9). One upload
// is one archive, which reaches the run's VM as a dev run's working files do.

var (
	// ErrCustomerFilesOff means the agent takes no files.
	ErrCustomerFilesOff = errors.New("agents: the agent takes no files")
	// ErrCustomerFilesRequired means the agent needs files, and none came.
	ErrCustomerFilesRequired = errors.New("agents: the agent needs files")
	// ErrCustomerFilesNotFound means the tenant has no such upload any more.
	ErrCustomerFilesNotFound = errors.New("agents: upload not found")
)

// CustomerLimitFileBytes is the limit on what a tenant has stored.
const CustomerLimitFileBytes = "agent_file_bytes"

// SentFile is one file of an upload.
type SentFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// NewCustomerFiles is an upload to record.
type NewCustomerFiles struct {
	// Agent is who the customer means to send the files to.
	Agent  string
	Source RunSource
	Files  []SentFile
	TTL    time.Duration
	// What the tenant, and all of the account's customers, may have stored.
	TenantBytes, AccountBytes int64
}

// CustomerFiles is a recorded upload.
type CustomerFiles struct {
	ID        string
	ExpiresAt time.Time
}

// ReserveCustomerFiles records an upload before its archive is stored, so the
// sweep finds every archive. The upload is usable once CompleteCustomerFiles
// says the archive is there.
func (s *Store) ReserveCustomerFiles(ctx context.Context, accountID, tenantID string, in NewCustomerFiles) (out CustomerFiles, err error) {
	files, err := json.Marshal(in.Files)
	if err != nil {
		return CustomerFiles{}, fmt.Errorf("encode the upload's files: %w", err)
	}
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
			return err
		}
		offer, err := s.customerOffer(ctx, tx, accountID, tenantID, in.Agent)
		if err != nil {
			return err
		}
		if !takesFiles(offer.OfferSpec) {
			return ErrCustomerFilesOff
		}
		used, err := s.q.CustomerFileUse(ctx, tx, sqlc.CustomerFileUseParams{AccountID: accountID, TenantID: tenantID})
		if err != nil {
			return fmt.Errorf("read the tenant's uploads: %w", err)
		}
		if after := used.TenantBytes + in.Source.Bytes; after > in.TenantBytes {
			return &CustomerLimitError{Limit: CustomerLimitFileBytes, Max: in.TenantBytes, Observed: after}
		}
		if used.AccountBytes+in.Source.Bytes > in.AccountBytes {
			return ErrCustomerShareFull
		}
		row, err := s.q.InsertCustomerFiles(ctx, tx, sqlc.InsertCustomerFilesParams{AccountID: accountID, TenantID: tenantID, Sha256: in.Source.SHA256,
			Bytes: in.Source.Bytes, Files: files, TtlSec: int32(in.TTL / time.Second)})
		if err != nil {
			return fmt.Errorf("record the upload: %w", err)
		}
		out = CustomerFiles{ID: row.ID, ExpiresAt: row.ExpiresAt.Time}
		return nil
	})
	return out, err
}

// CompleteCustomerFiles makes a stored upload usable.
func (s *Store) CompleteCustomerFiles(ctx context.Context, id string) error {
	n, err := s.q.CompleteCustomerFiles(ctx, s.pool, id)
	if err != nil {
		return fmt.Errorf("complete the upload: %w", err)
	}
	if n == 0 {
		return ErrCustomerFilesNotFound
	}
	return nil
}

// AbandonCustomerFiles gives up an upload whose archive was not stored: it no
// longer counts, and the sweep removes what there is of it.
func (s *Store) AbandonCustomerFiles(ctx context.Context, id string) error {
	if err := s.q.AbandonCustomerFiles(ctx, s.pool, id); err != nil {
		return fmt.Errorf("abandon the upload: %w", err)
	}
	return nil
}

// SweepCustomerFiles removes up to limit expired uploads, each archive while
// its row is locked and in a transaction of its own, as SweepDevSources does.
func (s *Store) SweepCustomerFiles(ctx context.Context, limit int, remove DevSourceRemover) (int, error) {
	for removed := 0; removed < limit; removed++ {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			old, err := s.q.ExpiredCustomerFiles(ctx, tx)
			if err != nil {
				return err
			}
			if err := s.q.DeleteCustomerFiles(ctx, tx, old.ID); err != nil {
				return err
			}
			return remove(ctx, old.AccountID, old.Sha256)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return removed, nil
		}
		if err != nil {
			return removed, fmt.Errorf("remove an expired upload: %w", err)
		}
	}
	return limit, nil
}

// customerSource is what a customer's run gets of the files it sent, under
// the offer's rule. The rule holds when a conversation opens: its later
// messages cannot bring files.
func (s *Store) customerSource(ctx context.Context, tx pgx.Tx, a Admission, offer Offer) (*RunSource, error) {
	id := a.Customer.FilesID
	if id == "" {
		if offer.Files == api.AgentOfferFilesRequired && !a.Customer.LaterTurn {
			return nil, ErrCustomerFilesRequired
		}
		return nil, nil
	}
	if !takesFiles(offer.OfferSpec) && !a.Customer.LaterTurn {
		return nil, ErrCustomerFilesOff
	}
	if !isUUID(id) {
		return nil, ErrCustomerFilesNotFound
	}
	row, err := s.q.UseCustomerFiles(ctx, tx, sqlc.UseCustomerFilesParams{ID: id, AccountID: a.AccountID, TenantID: a.TenantID, TtlSec: api.AgentCustomerFileTTLSec})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCustomerFilesNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read the upload: %w", err)
	}
	return &RunSource{SHA256: row.Sha256, Bytes: row.Bytes}, nil
}

func takesFiles(o OfferSpec) bool {
	return o.Files == api.AgentOfferFilesOptional || o.Files == api.AgentOfferFilesRequired
}

// customerOffer is the offer of an agent the tenant's plan lists and lets it
// start.
func (s *Store) customerOffer(ctx context.Context, tx pgx.Tx, accountID, tenantID, agentName string) (Offer, error) {
	agent, err := s.activeAgent(ctx, tx, accountID, agentName)
	if err != nil {
		return Offer{}, err
	}
	offer, active, err := s.offer(ctx, tx, accountID, agent.ID)
	if err != nil {
		return Offer{}, err
	}
	if !active || !offer.CustomerStart {
		return Offer{}, ErrCustomerStartOff
	}
	if _, err := s.q.GetCustomerPlanAgent(ctx, tx, sqlc.GetCustomerPlanAgentParams{AgentID: agent.ID, AccountID: accountID, TenantID: tenantID}); errors.Is(err, pgx.ErrNoRows) {
		return Offer{}, ErrPlanExcludesAgent
	} else if err != nil {
		return Offer{}, fmt.Errorf("read the tenant's plan: %w", err)
	}
	return offer, nil
}

func sentFiles(raw []byte) ([]SentFile, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var out []SentFile
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode the upload's files: %w", err)
	}
	return out, nil
}
