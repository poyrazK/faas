// adr: 20261110210000 — the manifest's secretd block turns on the control
// plane's secret opener; a fleet without it renders as before.
package main

import (
	"strings"
	"testing"
)

func TestRenderManifestAnsibleFiles_Secretd(t *testing.T) {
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
			if tc.want && !strings.Contains(cp, `faas_secretd_listen: "tcp://`) || strings.Contains(cp, "0.0.0.0:8098") {
				t.Errorf("secretd must listen on the control plane's fleet address over tcp://, not a wildcard:\n%s", cp)
			}
			if tc.want && !strings.Contains(cp, ":8098\"\n") {
				t.Errorf("secretd listener is not on port 8098:\n%s", cp)
			}
			for _, other := range []string{"fsn-2.yml", "db-1.yml"} {
				if strings.Contains(files[other], "secretd") {
					t.Errorf("%s carries secretd vars:\n%s", other, files[other])
				}
			}
		})
	}
}
