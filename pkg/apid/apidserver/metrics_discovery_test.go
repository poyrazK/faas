package apidserver_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestComputeMetricsDiscoveryUsesActiveRegistry(t *testing.T) {
	store := state.NewMemStore()
	region := "eu-fsn1"
	zone := "a"
	target := "tcp://fsn-2.gregale.dev:8080"
	if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "fsn-2.faas",
		TargetURL:          "tcp://vmmd-2.gregale.dev:50051",
		GatewayTargetURL:   &target,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
		Region:             &region,
		Zone:               &zone,
	}); err != nil {
		t.Fatalf("upsert active node: %v", err)
	}
	inactiveTarget := "tcp://fsn-old.gregale.dev:8080"
	inactive, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "fsn-old.faas",
		TargetURL:          "tcp://vmmd-old.gregale.dev:50051",
		GatewayTargetURL:   &inactiveTarget,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	})
	if err != nil {
		t.Fatalf("upsert inactive candidate: %v", err)
	}
	if err := store.SetComputeNodeActive(context.Background(), inactive.ID, false); err != nil {
		t.Fatalf("deactivate candidate: %v", err)
	}

	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got []apidserver.PrometheusTargetGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode discovery response: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("target groups=%d, want 1: %s", len(got), rec.Body.String())
	}
	if got[0].Targets[0] != "fsn-2.gregale.dev:8080" {
		t.Errorf("target=%q", got[0].Targets[0])
	}
	if got[0].Labels["node"] != "fsn-2.faas" || got[0].Labels["node_id"] == "" {
		t.Errorf("identity labels=%v", got[0].Labels)
	}
	if got[0].Labels["region"] != region || got[0].Labels["zone"] != zone {
		t.Errorf("locality labels=%v", got[0].Labels)
	}

	// A replacement updates the registry row in place. The next HTTP-SD
	// refresh must expose the new endpoint without an Ansible change.
	replacementTarget := "tcp://fsn-2-replacement.gregale.dev:8080"
	if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "fsn-2.faas",
		TargetURL:          "tcp://vmmd-2-replacement.gregale.dev:50051",
		GatewayTargetURL:   &replacementTarget,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	}); err != nil {
		t.Fatalf("upsert replacement: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec = httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	var replacement []apidserver.PrometheusTargetGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &replacement); err != nil {
		t.Fatalf("decode replacement response: %v", err)
	}
	if len(replacement) != 1 || replacement[0].Targets[0] != "fsn-2-replacement.gregale.dev:8080" {
		t.Fatalf("replacement targets=%v, want replacement endpoint", replacement)
	}
}

func TestComputeMetricsDiscoveryRejectsNonLoopback(t *testing.T) {
	srv := apidserver.NewServer(state.NewMemStore(), nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "203.0.113.10:8080"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404", rec.Code)
	}
}

func TestComputeMetricsDiscoveryScalesTo1000Nodes(t *testing.T) {
	store := state.NewMemStore()
	for i := 0; i < 1000; i++ {
		name := fmt.Sprintf("compute-%04d.faas", i)
		vmmdTarget := fmt.Sprintf("tcp://vmmd-%04d.faas:50051", i)
		target := fmt.Sprintf("tcp://%s:8080", name)
		if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
			Name:               name,
			TargetURL:          vmmdTarget,
			GatewayTargetURL:   &target,
			VPCPUs:             4,
			MemMB:              8192,
			MaxConcurrency:     16,
			AdmissionCeilingMB: 4096,
		}); err != nil {
			t.Fatalf("upsert node %d: %v", i, err)
		}
	}

	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got []apidserver.PrometheusTargetGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode discovery response: %v", err)
	}
	if len(got) != 1000 {
		t.Fatalf("target groups=%d, want 1000", len(got))
	}
	if got[0].Labels["node"] != "compute-0000.faas" || got[999].Labels["node"] != "compute-0999.faas" {
		t.Fatalf("registry order/identity labels not stable: first=%v last=%v", got[0].Labels, got[999].Labels)
	}
}

