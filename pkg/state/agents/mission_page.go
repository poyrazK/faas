package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// MissionOverview is what the mission page shows (ADR-20261225073835 slice 4).
type MissionOverview struct {
	MissionView
	// Works is whether the actor may answer and work on tasks, and Manages
	// whether it may cancel the mission or raise its budget.
	Works, Manages bool
	Participants   []MissionParticipant
	// Tasks are the first ones by number, and MoreTasks says there are others.
	Tasks     []MissionTask
	MoreTasks bool
	Files     []MissionFile
	// Questions are what the blocked tasks wait on.
	Questions []MissionTaskMessage
	// Recent is the newest messages, newest first.
	Recent []MissionTaskMessage
}

// MissionOverview reads a mission for a person who watches it.
func (s *Store) MissionOverview(ctx context.Context, id string, a MissionActor, now time.Time) (MissionOverview, error) {
	var out MissionOverview
	m, acc, err := s.readMission(ctx, a, id)
	if err != nil {
		return out, err
	}
	out.Works, out.Manages = acc.write, acc.manage
	if out.MissionView, err = s.missionView(ctx, s.pool, m, sqlc.AgentMissionThread{}, now); err != nil {
		return out, err
	}
	for _, p := range acc.parts {
		out.Participants = append(out.Participants, acc.participant(p))
	}
	if err := s.withWorkers(ctx, m.ID, &acc, out.Participants); err != nil {
		return out, err
	}
	tasks, err := s.q.AgentMissionTasks(ctx, s.pool, sqlc.AgentMissionTasksParams{MissionID: m.ID, Labels: []string{}, MaxRows: api.AgentMissionPageTasksMax + 1})
	if err != nil {
		return out, fmt.Errorf("read mission tasks: %w", err)
	}
	if out.MoreTasks = len(tasks) > api.AgentMissionPageTasksMax; out.MoreTasks {
		tasks = tasks[:api.AgentMissionPageTasksMax]
	}
	for _, t := range tasks {
		out.Tasks = append(out.Tasks, acc.task(t))
	}
	if out.Files, err = s.missionFiles(ctx, s.pool, m.ID, nil); err != nil {
		return out, err
	}
	questions, err := s.q.AgentMissionOpenQuestions(ctx, s.pool, m.ID)
	if err != nil {
		return out, fmt.Errorf("read mission questions: %w", err)
	}
	for _, q := range questions {
		out.Questions = append(out.Questions, taskMessage(q))
	}
	recent, err := s.q.AgentMissionLatestMessages(ctx, s.pool, sqlc.AgentMissionLatestMessagesParams{MissionID: m.ID, MaxRows: api.AgentMissionPageMessagesMax})
	if err != nil {
		return out, fmt.Errorf("read mission messages: %w", err)
	}
	for _, r := range recent {
		out.Recent = append(out.Recent, taskMessage(r))
	}
	return out, nil
}
