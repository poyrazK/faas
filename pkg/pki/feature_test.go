package pki

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20261016151947 — live-query leaves are feature leaves: no host role
// requires them, so the required sets (and every rollout and renewal path
// built on them) are unchanged, and their directories are not ones a trust
// bundle installs into.
func TestFeatureLeavesStayOutOfTheRequiredSets(t *testing.T) {
	required := map[string]bool{}
	requiredFiles := map[string]bool{}
	for _, role := range Roles() {
		required[role.Directory] = true
		requiredFiles[role.Directory+"/"+role.Filename] = true
	}
	for _, feature := range Features() {
		for _, box := range []string{"control-plane", "compute-only", "single-box"} {
			roles := FeatureRoles(feature, box)
			if box == "control-plane" && FeatureComputeOnly(feature) {
				if len(roles) != 0 {
					t.Errorf("%s: the control plane carries %d leaves of a compute-only feature", feature, len(roles))
				}
				continue
			}
			if box == "compute-only" && FeatureControlPlaneOnly(feature) {
				if len(roles) != 0 {
					t.Errorf("%s: compute carries %d leaves of a control-plane-only feature", feature, len(roles))
				}
				continue
			}
			if len(roles) == 0 {
				t.Fatalf("%s: %s carries no leaf", feature, box)
			}
			for _, role := range roles {
				if requiredFiles[role.Directory+"/"+role.Filename] {
					t.Errorf("%s: %s: feature leaf %s/%s is a required leaf's path", feature, box, role.Directory, role.Filename)
				}
				if required[role.Directory] && !SharedDirectoryFeatureLeaf(role) {
					t.Errorf("%s: %s: feature leaf %s/%s shares a required leaf's directory", feature, box, role.Directory, role.Filename)
				}
			}
		}
	}
	if got := FeatureRoles("nope", "control-plane"); got != nil {
		t.Errorf("unknown feature has leaves: %v", got)
	}
	if got := FeatureRoles(FeatureLiveQueries, "bogus"); got != nil {
		t.Errorf("unknown box role has leaves: %v", got)
	}
}

// adr: 20261016151947 — the issuer's CA signs the hub's server leaf and
// realtimed's client leaf; a second run keeps them, a leaf near expiry is
// reissued, and a directory without a CA issues nothing.
func TestEnsureFeatureLeaves(t *testing.T) {
	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	issued, err := EnsureFeatureLeaves(ca, out, FeatureLiveQueries, "single-box")
	if err != nil || len(issued) != 2 {
		t.Fatalf("first issue = %v, %v", issued, err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	for _, tc := range []struct {
		role  Role
		usage x509.ExtKeyUsage
		name  string
	}{
		{FeatureRoles(FeatureLiveQueries, "control-plane")[0], x509.ExtKeyUsageServerAuth, LivequerydServerName},
		{FeatureRoles(FeatureLiveQueries, "compute-only")[0], x509.ExtKeyUsageClientAuth, RealtimedLiveClient},
	} {
		certPath, keyPath := LeafPaths(out, tc.role)
		pair, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: tc.name, KeyUsages: []x509.ExtKeyUsage{tc.usage}}); err != nil {
			t.Errorf("%s does not verify as %s: %v", certPath, tc.name, err)
		}
		if info, err := os.Stat(keyPath); err != nil || info.Mode().Perm() != 0o400 {
			t.Errorf("%s mode = %v, %v; want 0400", keyPath, info.Mode().Perm(), err)
		}
	}

	if issued, err := EnsureFeatureLeaves(ca, out, FeatureLiveQueries, "single-box"); err != nil || len(issued) != 0 {
		t.Fatalf("second issue = %v, %v; want the leaves kept", issued, err)
	}
	// A leaf that no longer verifies (here: removed) is issued again alone.
	server := FeatureRoles(FeatureLiveQueries, "control-plane")[0]
	certPath, keyPath := LeafPaths(out, server)
	for _, p := range []string{certPath, keyPath} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	if issued, err := EnsureFeatureLeaves(ca, out, FeatureLiveQueries, "single-box"); err != nil || len(issued) != 1 || issued[0].Directory != "livequeryd" {
		t.Fatalf("after removing the server leaf: %v, %v", issued, err)
	}

	if _, err := EnsureFeatureLeaves(t.TempDir(), out, FeatureLiveQueries, "control-plane"); err == nil || !strings.Contains(err.Error(), "no CA") {
		t.Errorf("issuing without a CA = %v", err)
	}
	if _, err := EnsureFeatureLeaves(ca, out, "nope", "control-plane"); err == nil {
		t.Error("an unknown feature issued")
	}
	if _, err := os.Stat(filepath.Join(out, "ca")); !os.IsNotExist(err) {
		t.Error("feature issuance wrote a CA into the output directory")
	}
}