func TestComputeMetricsDiscoveryRejectsMoreThan1000ConfiguredNodes(t *testing.T) {
	store := state.NewMemStore()
	for i := 0; i < apidserver.MaxMetricsDiscoveryTargets+1; i++ {
		name := fmt.Sprintf("compute-%04d.faas", i)
		vmmdTarget := fmt.Sprintf("tcp://vmmd-%04d.faas:50051", i)
		target := fmt.Sprintf("tcp://%s:8080", name)
		if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
			Name:               name,
			TargetURL:          vmmdTarget,
			GatewayTargetURL:   &target,
			VPCPUs:             4,
			MemMB:              8192,
			MaxConcurrency:     16,
			AdmissionCeilingMB: 4096,
		}); err != nil {
			t.Fatalf("upsert node %d: %v", i, err)
		}
	}

	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s, want 503", rec.Code, rec.Body.String())
	}
}

func TestComputeMetricsTargetValidation(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want bool
	}{
		{name: "hostname", raw: "tcp://fsn-2.gregale.dev:8080", want: true},
		{name: "ipv6", raw: "tcp://[fd00::2]:8080", want: true},
		{name: "wildcard", raw: "tcp://0.0.0.0:8080", want: false},
		{name: "loopback", raw: "tcp://127.0.0.1:8080", want: false},
		{name: "ipv6-wildcard", raw: "tcp://[::]:8080", want: false},
		{name: "localhost", raw: "tcp://localhost:8080", want: false},
		{name: "localhost-subdomain", raw: "tcp://metrics.localhost:8080", want: false},
		{name: "localhost-trailing-dot", raw: "tcp://LOCALHOST.:8080", want: false},
		{name: "path", raw: "tcp://fsn-2.gregale.dev:8080/metrics", want: false},
		{name: "bad-port", raw: "tcp://fsn-2.gregale.dev:0", want: false},
		{name: "port-too-large", raw: "tcp://fsn-2.gregale.dev:65536", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, got := apidserver.ComputeMetricsTarget(tc.raw)
			if got != tc.want {
				t.Fatalf("computeMetricsTarget(%q)=%v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestPromtailMetricsTargetReusesComputeHost(t *testing.T) {
	got, ok := apidserver.PromtailMetricsTarget("tcp://fsn-2.gregale.dev:8080")
	if !ok {
		t.Fatal("promtailMetricsTarget rejected a valid compute target")
	}
	if got != "fsn-2.gregale.dev:9080" {
		t.Fatalf("target=%q, want fsn-2.gregale.dev:9080", got)
	}
}

func TestNodeMetricsTargetReusesComputeHost(t *testing.T) {
	got, ok := apidserver.DaemonMetricsTarget("9100")("tcp://fsn-2.gregale.dev:8080")
	if !ok {
		t.Fatal("node metrics target rejected a valid compute target")
	}
	if got != "fsn-2.gregale.dev:9100" {
		t.Fatalf("target=%q, want fsn-2.gregale.dev:9100", got)
	}
}

func TestPromtailMetricsDiscoveryUsesActiveRegistry(t *testing.T) {
	store := state.NewMemStore()
	target := "tcp://fsn-2.gregale.dev:8080"
	if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "fsn-2.faas",
		TargetURL:          "tcp://vmmd-2.gregale.dev:50051",
		GatewayTargetURL:   &target,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	}); err != nil {
		t.Fatalf("upsert active node: %v", err)
	}

	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.PromtailMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got []apidserver.PrometheusTargetGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode discovery response: %v", err)
	}
	if len(got) != 1 || got[0].Targets[0] != "fsn-2.gregale.dev:9080" {
		t.Fatalf("targets=%v, want Promtail endpoint", got)
	}
	if got[0].Labels["job"] != "promtail-compute" {
		t.Fatalf("job label=%q, want promtail-compute", got[0].Labels["job"])
	}
}

