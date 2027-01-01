// adr: 20261023115741 — the shared capability flag decider.
package capflags_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

func flagKey(t *testing.T, capability string) string {
	t.Helper()
	key, ok := platformflags.CapabilityFlag(capability)
	if !ok {
		t.Fatalf("capability %q has no flag", capability)
	}
	return key
}

func load(t *testing.T, set *platformflags.Set) *capflags.Decider {
	t.Helper()
	snapshot := func() *platformflags.Snapshot { return nil }
	if set != nil {
		snapshot = set.Snapshot
	}
	d, err := capflags.Load(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// child returns a sub-feature and its parent, both with a generated flag.
func child(t *testing.T) (string, string) {
	t.Helper()
	catalog, err := productcap.Load()
	if err != nil {
		t.Fatal(err)
	}
	generated := map[string]bool{}
	for _, spec := range platformflags.Catalog() {
		if spec.Generated {
			generated[spec.Capability] = true
		}
	}
	for _, capability := range catalog.Capabilities {
		if capability.Parent != "" && generated[capability.ID] && generated[capability.Parent] {
			return capability.ID, capability.Parent
		}
	}
	t.Fatal("catalog has no sub-feature with generated flags")
	return "", ""
}

func TestTierDefaultsDecideWithoutAnOperatorValue(t *testing.T) {
	for name, set := range map[string]*platformflags.Set{
		"no snapshot":     nil,
		"catalog default": platformflags.NewSet(nil),
	} {
		t.Run(name, func(t *testing.T) {
			d := load(t, set)
			subject := platformflags.Subject{AccountID: "acct-1"}
			if !d.Enabled("github-deploys", subject) {
				t.Error("GA github-deploys must be on by default")
			}
			if d.Enabled("application-messaging", subject) {
				t.Error("preview application-messaging must be off by default")
			}
			if !d.Released("application-messaging") {
				t.Error("a preview kill switch stays on, so allow rules can reveal it")
			}
			if !d.Enabled("scale-to-zero", subject) || !d.Enabled("not-a-capability", subject) {
				t.Error("always-on and unknown capabilities count as on")
			}
		})
	}
}

func TestAccountRuleRevealsAPreviewCapabilityForThatAccountOnly(t *testing.T) {
	on := true
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, "application-messaging"): {Enabled: true, Rules: []platformflags.Rule{{ID: "beta", Accounts: []string{"acct-1"}, Value: &on}}},
	})
	d := load(t, set)
	if !d.Enabled("application-messaging", platformflags.Subject{AccountID: "acct-1"}) {
		t.Error("the allowed account must get application-messaging")
	}
	if d.Enabled("application-messaging", platformflags.Subject{AccountID: "acct-2"}) {
		t.Error("another account must not get application-messaging")
	}
}

func TestSubFeatureFollowsItsParent(t *testing.T) {
	id, parent := child(t)
	subject := platformflags.Subject{AccountID: "acct-1"}
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, id):     {Enabled: true, Default: true},
		flagKey(t, parent): {Enabled: true, Default: true},
	})
	d := load(t, set)
	if !d.Enabled(id, subject) || !d.Released(id) {
		t.Fatalf("%s with %s on must be on", id, parent)
	}

	set = platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, id):     {Enabled: true, Default: true},
		flagKey(t, parent): {Enabled: false},
	})
	d = load(t, set)
	if d.Enabled(id, subject) || d.Released(id) {
		t.Fatalf("%s must be off while its parent %s is off", id, parent)
	}
}

func TestKillSwitchOffIsNotReleased(t *testing.T) {
	set := platformflags.NewSet(map[string]platformflags.Definition{flagKey(t, "github-deploys"): {Enabled: false, Default: true}})
	d := load(t, set)
	if d.Released("github-deploys") || d.Enabled("github-deploys", platformflags.Subject{AccountID: "acct-1"}) {
		t.Fatal("a capability with its kill switch off is off for everyone")
	}
}

func TestReleasedByDefaultIgnoresAccountRules(t *testing.T) {
	on := true
	id, parent := child(t)
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, "application-messaging"): {Enabled: true, Rules: []platformflags.Rule{{ID: "beta", Accounts: []string{"acct-1"}, Value: &on}}},
		flagKey(t, "github-deploys"):        {Enabled: true, Default: true},
		flagKey(t, id):                      {Enabled: true, Default: true},
		flagKey(t, parent):                  {Enabled: true, Default: false},
	})
	d := load(t, set)
	if d.ReleasedByDefault("application-messaging") || !d.ReleasedByDefault("github-deploys") || d.ReleasedByDefault(id) {
		t.Fatal("released by default means kill switch and default on, for the capability and its ancestors")
	}
	if !load(t, nil).ReleasedByDefault("crons") || load(t, nil).ReleasedByDefault("application-messaging") {
		t.Fatal("without a snapshot, tier defaults decide")
	}
}

