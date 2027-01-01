// Package sandboxprofilenotify emails the owner of saved browser and
// desktop profiles that are about to be deleted because nobody uses them
// (ADR-20261128180713 §2 amendment 1). agentd starts each profile's notice
// period and deletes it when that ends; meterd runs this notifier. An
// organization's profiles are its owners' and admins' to keep.
package sandboxprofilenotify

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Notices is the notice queue; *agentstore.Store implements it.
type Notices interface {
	ClaimProfileExpiryNotices(ctx context.Context, owners int, digest, lease time.Duration) ([]agentstore.ProfileExpiryNotice, error)
	FinishProfileExpiryNotices(ctx context.Context, ids []string, sent bool) error
}

// People finds who to email; state.Store implements it.
type People interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	OrgByID(ctx context.Context, id string) (state.Org, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]state.OrgMembership, error)
}

// Mailer sends one plain-text email; idempotencyKey lets the provider drop
// a retried duplicate.
type Mailer interface {
	SendEmail(ctx context.Context, to, subject, body, idempotencyKey string) error
}

// Outcomes reported to Outcome, one per owner.
const (
	OutcomeSent    = "sent"
	OutcomeSkipped = "skipped"
	OutcomeFailed  = "failed"
)

const (
	ownersPerPass = 50
	// digest spaces an owner's emails: profiles reach their notice at
	// different minutes, and one email a day lists them all.
	digest = 20 * time.Hour
	// lease is also the retry delay of an email that could not be sent. The
	// notice period bounds the retries.
	lease = time.Hour
	// maxListed bounds the profiles one email names.
	maxListed = 20
	// Interval is how often Run looks for due notices.
	Interval = 5 * time.Minute
)

// Notifier sends the emails.
type Notifier struct {
	Notices Notices
	People  People
	Mail    Mailer
	Log     *slog.Logger
	// Outcome, when set, counts each owner's outcome.
	Outcome func(outcome string)
}

