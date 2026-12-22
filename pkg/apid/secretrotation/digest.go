// adr: 20261205144951
package secretrotation

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/state"
)

// DigestNotice is one owner's weekly digest (ADR-20261205144951 §5), as the
// sweep hands it to the mail outbox for each recipient.
type DigestNotice struct {
	OwnerAccountID string
	WeekStart      time.Time
	Digest         mail.SecretRotationDueDigest
	RecordedAt     time.Time
}

// Digest is the weekly digest sweep. Each pass, while Enabled, it evaluates
// every owner with a rotation policy and hands a digest of its overdue and
// due-soon keys to Notify once per recipient: the account itself, or every
// owner of an organization. Notify records the digest per owner, recipient
// and week, so a second pass or a second apid never mails it twice; the
// sweep also remembers which owners it finished this week to skip them.
type Digest struct {
	Store   state.Store
	Enabled func() bool
	Notify  func(ctx context.Context, recipientAccountID string, notice DigestNotice) error
	Log     *slog.Logger
	Now     func() time.Time

	week time.Time
	done map[string]bool
}

// digestOwnerPage is how many owners one store read returns.
const digestOwnerPage = 500

// WeekStart is the Monday 00:00 UTC that starts t's ISO week.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return day.AddDate(0, 0, -((int(day.Weekday()) + 6) % 7))
}

// Run makes a pass at start and then every interval until ctx ends.
func (d *Digest) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := d.Pass(ctx); err != nil && ctx.Err() == nil && d.Log != nil {
			d.Log.Error("secret rotation digest pass failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Pass mails this week's digests that are not mailed yet. A failure for one
// owner is logged and retried next pass; it does not stop the others.
func (d *Digest) Pass(ctx context.Context) error {
	if d.Enabled == nil || !d.Enabled() || d.Notify == nil {
		return nil
	}
	lister, ok := d.Store.(state.SecretRotationPolicyOwnerLister)
	if !ok {
		return nil
	}
	now := time.Now().UTC()
	if d.Now != nil {
		now = d.Now().UTC()
	}
	if week := WeekStart(now); !week.Equal(d.week) || d.done == nil {
		d.week, d.done = week, map[string]bool{}
	}
	after := ""
	for {
		owners, err := lister.ListSecretRotationPolicyOwners(ctx, after, digestOwnerPage)
		if err != nil {
			return err
		}
		for _, owner := range owners {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.done[owner] {
				continue
			}
			if err := d.owner(ctx, owner, now); err != nil {
				if d.Log != nil {
					d.Log.Warn("secret rotation digest failed for an owner", "owner", owner, "err", err)
				}
				continue
			}
			d.done[owner] = true
		}
		if len(owners) < digestOwnerPage {
			return nil
		}
		after = owners[len(owners)-1]
	}
}

func (d *Digest) owner(ctx context.Context, owner string, now time.Time) error {
	items, truncated, err := Evaluate(ctx, d.Store, owner, now, nil)
	if err != nil {
		return err
	}
	if truncated && d.Log != nil {
		d.Log.Warn("secret rotation digest: owner has more app secrets than a report reads; later keys are left out",
			"owner_account_id", owner, "max", api.SecretRotationReportAppSecretsMax)
	}
	digest, ok := BuildDigest(items)
	if !ok {
		return nil
	}
	recipients, org, err := d.recipients(ctx, owner)
	if err != nil {
		return err
	}
	digest.Org = org
	notice := DigestNotice{OwnerAccountID: owner, WeekStart: d.week, Digest: digest, RecordedAt: now}
	var failed error
	for _, recipient := range recipients {
		if err := d.Notify(ctx, recipient, notice); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

// recipients is who gets owner's digest.
func (d *Digest) recipients(ctx context.Context, owner string) ([]string, string, error) {
	return OwnerRecipients(ctx, d.Store, owner)
}

// OwnerRecipients is who gets an owner's account mail: the owners of the
// organization whose resource account owner is, or else the account itself,
// with the organization's slug. A deleting organization has none.
func OwnerRecipients(ctx context.Context, store state.Store, owner string) ([]string, string, error) {
	org, err := store.OrgByID(ctx, owner)
	if errors.Is(err, state.ErrNotFound) || err == nil && org.Personal {
		return []string{owner}, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if org.DeletedPending || org.Status == state.OrgStatusDeletedPending {
		return nil, "", nil
	}
	members, err := store.ListOrgMembers(ctx, org.ID)
	if err != nil {
		return nil, "", err
	}
	out := make([]string, 0, 2)
	for _, m := range members {
		if m.Role == state.OrgRoleOwner && m.RemovedAt == nil {
			out = append(out, m.AccountID)
		}
	}
	return out, org.Slug, nil
}

// BuildDigest is the digest of a report's items: the overdue and due-soon
// keys, overdue first, at most api.SecretRotationDigestItemsMax named. It is
// false when nothing is due.
func BuildDigest(items []api.SecretRotationItem) (mail.SecretRotationDueDigest, bool) {
	var d mail.SecretRotationDueDigest
	var overdue, soon []mail.SecretRotationDueItem
	for _, it := range items {
		if it.Status != api.SecretRotationStatusOverdue && it.Status != api.SecretRotationStatusDueSoon {
			continue
		}
		entry := mail.SecretRotationDueItem{Kind: it.Kind, Key: it.Key, DueDate: dueDate(it.DueAt)}
		switch it.Kind {
		case api.SecretRotationKindApp:
			entry.Target, entry.Where = it.App, it.Scope
		case api.SecretRotationKindGroup:
			entry.Target = it.Group
		default:
			entry.Target, entry.Where = it.Project, it.Environment
		}
		if it.Status == api.SecretRotationStatusOverdue {
			entry.Overdue, entry.OverdueDays = true, it.OverdueDays
			d.Overdue++
		} else {
			d.DueSoon++
		}
		if !mail.ValidSecretRotationDueItem(entry) {
			continue // counted, but not nameable in an email
		}
		if entry.Overdue {
			overdue = append(overdue, entry)
		} else {
			soon = append(soon, entry)
		}
	}
	d.Items = append(overdue, soon...)
	if len(d.Items) > api.SecretRotationDigestItemsMax {
		d.Items = d.Items[:api.SecretRotationDigestItemsMax]
	}
	return d, len(d.Items) > 0
}

func dueDate(dueAt string) string {
	if t, err := time.Parse(time.RFC3339, dueAt); err == nil {
		return t.UTC().Format(time.DateOnly)
	}
	if len(dueAt) >= 10 {
		return dueAt[:10]
	}
	return dueAt
}
