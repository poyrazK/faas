// adr: 20261223224611
package apidserver

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/apid/secretrotation"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
)

// runtimeConfigSandboxJobFailureEmail turns on the email an account gets when a
// saved sandbox job starts to fail on a push branch or on its schedule.
const runtimeConfigSandboxJobFailureEmail = "sandbox_job_failure_email_enabled"

func (s *server) sandboxJobFailureMail() *sandboxes.JobFailureMail {
	return &sandboxes.JobFailureMail{
		Enabled: func() bool { return s.mailer != nil && s.runtimeBool(runtimeConfigSandboxJobFailureEmail, false) },
		Send:    s.mailSandboxJobFailure,
		JobURL:  githubd.DashboardSandboxJobURL,
	}
}

// mailSandboxJobFailure mails the account, or the owners of the organization
// whose account it is, and returns how many addresses there were.
func (s *server) mailSandboxJobFailure(ctx context.Context, accountID, key, subject, body string) (int, error) {
	recipients, _, err := secretrotation.OwnerRecipients(ctx, s.store, accountID)
	if err != nil {
		return 0, err
	}
	sent, failed := 0, error(nil)
	for _, id := range recipients {
		acct, err := s.store.AccountByID(ctx, id)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		if !digestMailAccountAvailable(acct) || !acct.EmailVerified() {
			continue
		}
		err = s.sendClaimedDigest(ctx, Message{To: []string{acct.Email}, Subject: subject, TextBody: body,
			MessageID: digestMailKey("sandbox_job_failure", key, acct.ID)}, func(context.Context) error { return nil })
		if err != nil {
			failed = errors.Join(failed, err)
			continue
		}
		sent++
	}
	return sent, failed
}
