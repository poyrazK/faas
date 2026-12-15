package mail

import (
	"fmt"
	"regexp"
	"strings"
)

// Secret rotation digests (ADR-20261205144951 §5): once a week, the keys
// whose rotation policy says they are overdue or due soon.

// SecretRotationDueItem is one key the digest names. Kind is app, group or
// project_environment; Target is the app slug, the group name or the project
// slug; Where is the app's scope or the project's environment.
type SecretRotationDueItem struct {
	Kind        string `json:"k"`
	Target      string `json:"t"`
	Where       string `json:"w,omitempty"`
	Key         string `json:"n"`
	Overdue     bool   `json:"o,omitempty"`
	OverdueDays int    `json:"d,omitempty"`
	// DueDate is the due date, YYYY-MM-DD in UTC.
	DueDate string `json:"u"`
}

// SecretRotationDueDigest is the frozen snapshot one digest email reports.
// Org is the organization's slug, empty for a personal account. Overdue and
// DueSoon count every key due; Items names at most the digest's maximum,
// overdue keys first.
type SecretRotationDueDigest struct {
	Org     string
	Overdue int
	DueSoon int
	Items   []SecretRotationDueItem
}

var (
	secretRotationDueName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	secretRotationDueKey  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,127}$`)
	secretRotationDueDate = regexp.MustCompile(`^20[0-9]{2}-[01][0-9]-[0-3][0-9]$`)
)

// secretRotationDueItemsMax bounds what a sealed payload can carry; the
// producer names at most api.SecretRotationDigestItemsMax.
const secretRotationDueItemsMax = 50

// ValidSecretRotationDueItem reports whether an item can be named in a
// digest: plain names and keys only, so customer text stays inert.
func ValidSecretRotationDueItem(it SecretRotationDueItem) bool {
	if !secretRotationDueName.MatchString(it.Target) || !secretRotationDueKey.MatchString(it.Key) || !secretRotationDueDate.MatchString(it.DueDate) ||
		it.OverdueDays < 0 || (!it.Overdue && it.OverdueDays != 0) {
		return false
	}
	switch it.Kind {
	case "app", "project_environment":
		return secretRotationDueName.MatchString(it.Where)
	case "group":
		return it.Where == ""
	}
	return false
}

func secretRotationDueLine(it SecretRotationDueItem) string {
	var where string
	switch it.Kind {
	case "app":
		where = fmt.Sprintf("app %s (%s)", it.Target, it.Where)
	case "group":
		where = "secret group " + it.Target
	default:
		where = fmt.Sprintf("project %s, environment %s", it.Target, it.Where)
	}
	status := "due " + it.DueDate
	if it.Overdue {
		status = fmt.Sprintf("overdue by %d day%s", it.OverdueDays, plural(it.OverdueDays))
	}
	return fmt.Sprintf("- %s in %s: %s", it.Key, where, status)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// SecretRotationDueBodyV1 renders one digest email. It names keys, never a
// value.
func SecretRotationDueBodyV1(email string, d SecretRotationDueDigest) (subject, body string, ok bool) {
	total := d.Overdue + d.DueSoon
	if (d.Org != "" && !secretRotationDueName.MatchString(d.Org)) || d.Overdue < 0 || d.DueSoon < 0 || total < 1 ||
		len(d.Items) < 1 || len(d.Items) > secretRotationDueItemsMax || len(d.Items) > total {
		return "", "", false
	}
	lines := make([]string, 0, len(d.Items))
	for _, it := range d.Items {
		if !ValidSecretRotationDueItem(it) {
			return "", "", false
		}
		lines = append(lines, secretRotationDueLine(it))
	}
	if more := total - len(d.Items); more > 0 {
		lines = append(lines, fmt.Sprintf("- and %d more", more))
	}
	owner, audit := "your Gregale account", "gregale secrets audit"
	if d.Org != "" {
		owner, audit = "the Gregale organization "+d.Org, "gregale secrets audit --org "+d.Org
	}
	switch {
	case d.Overdue > 0 && d.DueSoon > 0:
		subject = fmt.Sprintf("%d secret%s overdue for rotation, %d due soon", d.Overdue, plural(d.Overdue), d.DueSoon)
	case d.Overdue > 0:
		subject = fmt.Sprintf("%d secret%s overdue for rotation", d.Overdue, plural(d.Overdue))
	default:
		subject = fmt.Sprintf("%d secret%s due for rotation this week", d.DueSoon, plural(d.DueSoon))
	}
	body = fmt.Sprintf(`Hi,

This is about the secrets of %s (%s).
Their rotation policies say these keys are overdue or due within a week:

%s

Rotating a key means setting a new value: the schedule restarts when the value changes. See every key with a policy and its due date with %s, and change a schedule with gregale secrets rotation set.

You get this at most once a week, and only when a key is overdue or due soon.

— Gregale
`, owner, safeRecipient(email), strings.Join(lines, "\n"), audit)
	return subject, body, true
}
