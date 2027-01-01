// adr: 20261222121500
package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Comparing a model's grades with people's (amendment 10).

func (s *Store) gradeCheck(ctx context.Context, accountID, agentID string, version int) (api.AgentGradeCheck, error) {
	since := pgTime(time.Now().AddDate(0, 0, -api.AgentGradeAgreementDays))
	rows, err := s.q.AgentGradeAgreement(ctx, s.pool, sqlc.AgentGradeAgreementParams{AccountID: accountID, AgentID: agentID, RubricVersion: int32(version), Since: since,
		MaxRuns: api.AgentGradeAgreementRunsMax, Near: api.AgentGradeNear, MaxFurthest: api.AgentGradeFurthestMax})
	if err != nil {
		return api.AgentGradeCheck{}, fmt.Errorf("compare grades: %w", err)
	}
	unchecked, err := s.q.AgentGradesUnchecked(ctx, s.pool, sqlc.AgentGradesUncheckedParams{AccountID: accountID, AgentID: agentID, Since: since, MaxRows: api.AgentGradesUncheckedMax})
	if err != nil {
		return api.AgentGradeCheck{}, fmt.Errorf("list grades to check: %w", err)
	}
	return api.AgentGradeCheck{Agreement: agreement(rows), Unchecked: unchecked}, nil
}

func (s *Store) externalGradeCheck(ctx context.Context, accountID, agent string, rubricAt time.Time) (api.AgentGradeCheck, error) {
	since := pgTime(time.Now().AddDate(0, 0, -api.AgentGradeAgreementDays))
	rows, err := s.q.AgentTraceGradeAgreement(ctx, s.pool, sqlc.AgentTraceGradeAgreementParams{AccountID: accountID, Agent: agent, RubricAt: pgTime(rubricAt), Since: since,
		MaxTraces: api.AgentGradeAgreementRunsMax, Near: api.AgentGradeNear, MaxFurthest: api.AgentGradeFurthestMax})
	if err != nil {
		return api.AgentGradeCheck{}, fmt.Errorf("compare trace grades: %w", err)
	}
	unchecked, err := s.q.AgentTraceGradesUnchecked(ctx, s.pool, sqlc.AgentTraceGradesUncheckedParams{AccountID: accountID, Agent: agent, Since: since, MaxRows: api.AgentGradesUncheckedMax})
	if err != nil {
		return api.AgentGradeCheck{}, fmt.Errorf("list trace grades to check: %w", err)
	}
	same := make([]sqlc.AgentGradeAgreementRow, 0, len(rows))
	for _, r := range rows {
		same = append(same, sqlc.AgentGradeAgreementRow(r))
	}
	return api.AgentGradeCheck{Agreement: agreement(same), Unchecked: unchecked}, nil
}

// agreement gathers the rows, which are in order of name and have one pair
// each.
func agreement(rows []sqlc.AgentGradeAgreementRow) []api.AgentGradeAgreement {
	var out []api.AgentGradeAgreement
	for _, r := range rows {
		if len(out) == 0 || out[len(out)-1].Name != r.Name {
			out = append(out, api.AgentGradeAgreement{Name: r.Name, Runs: int(r.BothCount), Near: int(r.NearCount),
				ModelAverage: r.ModelAverage, PeopleAverage: r.PeopleAverage, Difference: r.Difference})
		}
		last := &out[len(out)-1]
		last.Furthest = append(last.Furthest, api.AgentGradePair{ID: r.ID, Model: r.Model, People: r.People})
	}
	return out
}