// Run sends due notices every Interval until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		if err := n.RunOnce(ctx); err != nil && ctx.Err() == nil {
			n.log().Warn("sandbox profile expiry: tick failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// RunOnce sends one email per owner for the notices due now.
func (n *Notifier) RunOnce(ctx context.Context) error {
	due, err := n.Notices.ClaimProfileExpiryNotices(ctx, ownersPerPass, digest, lease)
	if err != nil {
		return err
	}
	byOwner := map[string][]agentstore.ProfileExpiryNotice{}
	var owners, stale []string
	for _, p := range due {
		if !p.Current {
			stale = append(stale, p.ID)
			continue
		}
		if byOwner[p.OwnerID] == nil {
			owners = append(owners, p.OwnerID)
		}
		byOwner[p.OwnerID] = append(byOwner[p.OwnerID], p)
	}
	errs := []error{n.Notices.FinishProfileExpiryNotices(ctx, stale, false)}
	for _, id := range owners {
		outcome, err := n.deliver(ctx, byOwner[id])
		if err != nil {
			errs = append(errs, fmt.Errorf("owner %s: %w", id, err))
		}
		if n.Outcome != nil {
			n.Outcome(outcome)
		}
	}
	return errors.Join(errs...)
}

// deliver emails one owner. A failure leaves the claim to run out, so the
// notices are due again after lease.
func (n *Notifier) deliver(ctx context.Context, profiles []agentstore.ProfileExpiryNotice) (string, error) {
	slices.SortFunc(profiles, func(a, b agentstore.ProfileExpiryNotice) int {
		if c := a.ExpiresAt.Compare(b.ExpiresAt); c != 0 {
			return c
		}
		return strings.Compare(a.Kind+"/"+a.Name, b.Kind+"/"+b.Name)
	})
	ids := make([]string, 0, len(profiles))
	for _, p := range profiles {
		ids = append(ids, p.ID)
	}
	recipients, org, err := n.recipients(ctx, profiles[0])
	if err != nil {
		return OutcomeFailed, err
	}
	if len(recipients) == 0 {
		if err := n.Notices.FinishProfileExpiryNotices(ctx, ids, false); err != nil {
			return OutcomeFailed, err
		}
		return OutcomeSkipped, nil
	}
	subject, body := Message(profiles, org)
	for _, r := range recipients {
		if err := n.Mail.SendEmail(ctx, r.Email, subject, body, idempotencyKey(profiles, r.ID)); err != nil {
			return OutcomeFailed, fmt.Errorf("send: %w", err)
		}
	}
	if err := n.Notices.FinishProfileExpiryNotices(ctx, ids, true); err != nil {
		return OutcomeFailed, err
	}
	return OutcomeSent, nil
}

// recipients are the account, or its organization's owners and admins, with
// a verified email. org is empty for an account's own profiles.
func (n *Notifier) recipients(ctx context.Context, p agentstore.ProfileExpiryNotice) (to []state.Account, org string, err error) {
	ids := []string{p.OwnerID}
	if p.OrgOwned {
		o, err := n.People.OrgByID(ctx, p.OwnerID)
		if errors.Is(err, state.ErrNotFound) {
			return nil, "", nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("read organization: %w", err)
		}
		org = o.Slug
		members, err := n.People.ListOrgMembers(ctx, p.OwnerID)
		if err != nil {
			return nil, "", fmt.Errorf("list members: %w", err)
		}
		ids = ids[:0]
		for _, m := range members {
			if m.RemovedAt == nil && (m.Role == state.OrgRoleOwner || m.Role == state.OrgRoleAdmin) {
				ids = append(ids, m.AccountID)
			}
		}
	}
	for _, id := range ids {
		acct, err := n.People.AccountByID(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("read account: %w", err)
		}
		if acct.Email != "" && acct.EmailVerified() {
			to = append(to, acct)
		}
	}
	return to, org, nil
}

// Message is the email: which profiles, when each is deleted, and how to
// keep it. profiles are sorted by ExpiresAt.
func Message(profiles []agentstore.ProfileExpiryNotice, org string) (subject, body string) {
	what, pronoun := "A saved sandbox profile", "it"
	if len(profiles) > 1 {
		pronoun = "them"
		what = fmt.Sprintf("%d saved sandbox profiles", len(profiles))
	}
	owner, orgFlag := "your Gregale account", ""
	if org != "" {
		owner, orgFlag = "your Gregale organization "+org, " --org "+org
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s in %s will be deleted because nobody has used %s recently. ", what, owner, pronoun)
	b.WriteString("A profile keeps a browser's or desktop's sign-ins between sandbox sessions; once deleted it cannot be brought back.\n\n")
	browser, desktop := "", ""
	for i, p := range profiles {
		if p.Kind == agentstore.ProfileKindDesktop {
			desktop = cmp.Or(desktop, p.Name)
		} else {
			browser = cmp.Or(browser, p.Name)
		}
		if i < maxListed {
			fmt.Fprintf(&b, "  %s (%s): last used %s, deleted after %s\n", p.Name, p.Kind,
				p.LastUsedAt.UTC().Format(time.DateOnly), p.ExpiresAt.UTC().Format("2006-01-02 15:04 MST"))
		}
	}
	if len(profiles) > maxListed {
		fmt.Fprintf(&b, "  and %d more\n", len(profiles)-maxListed)
	}
	if api.SandboxBrowserProfilesMax[api.Plan(profiles[0].OwnerPlan).PlanIndex()] == 0 {
		b.WriteString("\nThe current plan does not include saved profiles. To keep these, upgrade the plan and start a session with each one.\n")
	} else {
		b.WriteString("\nTo keep one, start a session with it before that time:\n\n")
		if browser != "" {
			fmt.Fprintf(&b, "  gregale sandbox session create --browser --profile %s", browser)
			if org != "" {
				fmt.Fprintf(&b, " --profile-org %s", org)
			}
			b.WriteString("\n")
		}
		if desktop != "" {
			fmt.Fprintf(&b, "  POST /v1/sandboxes with \"desktop_profile\": {\"name\": %q}\n", desktop)
		}
	}
	b.WriteString("\nTo see them all:\n\n")
	if browser != "" {
		fmt.Fprintf(&b, "  gregale sandbox browser profiles list%s\n", orgFlag)
	}
	if desktop != "" {
		b.WriteString("  gregale sandbox desktop profiles list\n")
	}
	b.WriteString("\nIf you no longer need them, you don't have to do anything.\n")
	return what + " will be deleted soon", b.String()
}

// idempotencyKey is stable for a retry of the same email.
func idempotencyKey(profiles []agentstore.ProfileExpiryNotice, recipient string) string {
	h := sha256.New()
	for _, p := range profiles {
		_, _ = fmt.Fprintf(h, "%s@%d\n", p.ID, p.NoticeAt.Unix())
	}
	return "sandbox-profile-expiry-" + recipient + "-" + hex.EncodeToString(h.Sum(nil)[:12])
}

func (n *Notifier) log() *slog.Logger {
	if n.Log != nil {
		return n.Log
	}
	return slog.Default()
}
