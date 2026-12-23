package mail

import (
	"fmt"
	"regexp"
	"time"
)

// Secret sync failure notice (ADR-20261218082208 §6): one email when a sync
// is disabled or has been failing for 24 hours.

// SecretSyncFailingNotice is what one failure email reports. Kind is app,
// group or project_environment; Target is the app slug, the group name or
// the project slug; Where is the app's scope or the project's environment.
// Org is the organization's slug, empty for a personal account.
type SecretSyncFailingNotice struct {
	Org       string
	SyncID    string
	Provider  string // doppler or 1password
	Source    string // shown only when it is a plain reference
	Kind      string
	Target    string
	Where     string
	ErrorCode string
	Disabled  bool
	Since     time.Time
}

var (
	secretSyncFailingID     = regexp.MustCompile(`^[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}$`)
	secretSyncFailingSource = regexp.MustCompile(`^(doppler:[a-z0-9][a-z0-9_-]{0,63}/[a-z0-9][a-z0-9_-]{0,63}|op://[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}/[A-Za-z0-9][A-Za-z0-9 ._-]{0,63})$`)
)

var secretSyncFailingCauses = map[string]string{
	"provider_auth_failed":  "the provider refused the token",
	"provider_not_found":    "the token no longer sees the source",
	"provider_rate_limited": "the provider is rate limiting reads",
	"provider_unavailable":  "the provider could not be reached",
	"source_invalid":        "the source answered with nothing Gregale can sync",
	"target_limit":          "the source has more secrets than the target can hold",
}

func validSecretSyncFailingNotice(n SecretSyncFailingNotice) bool {
	if !secretSyncFailingID.MatchString(n.SyncID) || n.Since.IsZero() || (n.Org != "" && !secretRotationDueName.MatchString(n.Org)) {
		return false
	}
	if _, ok := secretSyncFailingCauses[n.ErrorCode]; !ok {
		return false
	}
	if n.Provider != "doppler" && n.Provider != "1password" {
		return false
	}
	switch n.Kind {
	case "app", "project_environment":
		return secretRotationDueName.MatchString(n.Target) && secretRotationDueName.MatchString(n.Where)
	case "group":
		return secretRotationDueName.MatchString(n.Target) && n.Where == ""
	}
	return false
}

// SecretSyncFailingBodyV1 renders one failure email. It names the sync and
// its target, never a value or token. A source reference that isn't plain
// (a 1Password title with other characters) is left out, so customer text
// stays inert.
func SecretSyncFailingBodyV1(email string, n SecretSyncFailingNotice) (subject, body string, ok bool) {
	if !validSecretSyncFailingNotice(n) {
		return "", "", false
	}
	provider := "Doppler"
	if n.Provider == "1password" {
		provider = "1Password"
	}
	source := "a " + provider + " source"
	if secretSyncFailingSource.MatchString(n.Source) {
		source = n.Source
	}
	var target string
	switch n.Kind {
	case "app":
		target = fmt.Sprintf("app %s (%s)", n.Target, n.Where)
	case "group":
		target = "secret group " + n.Target
	default:
		target = fmt.Sprintf("project %s, environment %s", n.Target, n.Where)
	}
	// An organization's sync is only reachable with --org.
	owner, orgFlag := "your Gregale account", ""
	if n.Org != "" {
		owner, orgFlag = "the Gregale organization "+n.Org, " --org "+n.Org
	}
	cause := secretSyncFailingCauses[n.ErrorCode]
	since := n.Since.UTC().Format("2006-01-02 15:04 UTC")
	state, fix := "has been failing since "+since, "Fix the cause at "+provider+", then apply it now with gregale env sync run "+n.SyncID+orgFlag+"."
	subject = "A secret sync from " + provider + " is failing"
	if n.Disabled {
		state = "is disabled"
		fix = "Give it a new token (read from stdin) with gregale env sync set-token " + n.SyncID + orgFlag + "; it runs again at once."
		subject = "A secret sync from " + provider + " is disabled"
	}
	if n.ErrorCode == "provider_auth_failed" && !n.Disabled {
		fix = "Check the token at " + provider + ", or give the sync a new one with gregale env sync set-token " + n.SyncID + orgFlag + "."
	}
	body = fmt.Sprintf(`Hi,

This is about the secrets of %s (%s).
The sync %s from %s into %s %s: %s (%s).

Nothing was changed: the target keeps its last good values. %s See every sync and its status with gregale env sync list%s.

You get this once per failure; a run that succeeds clears it.

— Gregale
`, owner, safeRecipient(email), n.SyncID, source, target, state, cause, n.ErrorCode, fix, orgFlag)
	return subject, body, true
}
