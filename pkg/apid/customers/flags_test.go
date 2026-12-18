package customers_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/customers"
	"github.com/onebox-faas/faas/pkg/flags"
)

// ADR-20261217171317 §3: a Customer 360 flag is conditional when a rule up
// to the deciding one needs a subject or an attribute the customer alone
// does not supply.
func TestFlagConditional(t *testing.T) {
	plan := map[string]string{flags.AttributeTenantPlan: "pro"}
	planRule := flags.Rule{ID: "paid", Attributes: []flags.Condition{{Attribute: flags.AttributeTenantPlan, Op: flags.OpIn, Values: []string{"pro"}}}}
	appRule := flags.Rule{ID: "beta-users", Attributes: []flags.Condition{{Attribute: "app.role", Op: flags.OpIn, Values: []string{"beta"}}}}
	subjects := flags.Rule{ID: "pilots", Subjects: []string{"user-1"}}
	perUser := flags.Rule{ID: "half", RolloutUnit: "subject"}
	named := flags.Rule{ID: "named", Customers: []string{"c1"}}
	for _, c := range []struct {
		name  string
		rules []flags.Rule
		rule  string
		want  bool
	}{
		{"tenant plan is supplied", []flags.Rule{planRule}, "paid", false},
		{"deciding rule comes before a request rule", []flags.Rule{named, appRule}, "named", false},
		{"app attribute before the decision", []flags.Rule{appRule, named}, "named", true},
		{"subjects before the default", []flags.Rule{subjects}, "", true},
		{"per-user rollout decides", []flags.Rule{perUser}, "half", true},
		{"no request rules", []flags.Rule{named}, "", false},
	} {
		if got := customers.FlagConditional(flags.Flag{Key: "f", Rules: c.rules}, c.rule, plan); got != c.want {
			t.Errorf("%s: conditional = %v; want %v", c.name, got, c.want)
		}
	}
}
