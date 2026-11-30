package mail

import (
	"fmt"
	"strings"
)

// IdleSavingApp is one app in the weekly idle-savings email
// (ADR-20261107122928 amendment 10). A zero GB-hours figure leaves that
// saving out.
type IdleSavingApp struct {
	Slug string
	// SleepGBHours is what the app would bill less a week by sleeping while
	// idle; SleepFix says what keeps it awake and what to change.
	SleepGBHours float64
	SleepFix     string
	// RAMGBHours is what it would bill less a week at a smaller ram_mb;
	// RAMAdvice names the measured peak and the suggested size.
	RAMGBHours float64
	RAMAdvice  string
}

// IdleSavingDigestBody renders the weekly idle-savings email: each app's
// saving with its cause and fix. unsubscribeURL turns the email off.
func IdleSavingDigestBody(apps []IdleSavingApp, unsubscribeURL string) (subject, body string) {
	var lines []string
	for _, app := range apps {
		if app.SleepGBHours > 0 {
			lines = append(lines, fmt.Sprintf("- %s: about %.1f GB-hours a week awake while idle. %s", app.Slug, app.SleepGBHours, app.SleepFix))
		}
		if app.RAMGBHours > 0 {
			lines = append(lines, fmt.Sprintf("- %s: about %.1f GB-hours a week from RAM it does not use. %s Set ram_mb in gregale.yaml and deploy.", app.Slug, app.RAMGBHours, app.RAMAdvice))
		}
	}
	if len(apps) == 1 {
		subject = fmt.Sprintf("Your app %s could bill less", apps[0].Slug)
	} else {
		subject = fmt.Sprintf("%d of your apps could bill less", len(apps))
	}
	body = fmt.Sprintf(`Hi,

At the rate of the last day, these apps would bill less every week:

%s

A running app bills its ram_mb plus 8 MB for every second it is awake, against your plan's included GB-hours. An app that is not serving requests sleeps and bills nothing, unless something keeps it awake.

See what keeps an app awake and its memory peak: gregale debug status <app>
Get an alert instead: gregale alert preset enable never_sleeps --app <app> (or ram_oversized)
Docs: https://gregale.dev/docs/alerts#idle-savings

You get this email at most once a week, only when an app would save 1 GB-hour or more a week.
Stop these emails: %s
`, strings.Join(lines, "\n"), unsubscribeURL)
	return subject, body
}
