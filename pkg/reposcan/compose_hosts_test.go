// adr: 20261208090000
package reposcan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeHostnameAndExtraHosts(t *testing.T) {
	for _, tc := range []struct {
		name, keys string
		hostname   string
		hosts      []api.HostEntry
		warning    string
	}{
		{"list forms", "hostname: api-${N}\n    extra_hosts:\n      - db.internal:203.0.113.7\n      - cache=203.0.113.8\n      - v6:2001:db8::1\n      - v6b=[2001:db8::2]",
			"api-1", []api.HostEntry{{Host: "db.internal", IP: "203.0.113.7"}, {Host: "cache", IP: "203.0.113.8"}, {Host: "v6", IP: "2001:db8::1"}, {Host: "v6b", IP: "2001:db8::2"}}, ""},
		{"mapping form", "extra_hosts:\n      db: 203.0.113.7\n      multi: [203.0.113.8, 203.0.113.9]",
			"", []api.HostEntry{{Host: "db", IP: "203.0.113.7"}, {Host: "multi", IP: "203.0.113.8"}, {Host: "multi", IP: "203.0.113.9"}}, ""},
		{"host-gateway", "extra_hosts:\n      - host.docker.internal:host-gateway\n      - db:203.0.113.7",
			"", []api.HostEntry{{Host: "db", IP: "203.0.113.7"}}, "extra_hosts host.docker.internal:host-gateway left out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    image: nginx:1.27\n    ports: [80]\n    " + tc.keys + "\n"
			result, err := scanCompose(t, body, ".env", "N=1\n")
			if err != nil {
				t.Fatal(err)
			}
			web := composeBuildWorkload(t, result, "web")
			if web.Hostname != tc.hostname || !reflect.DeepEqual(web.ExtraHosts, tc.hosts) {
				t.Fatalf("hostname %q extra_hosts %+v, want %q %+v", web.Hostname, web.ExtraHosts, tc.hostname, tc.hosts)
			}
			if plan := PlanWorkload(web); plan.Hostname != tc.hostname || !reflect.DeepEqual(plan.ExtraHosts, tc.hosts) {
				t.Fatalf("plan lost them: %q %+v", plan.Hostname, plan.ExtraHosts)
			}
			for _, warning := range result.Warnings {
				if strings.Contains(warning, "guest networking") {
					t.Fatalf("still reported as unsupported: %q", warning)
				}
			}
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
		})
	}
	for _, tc := range []struct{ name, keys, want string }{
		{"bad hostname", "hostname: bad_name", "hostname \"bad_name\""},
		{"not an ip", "extra_hosts: [\"db:not-an-ip\"]", "is not an IP address"},
		{"no separator", "extra_hosts: [db]", "must be \"host:ip\" or \"host=ip\""},
		{"bad shape", "extra_hosts: db", "extra_hosts must be a list or a mapping"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    image: nginx:1.27\n    " + tc.keys + "\n"
			if _, err := scanCompose(t, body); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
