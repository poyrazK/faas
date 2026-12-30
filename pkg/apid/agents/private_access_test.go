package agents_test

// adr: 20261230130000 §1

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestCreateAgentPrivateAccess(t *testing.T) {
	for _, tc := range []struct {
		name, private string
		off           bool
		want          string // empty: stored
	}{
		{name: "stored", private: `{"apps":[{"app":"orders","environment":"production","read_only":true}]}`},
		{name: "switched off", private: `{"apps":[{"app":"orders"}]}`, off: true, want: "capability_policy.private is not available yet"},
		{name: "not an app", private: `{"apps":[{"app":"Orders!"}]}`, want: "capability_policy.private.apps[0].app"},
		{name: "connector that says nothing", private: `{"connectors":[{"connector":"office","services":["db"]}]}`, want: "must say read_only"},
		{name: "unknown field", private: `{"apps":[{"app":"orders","write":true}]}`, want: "write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeStore{}
			h := newHandler(store)
			h.PrivateEnabled = !tc.off
			w := serve(h.CreateAgent, api.PlanPro, http.MethodPost, "/v1/agents", createAgentBody(`,"capability_policy":{"private":`+tc.private+`}`), nil)
			if tc.want != "" {
				if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
					t.Fatalf("status %d: %s", w.Code, w.Body)
				}
				return
			}
			// Private access alone keeps the policy.
			if w.Code != http.StatusCreated || store.spec.CapabilityPolicy == nil ||
				!reflect.DeepEqual(store.spec.CapabilityPolicy.Private, &api.AgentPrivateAccess{Apps: []api.AgentPrivateApp{{App: "orders", ReadOnly: true}}}) {
				t.Fatalf("status %d: %s; stored %+v", w.Code, w.Body, store.spec.CapabilityPolicy)
			}
		})
	}
}
