package mail

import (
	"fmt"
	"time"
)

// Organization security notices (ADR 20261111130000). Changes to who
// controls an organization, and where it is billed, were recorded only in
// the in-app activity feed; these mails tell the owners and the member a
// change concerns.

// MaskEmail is maskEmail for callers composing a change description.
func MaskEmail(email string) string { return maskEmail(email) }

// OrgSecurityEventBody tells email that change happened in orgName.
func OrgSecurityEventBody(email, orgName, change string, at time.Time) (subject, body string) {
	org := oneLine(orgName)
	subject = fmt.Sprintf("Access to the Gregale organization %s changed", org)
	body = fmt.Sprintf(`Hi,

At %s, in the Gregale organization %s: %s.

You are receiving this as an owner of the organization or as the member it
concerns. If you did not expect it, sign in and review Organization →
Members and Activity, and contact support@gregale.dev.

— Gregale
`, mailTime(at), org, oneLine(change))
	return subject, body
}

// OrgBillingEmailChangedBody tells the previous billing address and the
// owners that invoices and billing sign-in links now go to newEmail.
// OrgInvitationBody invites email to an organization. link opens the
// invitation after signing in or signing up (ADR-20261129120000).
func OrgInvitationBody(orgName, inviter, role, link string, expires time.Time) (subject, body string) {
	org := oneLine(orgName)
	subject = fmt.Sprintf("You're invited to the Gregale organization %s", org)
	body = fmt.Sprintf(`Hi,

%s invited you to join the Gregale organization %s as %s.

Open this link and sign in with this email address to accept:

%s

No Gregale account yet? Sign up with this email address first, then open
the link again.

The invitation expires at %s. If you did not expect it, ignore this mail;
nothing happens unless you accept.

— Gregale
`, oneLine(inviter), org, oneLine(role), link, mailTime(expires))
	return subject, body
}

func OrgBillingEmailChangedBody(email, orgName, newEmail string, at time.Time) (subject, body string) {
	org := oneLine(orgName)
	subject = fmt.Sprintf("Billing email changed for the Gregale organization %s", org)
	body = fmt.Sprintf(`Hi,

At %s the billing email of the Gregale organization %s was changed to %s.
Invoices, receipts and billing portal sign-in links now go there.

If you did not expect this, sign in, check Organization → Billing, and
contact support@gregale.dev.

— Gregale
`, mailTime(at), org, maskEmail(newEmail))
	return subject, body
}
