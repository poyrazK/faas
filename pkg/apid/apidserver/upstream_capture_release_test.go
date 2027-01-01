package apidserver_test

// adr: 098 connection-aware execution

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

// The data-placement switch is node-wide. An env change records a database
// host, which meterd then dials, only for an account the data-upstreams
// capability is released to: other accounts cannot see or delete the row.
func TestEnvCapturesUpstreamsOnlyForReleasedAccounts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		released, on bool
		want         int
	}{
		{name: "released account", released: true, on: true, want: 2},
		{name: "another account", on: true},
		{name: "switch off", released: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanScale)
			captured := 0
			(*e.S()).WithDataPlacement(tc.on).WithHostHashFunc(func(string) (string, error) {
				captured++
				return "", errors.New("stop before the Postgres-only insert")
			})
			if err := (*e.S()).InstallCapabilityGate(); err != nil {
				t.Fatal(err)
			}
			account := uuid.NewString()
			if tc.released {
				account = (*e.Acct()).ID
			}
			rule := json.RawMessage(fmt.Sprintf(`{"enabled":true,"default":false,"rules":[{"id":"accounts","accounts":[%q],"value":true}]}`, account))
			key := platformflags.ConfigKey(platformflags.CapabilityFlagKey("data-upstreams"))
			if _, err := (*e.S()).ApplyRuntimeConfig(key, rule, 1); err != nil {
				t.Fatal(err)
			}
			app := apidserver.CreateApp(t, e, "upstream-capture")
			base := "/v1/apps/" + app.Slug + "/env"
			revision := int64(0)
			batch := e.Do(t, "POST", base+"/batch", api.EnvBatchRequest{RequestID: uuid.NewString(), ExpectedRevision: &revision,
				Values: map[string]string{"DATABASE_URL": "postgres://u:p@db.example.com:5432/app"}}, nil)
			if batch.Code != 200 {
				t.Fatalf("batch: %d %s", batch.Code, batch.Body.String())
			}
			single := e.Do(t, "PUT", base+"/REPORTS_URL", api.PutAppEnvRequest{Value: "postgres://u:p@reports.example.com:5432/app"}, nil)
			if single.Code != 200 {
				t.Fatalf("set: %d %s", single.Code, single.Body.String())
			}
			if captured != tc.want {
				t.Fatalf("recorded %d hosts, want %d", captured, tc.want)
			}
		})
	}
}
