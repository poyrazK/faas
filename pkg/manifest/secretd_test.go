package manifest

import (
	"strings"
	"testing"
)

// secretd runs on the control plane, so turning it on needs a control-plane
// host; off or absent, any fleet validates.
//
// adr: 20261110210000
func TestSecretdValidation(t *testing.T) {
	cp := Host{Name: "cp-1", Role: RoleControlPlane}
	compute := Host{Name: "cn-1", Role: "compute-only"}
	for _, tc := range []struct {
		name    string
		secretd *Secretd
		hosts   []Host
		wantErr string
	}{
		{name: "absent", hosts: []Host{compute}},
		{name: "off without control plane", secretd: &Secretd{}, hosts: []Host{compute}},
		{name: "on with control plane", secretd: &Secretd{Enabled: true}, hosts: []Host{cp, compute}},
		{name: "on without control plane", secretd: &Secretd{Enabled: true}, hosts: []Host{compute}, wantErr: "secretd.enabled"},
		{name: "peer grants on", secretd: &Secretd{Enabled: true, PeerGrants: true}, hosts: []Host{cp, compute}},
		{name: "peer grants without secretd", secretd: &Secretd{PeerGrants: true}, hosts: []Host{cp, compute}, wantErr: "secretd.peer_grants"},
		{name: "on single-box", secretd: &Secretd{Enabled: true}, hosts: []Host{{Name: "box", Role: "single-box"}}, wantErr: "requires a control-plane host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manifest{Secretd: tc.secretd, Fleet: Fleet{Hosts: tc.hosts}}
			errs := m.validateSecretd()
			if tc.wantErr == "" {
				if len(errs) != 0 {
					t.Fatalf("errors = %v, want none", errs)
				}
				return
			}
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), tc.wantErr) {
				t.Fatalf("errors = %v, want one naming %q", errs, tc.wantErr)
			}
		})
	}
}
