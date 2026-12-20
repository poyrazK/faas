package flags

import (
	"slices"
	"strings"
	"testing"
)

// ADR-20261217171317 §1: gregale.tenant_plan takes in/not_in over plan
// names or "-", and TenantPlanPlans lists the names a config needs.
func TestTenantPlanConditions(t *testing.T) {
	cfg := func(op string, values ...string) Config {
		return Config{Flags: []Flag{{Key: "plan-tools", Enabled: true, Default: false, Seed: "seed-plan", Rules: []Rule{{ID: "r1", Value: true,
			Attributes: []Condition{{Attribute: AttributeTenantPlan, Op: op, Values: values}}}}}}}
	}
	for _, c := range []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"plan names", cfg(OpIn, "pro", "scale-2"), ""},
		{"none marker", cfg(OpNotIn, "-"), ""},
		{"ends_with refused", cfg(OpEndsWith, "pro"), "takes in or not_in"},
		{"upper case refused", cfg(OpIn, "Pro"), "tenant plan names"},
		{"leading dash refused", cfg(OpIn, "-pro"), "tenant plan names"},
	} {
		err := Validate(c.cfg)
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v; want %q", c.name, err, c.wantErr)
		}
	}
	two := cfg(OpIn, "scale", "-", "pro")
	two.Flags = append(two.Flags, cfg(OpNotIn, "pro", "free").Flags[0])
	two.Flags[1].Key = "other"
	if got := TenantPlanPlans(two); !slices.Equal(got, []string{"free", "pro", "scale"}) {
		t.Fatalf("TenantPlanPlans = %v", got)
	}
	if !ValidAttributeName(AttributeTenantPlan) {
		t.Fatal("gregale.tenant_plan is not a valid attribute name")
	}
}