func TestComputeDaemonMetricsDiscoveryUsesCanonicalPorts(t *testing.T) {
	store := state.NewMemStore()
	target := "tcp://192.0.2.2:8080"
	if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "compute-a.faas",
		TargetURL:          "tcp://192.0.2.2:50051",
		GatewayTargetURL:   &target,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	}); err != nil {
		t.Fatalf("upsert active node: %v", err)
	}

	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	tests := []struct {
		name    string
		path    string
		handler http.HandlerFunc
		want    string
		job     string
	}{
		{name: "vmmd", path: apidserver.VmmdMetricsDiscoveryPath, handler: srv.VmmdMetricsDiscovery, want: "192.0.2.2:9104", job: "vmmd"},
		{name: "imaged", path: apidserver.ImagedMetricsDiscoveryPath, handler: srv.ImagedMetricsDiscovery, want: "192.0.2.2:9102", job: "imaged"},
		{name: "builderd", path: apidserver.BuilderdMetricsDiscoveryPath, handler: srv.BuilderdMetricsDiscovery, want: "192.0.2.2:9105", job: "builderd"},
		{name: "node", path: apidserver.NodeMetricsDiscoveryPath, handler: srv.NodeMetricsDiscovery, want: "192.0.2.2:9100", job: "node-compute"},
		{name: "realtimed", path: apidserver.RealtimedMetricsDiscoveryPath, handler: srv.RealtimedMetricsDiscovery, want: "192.0.2.2:9107", job: "realtimed"},
		{name: "schedd", path: apidserver.ScheddMetricsDiscoveryPath, handler: srv.ScheddMetricsDiscovery, want: "192.0.2.2:9103", job: "schedd-compute"},
		{name: "gatewayd-public-edge", path: apidserver.GatewaydPublicEdgeMetricsDiscoveryPath, handler: srv.GatewaydPublicEdgeMetricsDiscovery, want: "192.0.2.2:9109", job: "gatewayd-public-edge"},
		{name: "cloudflared", path: apidserver.CloudflaredMetricsDiscoveryPath, handler: srv.CloudflaredMetricsDiscovery, want: "192.0.2.2:20241", job: "cloudflared"},
		{name: "s3-gatewayd-compute", path: apidserver.S3GatewayComputeMetricsDiscoveryPath, handler: srv.S3GatewayComputeMetricsDiscovery, want: "192.0.2.2:9096", job: "s3-gatewayd-compute"},
		{name: "cloudflared-s3", path: apidserver.CloudflaredS3MetricsDiscoveryPath, handler: srv.CloudflaredS3MetricsDiscovery, want: "192.0.2.2:20242", job: "cloudflared-s3"},
		{name: "agentproxyd-node", path: apidserver.AgentproxydNodeMetricsDiscoveryPath, handler: srv.AgentproxydNodeMetricsDiscovery, want: "192.0.2.2:9473", job: "agentproxyd"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.RemoteAddr = "127.0.0.1:9099"
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			var got []apidserver.PrometheusTargetGroup
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode discovery response: %v", err)
			}
			if len(got) != 1 || got[0].Targets[0] != tc.want {
				t.Fatalf("targets=%v, want %s", got, tc.want)
			}
			if got[0].Labels["job"] != tc.job {
				t.Fatalf("job label=%q, want %q", got[0].Labels["job"], tc.job)
			}
		})
	}
}

