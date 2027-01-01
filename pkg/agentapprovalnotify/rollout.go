package agentapprovalnotify

// ADR-20261223120000 §11: a new version of an agent that failed more, cost
// more or scored lower than the one before gives its runs back. RolloutNotifier emails the
// account, which then has a release whose agent runs an older version.
import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RolloutNotices is the agents store's side.
type RolloutNotices interface {
	ClaimRolloutNotices(ctx context.Context, limit int, lease time.Duration) ([]agentstore.RolloutNotice, error)
	FinishRolloutNotice(ctx context.Context, id string) error
}

// Accounts finds whom to email.
type Accounts interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// RolloutNotifier delivers rollout notices.
type RolloutNotifier struct {
	Notices  RolloutNotices
	Accounts Accounts
	Mail     Mailer
	Log      *slog.Logger
	Outcome  func(outcome string)
}

// Run delivers due notices every Interval until ctx ends.
func (n *RolloutNotifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.Log.Warn("agent rollout notices: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce delivers the notices due now. One that cannot be sent is due again
// when its lease ends.
func (n *RolloutNotifier) RunOnce(ctx context.Context) error {
	due, err := n.Notices.ClaimRolloutNotices(ctx, batchSize, lease)
	if err != nil {
		return fmt.Errorf("claim agent rollout notices: %w", err)
	}
	for _, item := range due {
		outcome, err := n.deliver(ctx, item)
		if err != nil {
			n.Log.Warn("agent rollout notices: deliver", "id", item.ID, "attempt", item.Attempts, "err", err)
		}
		if err == nil || item.Attempts >= api.AgentRolloutNoticeAttempts {
			if err := n.Notices.FinishRolloutNotice(ctx, item.ID); err != nil {
				n.Log.Warn("agent rollout notices: finish", "id", item.ID, "err", err)
			}
		}
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return nil
}

func (n *RolloutNotifier) deliver(ctx context.Context, item agentstore.RolloutNotice) (string, error) {
	acct, err := n.Accounts.AccountByID(ctx, item.AccountID)
	if errors.Is(err, state.ErrNotFound) {
		return OutcomeSkipped, nil
	}
	if err != nil {
		return OutcomeFailed, err
	}
	if acct.Email == "" || !acct.EmailVerified() {
		return OutcomeSkipped, nil
	}
	subject, body := rolloutMessage(item)
	if err := n.Mail.SendEmail(ctx, acct.Email, subject, body, "agent-rollout-"+item.ID); err != nil {
		return OutcomeFailed, err
	}
	return OutcomeSent, nil
}

func rolloutMessage(item agentstore.RolloutNotice) (subject, body string) {
	subject = fmt.Sprintf("Agent %s went back to version %d", item.Agent, item.Old.Version)
	var b strings.Builder
	switch item.Reason {
	case api.AgentRolloutReasonSpend:
		fmt.Fprintf(&b, "Version %d of the agent %s spent over %d%% more on models per run than version %d", item.New.Version, item.Agent,
			item.Settings.MaxSpendIncrease, item.Old.Version)
	case api.AgentRolloutReasonScore:
		name, before, after, _ := api.WorstAgentRolloutDrop(item.AgentRollout)
		fmt.Fprintf(&b, "Version %d of the agent %s scored lower on %s than version %d (average %.2f, was %.2f)", item.New.Version, item.Agent,
			name, item.Old.Version, after, before)
	default:
		fmt.Fprintf(&b, "Version %d of the agent %s failed more often than version %d", item.New.Version, item.Agent, item.Old.Version)
	}
	fmt.Fprintf(&b, ", so new runs use version %d again.\n\n", item.Old.Version)
	for _, side := range []api.AgentRolloutSide{item.New, item.Old} {
		fmt.Fprintf(&b, "Version %d: %d of %d finished runs failed, %s model spend\n", side.Version, side.Failed, side.Finished, usd(side.ModelSpendMillicents))
		for _, score := range side.Scores {
			fmt.Fprintf(&b, "  %s: average %.2f of %d graded runs\n", score.Name, score.Average, score.Runs)
		}
	}
	if item.App != "" {
		fmt.Fprintf(&b, "\nThe release of the app %s stays live; only the agent went back.", item.App)
	}
	fmt.Fprintf(&b, " Change the agent and deploy to try again.\n\nCompare the versions:   gregale agent rollout get %s\n", item.Agent)
	fmt.Fprintf(&b, "Use the new one anyway: gregale agent rollout promote %s\n", item.Agent)
	return subject, b.String()
}

func usd(millicents int64) string {
	cents := millicents / api.MillicentsPerCent
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}
