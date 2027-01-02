// adr: 20270101112736
package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Scripts of an agent and the runs that follow one (ADR-20270101112736).

var (
	// ErrScriptNotFound: the agent has no script of the name a run asks for.
	ErrScriptNotFound = errors.New("agents: the agent has no such script")
	// ErrScriptHarness: the version does not run a preset in the shared base,
	// which has the Python a script needs.
	ErrScriptHarness = errors.New("agents: scripts need a preset without an image of the agent's own")
	// ErrScriptResultSchema: nothing would tell a script's wrong result from
	// a right one.
	ErrScriptResultSchema = errors.New("agents: scripts need a version with a result_schema")
)

// Script is a stored script.
type Script struct {
	Name, Source         string
	Revision             int
	CreatedAt, UpdatedAt time.Time
}

// RunScript is the script a run follows, as it was at its admission.
type RunScript struct {
	Name, Source string
	Revision     int
	// StoppedAtStep is the step at which the script stopped, if it did and
	// had begun one.
	StoppedAtStep string
}

// PutScript creates a script of an agent, or replaces its source.
func (s *Store) PutScript(ctx context.Context, accountID, agent, name, source string, limit int) (Script, error) {
	var out Script
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		a, err := s.activeAgent(ctx, tx, accountID, agent)
		if err != nil {
			return err
		}
		if err := s.roomForScript(ctx, tx, accountID, a.ID, name, limit); err != nil {
			return err
		}
		row, err := s.q.PutAgentScript(ctx, tx, sqlc.PutAgentScriptParams{AgentID: a.ID, Name: name, AccountID: accountID, Source: source})
		if err != nil {
			return fmt.Errorf("write script: %w", err)
		}
		out = scriptFrom(sqlc.GetAgentScriptRow(row))
		return nil
	})
	return out, err
}

// roomForScript refuses a new script past the limit. An account that is over
// it, after a change of plan, can still repair the scripts it has.
func (s *Store) roomForScript(ctx context.Context, tx pgx.Tx, accountID, agentID, name string, limit int) error {
	_, err := s.q.GetAgentScript(ctx, tx, sqlc.GetAgentScriptParams{AgentID: agentID, AccountID: accountID, Name: name})
	if err == nil {
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("read script: %w", err)
	}
	n, err := s.q.CountOtherAgentScripts(ctx, tx, sqlc.CountOtherAgentScriptsParams{AccountID: accountID, AgentID: agentID, Name: name})
	if err != nil {
		return fmt.Errorf("count scripts: %w", err)
	}
	if int(n) >= limit {
		return &LimitError{Limit: "AgentScriptsMax", Max: limit, Observed: int(n)}
	}
	return nil
}

// dropScripts deletes the scripts of an agent that is deleted, and the copies
// its runs followed: nobody could read or delete them any more.
func (s *Store) dropScripts(ctx context.Context, tx pgx.Tx, accountID, agentID string) error {
	if err := s.q.DeleteAgentScripts(ctx, tx, sqlc.DeleteAgentScriptsParams{AgentID: agentID, AccountID: accountID}); err != nil {
		return fmt.Errorf("delete scripts: %w", err)
	}
	if err := s.q.ForgetAgentRunScripts(ctx, tx, sqlc.ForgetAgentRunScriptsParams{AgentID: agentID, AccountID: accountID}); err != nil {
		return fmt.Errorf("forget run scripts: %w", err)
	}
	return nil
}

func scriptFrom(row sqlc.GetAgentScriptRow) Script {
	return Script{Name: row.Name, Source: row.Source, Revision: int(row.Revision), CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
}

// Scripts lists an agent's scripts by name.
func (s *Store) Scripts(ctx context.Context, accountID, agent string) ([]Script, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListAgentScripts(ctx, s.pool, sqlc.ListAgentScriptsParams{AgentID: a.ID, AccountID: accountID})
	if err != nil {
		return nil, fmt.Errorf("list scripts: %w", err)
	}
	out := make([]Script, 0, len(rows))
	for _, row := range rows {
		out = append(out, scriptFrom(sqlc.GetAgentScriptRow(row)))
	}
	return out, nil
}

// Script reads one script.
func (s *Store) Script(ctx context.Context, accountID, agent, name string) (Script, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return Script{}, err
	}
	row, err := s.q.GetAgentScript(ctx, s.pool, sqlc.GetAgentScriptParams{AgentID: a.ID, AccountID: accountID, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return Script{}, ErrScriptNotFound
	}
	if err != nil {
		return Script{}, fmt.Errorf("read script: %w", err)
	}
	return scriptFrom(row), nil
}

// DeleteScript deletes a script. Runs admitted with it keep their copy.
func (s *Store) DeleteScript(ctx context.Context, accountID, agent, name string) error {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteAgentScript(ctx, s.pool, sqlc.DeleteAgentScriptParams{AgentID: a.ID, AccountID: accountID, Name: name})
	if err != nil {
		return fmt.Errorf("delete script: %w", err)
	}
	if n == 0 {
		return ErrScriptNotFound
	}
	return nil
}

// checkScript refuses a version that cannot run a script.
func checkScript(a Admission, v Version) error {
	if a.Script == "" {
		return nil
	}
	if _, ok := agentpresets.Lookup(v.Harness.Preset); !ok || v.Harness.Image != "" {
		return ErrScriptHarness
	}
	if len(v.ResultSchema) == 0 {
		return ErrScriptResultSchema
	}
	return nil
}

// linkScript copies the script onto the run in the admitting transaction, so
// agentd never claims the run without it.
func (s *Store) linkScript(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	if a.Script == "" {
		return nil
	}
	n, err := s.q.InsertAgentRunScript(ctx, tx, sqlc.InsertAgentRunScriptParams{RunID: runID, Name: a.Script})
	if err != nil {
		return fmt.Errorf("link run script: %w", err)
	}
	if n == 0 {
		return ErrScriptNotFound
	}
	return nil
}

// runScript reads the script a run follows; nil when its agent works itself.
func (s *Store) runScript(ctx context.Context, db sqlc.DBTX, runID string) (*RunScript, error) {
	row, err := s.q.GetAgentRunScript(ctx, db, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read run script: %w", err)
	}
	return &RunScript{Name: row.Name, Source: row.Source, Revision: int(row.Revision), StoppedAtStep: row.StoppedAtStep}, nil
}

// recordScriptStop keeps the step a script stopped at, in the finishing
// transaction, also when a cap or a loop is why it did.
func (s *Store) recordScriptStop(ctx context.Context, tx pgx.Tx, runID string, f Finish) error {
	if f.ScriptStep == "" {
		return nil
	}
	if err := s.q.StopAgentRunScript(ctx, tx, sqlc.StopAgentRunScriptParams{RunID: runID, Step: f.ScriptStep}); err != nil {
		return fmt.Errorf("record the script's last step: %w", err)
	}
	return nil
}
