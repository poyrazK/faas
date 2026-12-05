// adr: 20261110210000 — the manifest's secretd block turns on the control
// plane's secret opener; a fleet without it renders as before.
package main

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/manifest"
)

func TestRenderManifestAnsibleFiles_Secretd(t *testing.T) {
	const wantLine = "faas_secretd_listen: \"tcp://10.42.0.1:8098\"\n"
	for _, tc := range []struct {
		name  string
		block string
		want  bool
	}{
		{"absent", "", false},
		{"off", "secretd: {}\n", false},
		{"on", "secretd:\n  enabled: true\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := renderedFiles(t, databaseManifest(t, serviceTCPManagedPostgres+tc.block))
			cp := files["fsn-1.yml"]
			if got := strings.Contains(cp, "faas_secretd_listen:"); got != tc.want {
				t.Fatalf("control-plane vars carry faas_secretd_listen = %v, want %v:\n%s", got, tc.want, cp)
			}
			if tc.want && !strings.Contains(cp, wantLine) {
				t.Errorf("secretd must listen on the control plane's fleet address, port 8098 (%q):\n%s", wantLine, cp)
			}
			for _, other := range []string{"fsn-2.yml", "db-1.yml"} {
				if strings.Contains(files[other], "secretd") {
					t.Errorf("%s carries secretd vars:\n%s", other, files[other])
				}
			}
		})
	}
}

// The listener is the host's fleet address with the fleet port swapped for
// secretd's; IPv6 keeps its brackets and other roles render nothing.
func TestRenderSecretdVars(t *testing.T) {
	on := &manifest.Secretd{Enabled: true}
	for _, tc := range []struct {
		name    string
		secretd *manifest.Secretd
		host    manifest.Host
		want    string
		wantErr bool
	}{
		{name: "hostname", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "fsn-1.gregale.dev:9091"}, want: `faas_secretd_listen: "tcp://fsn-1.gregale.dev:8098"`},
		{name: "ipv6", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "[fd00::1]:9091"}, want: `faas_secretd_listen: "tcp://[fd00::1]:8098"`},
		{name: "compute host", secretd: on, host: manifest.Host{Name: "fsn-2", Role: "compute-only", Address: "10.42.0.2:50051"}},
		{name: "disabled", secretd: &manifest.Secretd{}, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "10.42.0.1:7100"}},
		{name: "no port", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "fsn-1.gregale.dev"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderSecretdVars(tc.secretd, tc.host)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.want == "" {
				if got != "" {
					t.Fatalf("rendered %q, want nothing", got)
				}
				return
			}
			if !strings.Contains(got, tc.want+"\n") {
				t.Fatalf("rendered %q, want line %q", got, tc.want)
			}
		})
	}
}