func TestEveryAccountRequiresAllAncestorsWithoutNarrowingRules(t *testing.T) {
	if !load(t, nil).EveryAccount("workflows") || load(t, nil).EveryAccount("gregale-commit") {
		t.Fatal("tier defaults should decide when no flag is configured")
	}
	id, parent := child(t)
	deny := false
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, id):     {Enabled: true, Default: true},
		flagKey(t, parent): {Enabled: true, Default: true, Rules: []platformflags.Rule{{ID: "deny", Accounts: []string{"acct-1"}, Value: &deny}}},
	})
	if load(t, set).EveryAccount(id) {
		t.Fatal("a parent rule can exclude an account even when the default is on")
	}
}

func TestNilDeciderAllowsEverything(t *testing.T) {
	var d *capflags.Decider
	if !d.Enabled("application-messaging", platformflags.Subject{}) || !d.Released("application-messaging") || d.Known("application-messaging") {
		t.Fatal("a nil decider allows every capability and knows none")
	}
}

func TestBootstrapReleaseAll(t *testing.T) {
	if got := capflags.Bootstrap(func(string) string { return "" }); got != nil {
		t.Fatalf("Bootstrap without %s = %d flags, want none", capflags.ReleaseAllEnv, len(got))
	}
	seeded := capflags.Bootstrap(func(key string) string {
		if key == capflags.ReleaseAllEnv {
			return "1"
		}
		return ""
	})
	d := load(t, platformflags.NewSet(seeded))
	for _, capability := range []string{"application-messaging", "github-deploys"} {
		if !d.Enabled(capability, platformflags.Subject{AccountID: "acct-1"}) {
			t.Errorf("%s must be on with %s=1", capability, capflags.ReleaseAllEnv)
		}
	}
	for _, spec := range platformflags.Catalog() {
		if _, ok := seeded[spec.Key]; ok && !spec.Generated {
			t.Errorf("release-all seeded hand-written flag %s; its own bootstrap decides", spec.Key)
		}
	}
}

func TestEnabledByRuleCountsOnlyARuleOrOptIn(t *testing.T) {
	on := true
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, "managed-postgres"): {Enabled: true, Default: true, Rules: []platformflags.Rule{{ID: "owner", Accounts: []string{"acct-1"}, Value: &on}}},
	})
	d := load(t, set)
	if !d.EnabledByRule("managed-postgres", platformflags.Subject{AccountID: "acct-1"}) {
		t.Error("the account the rule names is enabled by the rule")
	}
	if !d.Enabled("managed-postgres", platformflags.Subject{AccountID: "acct-2"}) || d.EnabledByRule("managed-postgres", platformflags.Subject{AccountID: "acct-2"}) {
		t.Error("an account only the default enables is not enabled by a rule")
	}
	if load(t, nil).EnabledByRule("managed-postgres", platformflags.Subject{AccountID: "acct-1"}) {
		t.Error("the catalog tier default is not a rule")
	}
	var nilDecider *capflags.Decider
	if nilDecider.EnabledByRule("managed-postgres", platformflags.Subject{AccountID: "acct-1"}) {
		t.Error("a nil decider names no account")
	}
}

// interactive-app-sessions inherits app-tasks' flag: an account the app_tasks
// rule admits gets it with no rule of its own, and nobody else does.
func TestInheritingSubFeatureHasNoFlagAndFollowsItsParent(t *testing.T) {
	if _, ok := platformflags.CapabilityFlag("interactive-app-sessions"); ok {
		t.Fatal("interactive-app-sessions must not have a flag of its own")
	}
	on := true
	set := platformflags.NewSet(map[string]platformflags.Definition{
		flagKey(t, "app-tasks"): {Enabled: true, Rules: []platformflags.Rule{{ID: "beta", Accounts: []string{"acct-1"}, Value: &on}}},
	})
	d := load(t, set)
	if !d.Enabled("interactive-app-sessions", platformflags.Subject{AccountID: "acct-1"}) {
		t.Error("an account app_tasks admits must get interactive-app-sessions")
	}
	if d.Enabled("interactive-app-sessions", platformflags.Subject{AccountID: "acct-2"}) {
		t.Error("an account app_tasks does not admit must not get interactive-app-sessions")
	}
}
