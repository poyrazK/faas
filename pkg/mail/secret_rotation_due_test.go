// adr: 20261205144951
package mail_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/mail"
)

func TestSecretRotationDueBodyV1(t *testing.T) {
	items := []mail.SecretRotationDueItem{
		{Kind: "app", Target: "api", Where: "production", Key: "STRIPE_KEY", Overdue: true, OverdueDays: 1, DueDate: "2026-12-04"},
		{Kind: "project_environment", Target: "shop", Where: "staging", Key: "DB_PASSWORD", DueDate: "2026-12-09"},
	}
	subject, body, ok := mail.SecretRotationDueBodyV1("one@example.net", mail.SecretRotationDueDigest{Org: "acme", Overdue: 1, DueSoon: 4, Items: items})
	if !ok {
		t.Fatal("valid digest refused")
	}
	for _, want := range []string{
		"- STRIPE_KEY in app api (production): overdue by 1 day\n",
		"- DB_PASSWORD in project shop, environment staging: due 2026-12-09\n",
		"- and 3 more\n",
		"the Gregale organization acme",
		"gregale secrets audit --org acme",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if subject != "1 secret overdue for rotation, 4 due soon" {
		t.Errorf("subject = %q", subject)
	}
	if subject, _, _ := mail.SecretRotationDueBodyV1("", mail.SecretRotationDueDigest{DueSoon: 1, Items: items[1:]}); subject != "1 secret due for rotation this week" {
		t.Errorf("due-soon subject = %q", subject)
	}

	for name, d := range map[string]mail.SecretRotationDueDigest{
		"nothing due":         {Items: items},
		"no items":            {Overdue: 1},
		"more items than due": {Overdue: 1, Items: items},
		"bad org":             {Org: "Acme Corp", Overdue: 2, Items: items},
		"key with markup":     {Overdue: 1, Items: []mail.SecretRotationDueItem{{Kind: "group", Target: "g", Key: "<a href>", Overdue: true, OverdueDays: 1, DueDate: "2026-12-01"}}},
		"group with scope":    {Overdue: 1, Items: []mail.SecretRotationDueItem{{Kind: "group", Target: "g", Where: "x", Key: "K", Overdue: true, DueDate: "2026-12-01"}}},
		"unknown kind":        {DueSoon: 1, Items: []mail.SecretRotationDueItem{{Kind: "user", Target: "g", Key: "K", DueDate: "2026-12-01"}}},
		"days without late":   {DueSoon: 1, Items: []mail.SecretRotationDueItem{{Kind: "group", Target: "g", Key: "K", OverdueDays: 2, DueDate: "2026-12-01"}}},
	} {
		if _, _, ok := mail.SecretRotationDueBodyV1("one@example.net", d); ok {
			t.Errorf("%s: rendered", name)
		}
	}
}
