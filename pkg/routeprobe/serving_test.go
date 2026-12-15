package routeprobe

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/wire"
)

type servingTestTransport func(*http.Request) (*http.Response, error)

func (f servingTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProbeServingRequiresProofOfResponse(t *testing.T) {
	const endpoint = "https://my-api.apps.example/healthz"
	token := strings.Repeat("a", 64)
	id := uuid.NewString()
	request := wire.NewRequestID()
	evidence := ServingRequestEvidence(id, request, token)
	response := apihostingreceipt.CandidateResponseProof(id, token)
	for _, tc := range []struct {
		name, proof, requestHeader, observed, requestID string
	}{
		{"legacy", response, "", id, ""},
		{"exact", response, evidence, id, request},
		{"forged_request", response, wire.NewRequestID() + evidence[len(request):], id, ""},
		{"wrong_deployment", response, ServingRequestEvidence(uuid.NewString(), request, token), id, ""},
		{"forged_response", apihostingreceipt.CandidateResponseProof(id, strings.Repeat("b", 64)), evidence, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := Client{AppsDomain: "apps.example", HTTP: &http.Client{Transport: servingTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != endpoint || r.Method != http.MethodGet || r.Header.Get(ServingTokenHeader) != token ||
					r.Header.Get(DeploymentHeader) != "" || r.Header.Get(api.RevisionHeader) != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Fatalf("unexpected request: %s %s %v", r.Method, r.URL, r.Header)
				}
				header := http.Header{"Location": {"https://other.example"}}
				header.Set(api.DeploymentIDHeader, id)
				header.Set(apihostingreceipt.ServedResponseHeader, tc.proof)
				if tc.requestHeader != "" {
					header.Set(ServingRequestHeader, tc.requestHeader)
				}
				return &http.Response{StatusCode: 302, Header: header, Body: io.NopCloser(strings.NewReader(""))}, nil
			})}}
			got, err := client.ProbeServing(t.Context(), "my-api", token, "/healthz")
			if err != nil || got.URL != endpoint || got.HTTPStatus != 302 || got.DeploymentID != tc.observed || got.RequestID != tc.requestID {
				t.Fatalf("observed %+v, err=%v", got, err)
			}
		})
	}
}
