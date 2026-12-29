package gateway

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/routeprobe"
)

type deploymentSmokeResponseKey struct{}
type deploymentSmokeCheckKey struct{}
type servingProbeTokenKey struct{}

type deploymentSmokeResponse struct {
	deploymentID, proof string
	requestEvidence     string
	exposeDeployment    bool
}

// withDeploymentSmokeCheck marks a request the gateway authorized as a
// deployment smoke, from the moment it is authorized: a smoke whose wake fails
// never reaches the response evidence below. Inbound headers alone do not set
// it.
func withDeploymentSmokeCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, deploymentSmokeCheckKey{}, true)
}

// isDeploymentSmoke reports whether the request is an authorized deployment
// smoke: the platform verifying a candidate, not customer traffic.
func isDeploymentSmoke(ctx context.Context) bool {
	smoke, _ := ctx.Value(deploymentSmokeCheckKey{}).(bool)
	return smoke
}

// Inbound and guest headers cannot manufacture response evidence.
func withDeploymentSmokeResponse(ctx context.Context, deploymentID, token string) context.Context {
	return context.WithValue(ctx, deploymentSmokeResponseKey{}, deploymentSmokeResponse{deploymentID: deploymentID, proof: apihostingreceipt.CandidateResponseProof(deploymentID, token)})
}

func withServingProbeResponse(ctx context.Context, deploymentID, requestID, token string) context.Context {
	return context.WithValue(ctx, deploymentSmokeResponseKey{}, deploymentSmokeResponse{
		deploymentID: deploymentID, proof: apihostingreceipt.CandidateResponseProof(deploymentID, token), exposeDeployment: true,
		requestEvidence: routeprobe.ServingRequestEvidence(deploymentID, requestID, token),
	})
}

// Called only after the bridge or reverse proxy receives upstream headers.
// Selecting a target or generating a gateway error is insufficient proof.
func stampDeploymentSmokeResponse(ctx context.Context, headers http.Header) {
	if evidence, ok := ctx.Value(deploymentSmokeResponseKey{}).(deploymentSmokeResponse); ok && evidence.deploymentID != "" {
		headers.Set(apihostingreceipt.ServedResponseHeader, evidence.proof)
		if evidence.exposeDeployment {
			headers.Set(api.DeploymentIDHeader, evidence.deploymentID)
			headers.Set(routeprobe.ServingRequestHeader, evidence.requestEvidence)
			if comparison := comparisonProbeResponse(ctx); comparison != nil {
				headers.Set("Cache-Control", "private, no-store")
				comparison.served.Store(true)
			}
		}
	}
}

func deploymentSmokeResponseID(ctx context.Context) string {
	evidence, _ := ctx.Value(deploymentSmokeResponseKey{}).(deploymentSmokeResponse)
	return evidence.deploymentID
}
