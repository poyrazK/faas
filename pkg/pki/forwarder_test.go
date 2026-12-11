package pki

import (
	"crypto/tls"
	"crypto/x509"
	"testing"
)

// adr: 20261017 connection survival §6 — forwardd's overlay server leaf is a
// compute-only feature leaf: one server leaf under forwardd/, CN the node's
// name, SAN forwardd.faas, verifiable for server auth at that name, kept when
// unchanged, refused without a node name and never issued to the control
// plane.
func TestForwarderServerLeaf(t *testing.T) {
	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := FeatureRoles(FeatureForwarder, "control-plane"); len(got) != 0 {
		t.Fatalf("control-plane forwarder leaves = %v", got)
	}
	if !FeatureComputeOnly(FeatureForwarder) {
		t.Fatal("forwarder is not compute-only")
	}
	root := t.TempDir()
	if _, err := EnsureFeatureLeavesForNode(ca, root, FeatureForwarder, "compute-only", ""); err == nil {
		t.Fatal("issued a node-identity leaf without a node name")
	}
	issued, err := EnsureFeatureLeavesForNode(ca, root, FeatureForwarder, "compute-only", "compute-3.faas")
	if err != nil || len(issued) != 1 {
		t.Fatalf("compute leaves = %v, %v", issued, err)
	}
	role := issued[0]
	if role.Kind != KindServer || role.Directory != ForwarddDirectory || role.Filename != "server" || !RoleUsesNodeIdentity(role) {
		t.Fatalf("forwarder leaf = %+v", role)
	}
	certPath, keyPath := LeafPaths(root, role)
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Subject.CommonName != "compute-3.faas" {
		t.Fatalf("CN=%s", leaf.Subject.CommonName)
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: ForwarddServerName, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Fatal(err)
	}
	if again, err := EnsureFeatureLeavesForNode(ca, root, FeatureForwarder, "compute-only", "compute-3.faas"); err != nil || len(again) != 0 {
		t.Fatalf("unchanged leaf reissued: %v, %v", again, err)
	}
}
