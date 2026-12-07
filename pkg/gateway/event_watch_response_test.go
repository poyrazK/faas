package gateway_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

func TestGuestResponseWatchUsesForwardedTarget(t *testing.T) {
	target := gateway.Target{NodeID: "node-1", InstanceID: "instance-1", DeploymentID: "actual-deployment"}
	stream := &fakeBidiStream{
		Responses: []*vmmdpb.ForwardHTTPStreamResponse{
			{Frame: &vmmdpb.ForwardHTTPStreamResponse_Init{
				Init: &vmmdpb.ForwardHTTPResponseInit{Status: http.StatusInternalServerError, Headers: []*vmmdpb.Header{
					{Name: api.DeploymentIDHeader, Value: "guest-provided-id"},
				}},
			}},
		},
	}
	ctx, answeredBy := gateway.ObserveGuestResponse(t.Context())
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	req.Header.Set("X-Faas-Instance", target.InstanceID)
	rec := httptest.NewRecorder()
	proxy := gateway.ForwardingReverseProxy(&fakeNodeLookup{cli: &fakeVmmdClient{Stream: stream}}, nil)
	proxy(target).ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || answeredBy() != target.DeploymentID {
		t.Fatalf("response = %d, deployment = %q", rec.Code, answeredBy())
	}

	ctx, answeredBy = gateway.ObserveGuestResponse(t.Context())
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	rec = httptest.NewRecorder()
	proxy = gateway.ForwardingReverseProxy(&fakeNodeLookup{}, nil)
	target.NodeID = ""
	proxy(target).ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || answeredBy() != "" {
		t.Fatalf("gateway refusal = %d, attributed to %q", rec.Code, answeredBy())
	}
}
