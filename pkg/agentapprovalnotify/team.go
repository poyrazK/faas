package agentapprovalnotify

// ADR-20261229103500 §6: a team's mission that can't go on tells the people
// who may decide, once per cause.
import (
	"context"
	"fmt"
	"time"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// TeamNotices is the agents store's outbox of teams that wait for a person.
type TeamNotices interface {
	ClaimMissionTeamNotices(ctx context.Context, limit int, lease time.Duration, now time.Time) ([]agentstore.MissionTeamNotice, error)
	MarkMissionTeamNoticeChannels(ctx context.Context, n agentstore.MissionTeamNotice, now time.Time) error
	FinishMissionTeamNotice(ctx context.Context, n agentstore.MissionTeamNotice, state, lastError string, now time.Time) error
	RetryMissionTeamNotice(ctx context.Context, n agentstore.MissionTeamNotice, cause string, next time.Time, maxAttempts int) error
}

func (n *MissionNotifier) teamNotice(item agentstore.MissionTeamNotice) missionNotice {
	subject, body := teamMessage(item)
	return missionNotice{missionID: item.MissionID, accountID: item.AccountID, orgID: item.OrgID, url: item.ReviewURL,
		key: fmt.Sprintf("mission-team-%s-%d", item.MissionID, item.Seq), channelKey: fmt.Sprintf("mission-team-channel-%s-%d", item.MissionID, item.Seq),
		rule: "Agent team " + item.Team + " waits for a person", subject: subject, body: body, waiting: item.Waiting, channelsNotified: item.ChannelsNotified,
		mark: func(ctx context.Context, now time.Time) error {
			return n.Teams.MarkMissionTeamNoticeChannels(ctx, item, now)
		},
		finish: func(ctx context.Context, state, lastError string, now time.Time) error {
			return n.Teams.FinishMissionTeamNotice(ctx, item, state, lastError, now)
		},
		retry: func(ctx context.Context, cause string, next time.Time) error {
			return n.Teams.RetryMissionTeamNotice(ctx, item, cause, next, maxAttempts)
		}}
}

// teamMessage leaves out what the agent wrote: it is on the mission's page.
func teamMessage(item agentstore.MissionTeamNotice) (subject, body string) {
	subject = fmt.Sprintf("Agent team %q waits for you", item.Team)
	task := fmt.Sprintf("Task #%d of the mission %q", item.Task, item.Title)
	switch item.Reason {
	case agentstore.TeamNoticeQuestion:
		body = task + " asked a question, and the work that needs it waits for the answer."
	case agentstore.TeamNoticeStopped:
		body = task + " is ready, but its agent cannot start. Fix the agent, then add it to the mission again."
	case agentstore.TeamNoticeWaiting:
		body = task + " has been ready for over an hour, but the agent outside Gregale that it is for has not taken it. Check that this agent is running."
	default:
		body = task + " failed or was cancelled, and nothing else can go on. Reopen the task, or cancel the mission."
	}
	return subject, body + " " + item.ReviewURL
}
