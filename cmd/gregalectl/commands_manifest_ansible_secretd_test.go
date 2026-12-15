// adr: 20261110210000 — the manifest's secretd block turns on the control
// plane's secret opener and points each compute node at it; a fleet without
// it renders as before.
package main

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/manifest"
)

func TestRenderManifestAnsibleFiles_Secretd(t *testing.T) {
	const wantLine = "faas_secretd_listen: \"tcp://10.42.0.1:8098\"\n"
	const wantTarget = "faas_secretd_target: \"tcp://10.42.0.1:8098\"\n"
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
			// Compute nodes dial the control plane's listener; a database
			// node runs neither secretd nor a client.
			if got := strings.Contains(files["fsn-2.yml"], wantTarget); got != tc.want {
				t.Errorf("compute vars carry %q = %v, want %v:\n%s", wantTarget, got, tc.want, files["fsn-2.yml"])
			}
			if strings.Contains(files["fsn-2.yml"], "faas_secretd_listen") {
				t.Errorf("compute vars carry secretd's listener:\n%s", files["fsn-2.yml"])
			}
			if strings.Contains(files["db-1.yml"], "secretd") {
				t.Errorf("db-1.yml carries secretd vars:\n%s", files["db-1.yml"])
			}
		})
	}
}

// The listener is the host's fleet address with the fleet port swapped for
// secretd's, and a compute node's target is the control plane's listener;
// IPv6 keeps its brackets and other roles render nothing.
func TestRenderSecretdVars(t *testing.T) {
	on := &manifest.Secretd{Enabled: true}
	cp := manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "fsn-1.gregale.dev:9091"}
	compute := manifest.Host{Name: "fsn-2", Role: "compute-only", Address: "10.42.0.2:50051"}
	fleet := []manifest.Host{compute, cp}
	for _, tc := range []struct {
		name    string
		secretd *manifest.Secretd
		host    manifest.Host
		want    string
		wantErr bool
	}{
		{name: "hostname", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "fsn-1.gregale.dev:9091"}, want: `faas_secretd_listen: "tcp://fsn-1.gregale.dev:8098"`},
		{name: "ipv6", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "[fd00::1]:9091"}, want: `faas_secretd_listen: "tcp://[fd00::1]:8098"`},
		{name: "compute host", secretd: on, host: compute, want: `faas_secretd_target: "tcp://fsn-1.gregale.dev:8098"`},
		{name: "compute host with peer grants", secretd: &manifest.Secretd{Enabled: true, PeerGrants: true}, host: compute, want: "faas_schedd_secretd_grants: true"},
		{name: "compute host disabled", secretd: &manifest.Secretd{}, host: compute},
		{name: "database host", secretd: on, host: manifest.Host{Name: "db-1", Role: "database", Address: "10.42.0.3:50051"}},
		{name: "disabled", secretd: &manifest.Secretd{}, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "10.42.0.1:7100"}},
		{name: "no port", secretd: on, host: manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "fsn-1.gregale.dev"}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderSecretdVars(tc.secretd, fleet, tc.host)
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

// A compute host has nothing to dial without a control plane.
func TestRenderSecretdVarsComputeNeedsControlPlane(t *testing.T) {
	compute := manifest.Host{Name: "fsn-2", Role: "compute-only", Address: "10.42.0.2:50051"}
	if _, err := renderSecretdVars(&manifest.Secretd{Enabled: true}, []manifest.Host{compute}, compute); err == nil {
		t.Fatal("rendered a compute host's secretd target without a control plane")
	}
}

// Peer grants stay off unless the manifest asks: the variable is rendered
// only when on, so the role's default (off) holds otherwise.
func TestRenderSecretdVarsPeerGrantsOnlyWhenOn(t *testing.T) {
	cp := manifest.Host{Name: "fsn-1", Role: manifest.RoleControlPlane, Address: "10.42.0.1:9091"}
	compute := manifest.Host{Name: "fsn-2", Role: "compute-only", Address: "10.42.0.2:50051"}
	got, err := renderSecretdVars(&manifest.Secretd{Enabled: true}, []manifest.Host{cp, compute}, compute)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got, "faas_schedd_secretd_grants") {
		t.Fatalf("rendered peer grants without secretd.peer_grants:\n%s", got)
	}
}