// adr: 20261023124955 — the platform-log leaves: Loki's server leaf and the
// Promtail, Prometheus and Grafana client leaves on the control plane, and
// only Promtail's on a compute node. Each verifies against the fleet CA under
// the name its peer checks, and a single box carries Promtail's leaf once.
func TestPlatformLogsFeatureLeaves(t *testing.T) {
	names := func(roles []Role) []string {
		var out []string
		for _, r := range roles {
			out = append(out, r.Directory+"/"+r.Filename)
		}
		return out
	}
	if got := names(FeatureRoles(FeaturePlatformLogs, "compute-only")); strings.Join(got, ",") != "promtail/loki-client" {
		t.Fatalf("compute-only leaves = %v", got)
	}
	if got := names(FeatureRoles(FeaturePlatformLogs, "single-box")); len(got) != 4 {
		t.Fatalf("single-box leaves = %v, want the four control-plane leaves once each", got)
	}

	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	issued, err := EnsureFeatureLeaves(ca, out, FeaturePlatformLogs, "control-plane")
	if err != nil || len(issued) != 4 {
		t.Fatalf("issue = %v, %v", names(issued), err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	want := map[string]struct {
		name  string
		usage x509.ExtKeyUsage
	}{
		"loki/server":            {LokiServerName, x509.ExtKeyUsageServerAuth},
		"promtail/loki-client":   {PromtailLokiClient, x509.ExtKeyUsageClientAuth},
		"prometheus/loki-client": {PrometheusLokiClient, x509.ExtKeyUsageClientAuth},
		"grafana/loki-client":    {GrafanaLokiClient, x509.ExtKeyUsageClientAuth},
	}
	for _, role := range issued {
		w := want[role.Directory+"/"+role.Filename]
		certPath, keyPath := LeafPaths(out, role)
		pair, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: w.name, KeyUsages: []x509.ExtKeyUsage{w.usage}}); err != nil {
			t.Errorf("%s does not verify as %s: %v", certPath, w.name, err)
		}
	}
	if again, err := EnsureFeatureLeaves(ca, out, FeaturePlatformLogs, "control-plane"); err != nil || len(again) != 0 {
		t.Fatalf("second issue = %v, %v; want the leaves kept", names(again), err)
	}
}

