package main_test

import (
	"slices"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// ADR-20261210122852 amendment 2: the customer basics flag rules need stay
// discoverable while the rest of `api tenant` and `api consumer` is hidden.
func TestFlagCustomerVerbsStayDiscoverable(t *testing.T) {
	// What apid lists while both internal capabilities are off: each with its
	// sub-features (customer-360 and customer-outreach sit under platform-tenants).
	monetizationHidden := []string{"api-consumers", "platform-tenants", "customer-360", "customer-outreach", "api-monetization"}
	for command, want := range map[string][]string{
		"consumers":        {"list", "create", "info", "revoke", "keys", "key-create", "key-revoke"},
		"platform-tenants": {"list", "add", "info", "link-consumer"},
	} {
		got := main.VerbsDiscoveredBy(command, monetizationHidden...)
		for _, verb := range want {
			if !slices.Contains(got, verb) {
				t.Errorf("%s verbs = %v, want %q kept", command, got, verb)
			}
		}
		for _, verb := range []string{"rate-card-create", "plan-create", "statements", "credentials-list"} {
			if slices.Contains(got, verb) {
				t.Errorf("%s verbs = %v, want hidden %q dropped", command, got, verb)
			}
		}
		if got := main.VerbsDiscoveredBy(command, append(monetizationHidden, "flag-customers")...); len(got) != 0 {
			t.Errorf("with flag-customers hidden too, %s verbs = %v, want the command hidden", command, got)
		}
	}
	examples := main.DiscoveredExamplesOf("consumers", monetizationHidden...)
	if !slices.ContainsFunc(examples, func(line string) bool { return strings.Contains(line, "api consumer create") }) {
		t.Errorf("consumers examples = %q, want the create example kept", examples)
	}
	for _, line := range examples {
		if strings.Contains(line, "rate-card") || strings.Contains(line, "plan create") {
			t.Errorf("consumers example %q runs a hidden verb", line)
		}
	}
}
