package authsettings_test

import (
	"reflect"
	"testing"

	"github.com/onebox-faas/faas/pkg/authsettings"
)

func TestTestUserSecrets(t *testing.T) {
	on, off, code, short := true, false, "424242", "12345"
	set, _, err := authsettings.Change{TestUsers: &on, TestCode: &code, TestApp: &off, TestScope: "staging"}.Secrets()
	if err != nil || !reflect.DeepEqual(set, map[string]string{"AUTH_TEST_USERS": "1", "AUTH_TEST_CODE": "424242", "AUTH_TEST_APP": "0", "AUTH_TEST_SCOPE": "staging"}) {
		t.Fatalf("set = %v, %v", set, err)
	}
	if set, _, err := (authsettings.Change{TestUsers: &off}).Secrets(); err != nil || !reflect.DeepEqual(set, map[string]string{"AUTH_TEST_USERS": "0"}) {
		t.Fatalf("off: %v, %v", set, err)
	}
	for _, bad := range []authsettings.Change{{TestUsers: &on}, {TestCode: &short}} {
		if _, _, err := bad.Secrets(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	for scope, want := range map[string]bool{"": true, "default": true, "production": true, "staging": false, "pr-12": false} {
		if authsettings.ProductionScope(scope) != want {
			t.Errorf("ProductionScope(%q) != %v", scope, want)
		}
	}
}
