package sandboxproto

import (
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParsePrivateName(t *testing.T) {
	for name, want := range map[string]PrivateName{
		"billing.internal":                    {App: "billing", Environment: "default"},
		"billing.staging.internal":            {App: "billing", Environment: "staging"},
		"db.sandbox.internal":                 {Peer: "db"},
		"billing.connector.internal":          {App: "billing", Environment: "connector"},
		"orders-db.office.connector.internal": {Service: "orders-db", Connector: "office"},
	} {
		if got, err := ParsePrivateName(name); err != nil || got != want {
			t.Errorf("%s = %+v, %v", name, got, err)
		}
	}
	for _, name := range []string{"", ".internal", "a.b.c.internal", "a.b.c.connector.internal", "a.b.sandbox.internal", "A.office.connector.internal",
		"-a.office.connector.internal", "a..connector.internal", "a.office.connector.internal.", "example.com"} {
		if got, err := ParsePrivateName(name); err == nil {
			t.Errorf("%q parsed as %+v", name, got)
		}
	}
}

// Every name a session may be given fits one private_start.
func TestValidPrivateDomainsFitsTheMostNames(t *testing.T) {
	names := []string{api.SandboxPrivateGroupWildcard}
	for i := range api.SandboxPrivateAppsMax {
		names = append(names, fmt.Sprintf("app%d.internal", i))
	}
	for i := range api.SandboxPrivateServicesMax {
		names = append(names, api.SandboxConnectorHost(fmt.Sprintf("s%d", i), "office"))
	}
	if !validPrivateDomains(names) || validPrivateDomains(append(names, "one-more.internal")) {
		t.Error("the bound on names is wrong")
	}
}
