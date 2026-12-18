package routeprobe

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

// ServingTokenHeader asks the gateway to attest its normal routing decision.
// Unlike a route probe, it neither chooses a target nor supplies app auth.
const ServingTokenHeader = "X-Faas-Serving-Probe-Token"

// ServingRequestHeader carries an upstream response's gateway request ID
// authenticated by the same private, short-lived challenge.
const ServingRequestHeader = "X-Faas-Serving-Probe-Request"

type ServingResult struct {
	URL          string
	DeploymentID string
	RequestID    string
	HTTPStatus   int
}

func (c Client) ProbeServing(ctx context.Context, slug, token, path string) (ServingResult, error) {
	var result ServingResult
	if !api.ValidAppSlug(slug) || !api.ValidProbePath(path) || strings.TrimSpace(c.AppsDomain) == "" || token == "" {
		return result, errors.New("invalid serving probe target")
	}
	host := slug + "." + strings.Trim(c.AppsDomain, ".")
	origin := url.URL{Scheme: "https", Host: host}
	result.URL = origin.String() + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, result.URL, nil)
	if err != nil {
		return result, err
	}
	req.Header.Set(ServingTokenHeader, token)
	req.Header.Set("Cache-Control", "no-cache, no-store")
	req.Header.Set("User-Agent", "gregale-production-check/1")
	client := http.Client{Timeout: api.RouteHealthProbeRequestTimeout}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return result, err
	}
	defer func() { _ = resp.Body.Close() }()
	result.HTTPStatus = resp.StatusCode
	id := resp.Header.Get(api.DeploymentIDHeader)
	if api.ValidDeploymentResponseCheckID(id) &&
		resp.Header.Get(apihostingreceipt.ServedResponseHeader) == apihostingreceipt.CandidateResponseProof(id, token) {
		result.DeploymentID = id
		result.RequestID = attestedProbeRequestID(resp.Header, id, token)
	}
	return result, nil
}

func attestedProbeRequestID(header http.Header, deploymentID, token string) string {
	if values := header.Values(ServingRequestHeader); len(values) == 1 {
		requestID, _, ok := strings.Cut(values[0], ".")
		if ok && api.ValidPromotionServingRequestID(requestID) &&
			hmac.Equal([]byte(values[0]), []byte(ServingRequestEvidence(deploymentID, requestID, token))) {
			return requestID
		}
	}
	return ""
}

func ServingRequestEvidence(deploymentID, requestID, token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	_, _ = mac.Write([]byte("gregale-serving-request:" + deploymentID + ":" + requestID))
	return requestID + "." + hex.EncodeToString(mac.Sum(nil))
}