// forwardd is scraped only on nodes that publish forward_target_url, at that
// target's host on forwardd's metrics port (connection-survival ADR).
func TestForwarddMetricsDiscoveryListsForwardTargets(t *testing.T) {
	store := state.NewMemStore()
	ctx := context.Background()
	gateway := "tcp://192.0.2.2:8080"
	forward := "tcp://10.0.0.2:50054"
	blank := "  "
	for _, n := range []state.ComputeNode{
		{Name: "with-forwardd.faas", TargetURL: "tcp://10.0.0.2:50051", GatewayTargetURL: &gateway, ForwardTargetURL: &forward},
		{Name: "without.faas", TargetURL: "tcp://10.0.0.3:50051", GatewayTargetURL: &gateway},
		{Name: "blank.faas", TargetURL: "tcp://10.0.0.4:50051", GatewayTargetURL: &gateway, ForwardTargetURL: &blank},
	} {
		n.VPCPUs, n.MemMB, n.MaxConcurrency, n.AdmissionCeilingMB = 4, 8192, 16, 4096
		if _, err := store.UpsertComputeNodeFromVmmd(ctx, n); err != nil {
			t.Fatalf("upsert %s: %v", n.Name, err)
		}
	}
	srv := apidserver.NewServer(store, nil, "gregale.dev", nil)
	req := httptest.NewRequest(http.MethodGet, apidserver.ForwarddMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.ForwarddMetricsDiscovery(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got []apidserver.PrometheusTargetGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode discovery response: %v", err)
	}
	if len(got) != 1 || len(got[0].Targets) != 1 || got[0].Targets[0] != "10.0.0.2:9161" {
		t.Fatalf("targets=%v, want only 10.0.0.2:9161", got)
	}
	if got[0].Labels["job"] != "forwardd" || got[0].Labels["node"] != "with-forwardd.faas" {
		t.Fatalf("labels=%v", got[0].Labels)
	}
}

func TestComputeMetricsDiscoveryRecordsProducerHealth(t *testing.T) {
	store := state.NewMemStore()
	validTarget := "tcp://fsn-2.gregale.dev:8080"
	valid, err := store.UpsertComputeNodeFromOperator(t.Context(), state.ComputeNode{
		Name:               "fsn-2.faas",
		TargetURL:          "tcp://vmmd-2.gregale.dev:50051",
		GatewayTargetURL:   &validTarget,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	})
	if err != nil {
		t.Fatalf("upsert valid node: %v", err)
	}
	invalidTarget := "tcp://127.0.0.1:8080"
	if _, err := store.UpsertComputeNodeFromOperator(context.Background(), state.ComputeNode{
		Name:               "fsn-invalid.faas",
		TargetURL:          "tcp://vmmd-invalid.gregale.dev:50051",
		GatewayTargetURL:   &invalidTarget,
		VPCPUs:             4,
		MemMB:              8192,
		MaxConcurrency:     16,
		AdmissionCeilingMB: 4096,
	}); err != nil {
		t.Fatalf("upsert invalid node: %v", err)
	}

	ops := wire.NewOpsMetrics("apid_discovery_test")
	srv := apidserver.NewServer(store, nil, "gregale.dev", nil).WithOpsMetrics(context.Background(), ops)
	req := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	req.RemoteAddr = "127.0.0.1:9099"
	rec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}

	body := scrapeDiscoveryMetrics(t, ops)
	for _, want := range []string{
		`apid_discovery_test_metrics_discovery_requests_total{job="gatewayd-internal",outcome="success"} 1`,
		`apid_discovery_test_metrics_discovery_registry_nodes{job="gatewayd-internal"} 2`,
		`apid_discovery_test_metrics_discovery_targets{job="gatewayd-internal"} 1`,
		`apid_discovery_test_metrics_discovery_invalid_targets{job="gatewayd-internal"} 1`,
		fmt.Sprintf(`apid_discovery_test_metrics_discovery_gateway_target{node_id=%q,target="fsn-2.gregale.dev:8080"} 1`, valid.ID),
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics body missing %q:\n%s", want, body)
		}
	}
	if !strings.Contains(body, `apid_discovery_test_metrics_discovery_last_success_timestamp_seconds{job="gatewayd-internal"} `) {
		t.Errorf("metrics body missing last-success timestamp:\n%s", body)
	}

	forbiddenReq := httptest.NewRequest(http.MethodGet, apidserver.ComputeMetricsDiscoveryPath, nil)
	forbiddenReq.RemoteAddr = "203.0.113.10:8080"
	forbiddenRec := httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(forbiddenRec, forbiddenReq)
	if forbiddenRec.Code != http.StatusNotFound {
		t.Fatalf("forbidden status=%d, want 404", forbiddenRec.Code)
	}
	body = scrapeDiscoveryMetrics(t, ops)
	if !strings.Contains(body, `apid_discovery_test_metrics_discovery_requests_total{job="gatewayd-internal",outcome="forbidden"} 1`) {
		t.Errorf("metrics body missing forbidden request count:\n%s", body)
	}
	// A snapshot with the same size can describe a different gateway.
	if err := store.SetComputeNodeActive(t.Context(), valid.ID, false); err != nil {
		t.Fatal(err)
	}
	replacement, err := store.UpsertComputeNodeFromOperator(t.Context(), state.ComputeNode{
		Name: "fsn-3.faas", TargetURL: "tcp://vmmd-3.gregale.dev:50051", GatewayTargetURL: &validTarget,
		VPCPUs: 4, MemMB: 8192, MaxConcurrency: 16, AdmissionCeilingMB: 4096,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.MetricsDiscoveryHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("replacement discovery status=%d body=%s", rec.Code, rec.Body.String())
	}
	body = scrapeDiscoveryMetrics(t, ops)
	for _, observation := range []struct {
		nodeID string
		want   bool
	}{
		{valid.ID, false},
		{replacement.ID, true},
	} {
		sample := fmt.Sprintf(`apid_discovery_test_metrics_discovery_gateway_target{node_id=%q,target="fsn-2.gregale.dev:8080"} 1`, observation.nodeID)
		if strings.Contains(body, sample) != observation.want {
			t.Errorf("gateway snapshot presence for %s differs from expected %t", observation.nodeID, observation.want)
		}
	}

}

func scrapeDiscoveryMetrics(t *testing.T, ops *wire.OpsMetrics) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	ops.Handler().ServeHTTP(rec, req)
	b, err := io.ReadAll(rec.Result().Body)
	if err != nil {
		t.Fatalf("read metrics body: %v", err)
	}
	return string(b)
}
