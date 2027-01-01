package agents

// Browser recipes (ADR-20261226090000): apid saves, lists and deletes them;
// a run keeps its own copy of the steps, which outboundd plays and stops.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrBrowserRecipeExists is a recipe saved under a name in use without
// saying to replace it; ErrBrowserRecipesFull is one past the account's most.
var (
	ErrBrowserRecipeExists = errors.New("agents: the account has a browser recipe with this name")
	ErrBrowserRecipesFull  = errors.New("agents: the account has its most browser recipes")
)

// BrowserRecipe is a saved run (§1). Steps is desktoprun.RecipeStep JSON.
type BrowserRecipe struct {
	ID            string
	AccountID     string
	Name          string
	Revision      int
	Goal          string
	StartURL      string
	IntegrationID string
	Model         string
	Schema        json.RawMessage
	Confirm       string
	Inputs        []string
	Steps         json.RawMessage
	SourceRunID   string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SaveBrowserRecipe saves r under its name: a new one while the account has
// fewer than maxRecipes, or over the one there when replace is set.
func (s *Store) SaveBrowserRecipe(ctx context.Context, r BrowserRecipe, replace bool, maxRecipes int) (BrowserRecipe, error) {
	inputs, err := json.Marshal(append([]string{}, r.Inputs...))
	if err != nil {
		return BrowserRecipe{}, fmt.Errorf("encode recipe inputs: %w", err)
	}
	var schema []byte
	if len(r.Schema) > 0 {
		schema = r.Schema
	}
	var out BrowserRecipe
	err = s.locked(ctx, r.AccountID, func(tx pgx.Tx) error {
		if replace {
			n, err := s.q.ReplaceSandboxBrowserRecipe(ctx, tx, sqlc.ReplaceSandboxBrowserRecipeParams{Goal: r.Goal, StartUrl: r.StartURL,
				IntegrationID: r.IntegrationID, Model: r.Model, Schema: schema, Confirm: r.Confirm, Inputs: inputs, Steps: r.Steps,
				SourceRunID: r.SourceRunID, AccountID: r.AccountID, Name: r.Name})
			if err != nil {
				return fmt.Errorf("replace browser recipe: %w", err)
			}
			if n == 1 {
				out, err = s.browserRecipeIn(ctx, tx, r.AccountID, r.Name)
				return err
			}
		}
		_, err := s.q.InsertSandboxBrowserRecipe(ctx, tx, sqlc.InsertSandboxBrowserRecipeParams{AccountID: r.AccountID, Name: r.Name,
			Goal: r.Goal, StartUrl: r.StartURL, IntegrationID: r.IntegrationID, Model: r.Model, Schema: schema, Confirm: r.Confirm,
			Inputs: inputs, Steps: r.Steps, SourceRunID: r.SourceRunID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBrowserRecipeExists
		}
		if err != nil {
			return fmt.Errorf("save browser recipe: %w", err)
		}
		n, err := s.q.CountSandboxBrowserRecipes(ctx, tx, r.AccountID)
		if err != nil {
			return fmt.Errorf("count browser recipes: %w", err)
		}
		if int(n) > maxRecipes {
			return ErrBrowserRecipesFull
		}
		out, err = s.browserRecipeIn(ctx, tx, r.AccountID, r.Name)
		return err
	})
	return out, err
}

func (s *Store) browserRecipeIn(ctx context.Context, db sqlc.DBTX, accountID, name string) (BrowserRecipe, error) {
	rows, err := s.q.ListSandboxBrowserRecipes(ctx, db, sqlc.ListSandboxBrowserRecipesParams{AccountID: accountID, Name: name, RowLimit: 1})
	if err != nil {
		return BrowserRecipe{}, fmt.Errorf("read browser recipe: %w", err)
	}
	if len(rows) == 0 {
		return BrowserRecipe{}, ErrNotFound
	}
	return browserRecipeFrom(accountID, rows[0]), nil
}

// GetBrowserRecipe is the account's recipe with this name.
func (s *Store) GetBrowserRecipe(ctx context.Context, accountID, name string) (BrowserRecipe, error) {
	if name == "" {
		return BrowserRecipe{}, ErrNotFound
	}
	return s.browserRecipeIn(ctx, s.pool, accountID, name)
}

// BrowserRecipes is the account's recipes by name.
func (s *Store) BrowserRecipes(ctx context.Context, accountID string, limit int) ([]BrowserRecipe, error) {
	rows, err := s.q.ListSandboxBrowserRecipes(ctx, s.pool, sqlc.ListSandboxBrowserRecipesParams{AccountID: accountID,
		RowLimit: int32(limit)}) //nolint:gosec // a page size
	if err != nil {
		return nil, fmt.Errorf("list browser recipes: %w", err)
	}
	out := make([]BrowserRecipe, 0, len(rows))
	for _, row := range rows {
		out = append(out, browserRecipeFrom(accountID, row))
	}
	return out, nil
}

func browserRecipeFrom(accountID string, row sqlc.ListSandboxBrowserRecipesRow) BrowserRecipe {
	r := BrowserRecipe{ID: row.ID, AccountID: accountID, Name: row.Name, Revision: int(row.Revision), Goal: row.Goal, StartURL: row.StartUrl,
		IntegrationID: row.IntegrationID, Model: row.Model, Schema: row.Schema, Confirm: row.Confirm, Steps: row.Steps,
		SourceRunID: row.SourceRunID, CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC()}
	_ = json.Unmarshal(row.Inputs, &r.Inputs)
	return r
}

// DeleteBrowserRecipe deletes a recipe. Runs that started from it go on.
func (s *Store) DeleteBrowserRecipe(ctx context.Context, accountID, name string) error {
	n, err := s.q.DeleteSandboxBrowserRecipe(ctx, s.pool, sqlc.DeleteSandboxBrowserRecipeParams{AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("delete browser recipe: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// StopSandboxDesktopRunReplay records where a claimed run's repeat ended
// (§4): at its last step with no reason, or at the step that no longer fits
// and why. It reports false when the claim is gone or it already ended.
func (s *Store) StopSandboxDesktopRunReplay(ctx context.Context, c ClaimedSandboxDesktopRun, step int, reason string) (bool, error) {
	n, err := s.q.StopSandboxDesktopRunReplay(ctx, s.pool, sqlc.StopSandboxDesktopRunReplayParams{StopStep: int32(step), //nolint:gosec // ≤ SandboxDesktopRunMaxSteps
		StopReason: pgtype.Text{String: reason, Valid: reason != ""}, RunID: c.ID, ClaimedAt: pgtype.Timestamptz{Time: c.ClaimedAt, Valid: true}})
	if err != nil {
		return false, fmt.Errorf("stop sandbox desktop run replay: %w", err)
	}
	return n == 1, nil
}