// The PostgreSQL verifier has a static control-plane identity, distinct from
// the node identities that authorize ordinary application-secret opens.
func TestSecretOpenerPostgresVerifierLeaf(t *testing.T) {
	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	// secretd's server leaf, the PostgreSQL verifier, `gregale env exec`'s
	// client, the project deploy registry check's client, the sandbox
	// credentials client, the outside A2A agents' credentials client and
	// agentd's client for the secrets of agent runs.
	if issued, err := EnsureFeatureLeaves(ca, root, FeatureSecretOpener, "control-plane"); err != nil || len(issued) != 7 {
		t.Fatalf("control-plane leaves = %v, %v", issued, err)
	}
	var verifier *Role
	for _, role := range FeatureRoles(FeatureSecretOpener, "control-plane") {
		if role.CommonName == ApidPostgresVerifierClient {
			verifier = &role
		}
	}
	if verifier == nil || RoleUsesNodeIdentity(*verifier) {
		t.Fatal("dedicated control-plane identity missing or replaced by node identity")
	}
	certPath, keyPath := LeafPaths(root, *verifier)
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if leaf.Subject.CommonName != ApidPostgresVerifierClient {
		t.Fatalf("verifier CN=%s", leaf.Subject.CommonName)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	if issued, err := EnsureFeatureLeaves(ca, root, FeatureSecretOpener, "control-plane"); err != nil || len(issued) != 0 {
		t.Fatalf("unchanged leaves reissued: %v, %v", issued, err)
	}
	for _, role := range FeatureRoles(FeatureSecretOpener, "compute-only") {
		if role.CommonName == ApidPostgresVerifierClient {
			t.Fatal("control-plane verifier issued to compute")
		}
	}
}

// adr: 989 — the outbound relay's leaves: outboundd's server leaf on the
// control plane verifies as outboundd.faas, and vmmd's client leaf on a
// compute node carries the node's name, which is what outboundd's node
// verifier binds the connection to. A compute node's leaf is never issued
// without that name, and a leaf issued for another name is replaced.
func TestOutboundRelayFeatureLeaves(t *testing.T) {
	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	leafAt := func(root string, role Role) *x509.Certificate {
		t.Helper()
		certPath, keyPath := LeafPaths(root, role)
		pair, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return leaf
	}

	cp := t.TempDir()
	server := FeatureRoles(FeatureOutboundRelay, "control-plane")
	if issued, err := EnsureFeatureLeaves(ca, cp, FeatureOutboundRelay, "control-plane"); err != nil || len(issued) != 1 || len(server) != 1 {
		t.Fatalf("control-plane issue = %v, %v", issued, err)
	}
	if _, err := leafAt(cp, server[0]).Verify(x509.VerifyOptions{Roots: pool, DNSName: OutbounddRelayServerName, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}); err != nil {
		t.Errorf("relay server leaf does not verify as %s: %v", OutbounddRelayServerName, err)
	}

	node := t.TempDir()
	client := FeatureRoles(FeatureOutboundRelay, "compute-only")
	if len(client) != 1 || !RoleUsesNodeIdentity(client[0]) {
		t.Fatalf("compute-only relay leaves = %v; want one node-identity client leaf", client)
	}
	if _, err := EnsureFeatureLeavesForNode(ca, node, FeatureOutboundRelay, "compute-only", ""); err == nil || !strings.Contains(err.Error(), "node name") {
		t.Fatalf("issuing the client leaf without a node name = %v", err)
	}
	if issued, err := EnsureFeatureLeavesForNode(ca, node, FeatureOutboundRelay, "compute-only", "fsn-2.faas"); err != nil || len(issued) != 1 {
		t.Fatalf("compute-only issue = %v, %v", issued, err)
	}
	leaf := leafAt(node, client[0])
	if leaf.Subject.CommonName != "fsn-2.faas" {
		t.Errorf("client leaf CN = %q, want the node name", leaf.Subject.CommonName)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Errorf("client leaf does not verify for client auth: %v", err)
	}
	if issued, err := EnsureFeatureLeavesForNode(ca, node, FeatureOutboundRelay, "compute-only", "fsn-2.faas"); err != nil || len(issued) != 0 {
		t.Fatalf("second issue = %v, %v; want the leaf kept", issued, err)
	}
	if issued, err := EnsureFeatureLeavesForNode(ca, node, FeatureOutboundRelay, "compute-only", "fsn-3.faas"); err != nil || len(issued) != 1 {
		t.Fatalf("issue for another node name = %v, %v; want the leaf replaced", issued, err)
	}
	if got := leafAt(node, client[0]).Subject.CommonName; got != "fsn-3.faas" {
		t.Errorf("replaced client leaf CN = %q", got)
	}
}

// adr: 20261027090013 — agentd's schedd client leaf is a control-plane
// feature leaf: one client leaf under agentd/, CN agentd.faas, verifiable for
// client auth, kept when unchanged, and never issued to compute.
func TestAgentdScheddClientLeaf(t *testing.T) {
	ca := t.TempDir()
	caCert, _, err := EnsureCA(ca, false)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	issued, err := EnsureFeatureLeaves(ca, root, FeatureAgentd, "control-plane")
	if err != nil || len(issued) != 1 {
		t.Fatalf("control-plane leaves = %v, %v", issued, err)
	}
	role := issued[0]
	if role.CommonName != AgentdScheddClient || role.Kind != KindClient || role.Directory != "agentd" || role.Filename != "schedd-client" ||
		RoleUsesNodeIdentity(role) {
		t.Fatalf("agentd leaf = %+v", role)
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
	roots := x509.NewCertPool()
	roots.AddCert(caCert)
	if leaf.Subject.CommonName != AgentdScheddClient {
		t.Fatalf("CN=%s", leaf.Subject.CommonName)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatal(err)
	}
	if again, err := EnsureFeatureLeaves(ca, root, FeatureAgentd, "control-plane"); err != nil || len(again) != 0 {
		t.Fatalf("unchanged leaf reissued: %v, %v", again, err)
	}
	if got := FeatureRoles(FeatureAgentd, "compute-only"); len(got) != 0 {
		t.Fatalf("compute agentd leaves = %v", got)
	}
}
