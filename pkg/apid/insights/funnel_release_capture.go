package insights

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

type FunnelReleaseCaptureScope struct {
	EnvironmentID string
	ReportID      string
	AlertID       string
	ActivationID  string
}

type FunnelReleaseCapture struct {
	api.FunnelReleaseComparisonEvidence
	Report *FunnelReleaseCaptureReport `json:"report,omitempty"`
}

type FunnelReleaseCaptureReport struct {
	Name  string                   `json:"name"`
	Query api.InsightFunnelRequest `json:"query"`
}

// SignFunnelReleaseCapture lets a later save use the exact comparison returned
// by the server. The client sends back the original encoded evidence.
func SignFunnelReleaseCapture(key []byte, scope FunnelReleaseCaptureScope, capture FunnelReleaseCapture) (string, error) {
	if len(key) == 0 {
		return "", errors.New("funnel release capture requires a signing key")
	}
	body, err := json.Marshal(capture)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + funnelReleaseCaptureTag(key, scope, payload), nil
}

func VerifyFunnelReleaseCapture(key []byte, scope FunnelReleaseCaptureScope, token string) (FunnelReleaseCapture, bool) {
	var capture FunnelReleaseCapture
	payload, tag, ok := strings.Cut(token, ".")
	if !ok || len(key) == 0 || !hmac.Equal([]byte(tag), []byte(funnelReleaseCaptureTag(key, scope, payload))) {
		return capture, false
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return capture, false
	}
	err = json.Unmarshal(body, &capture)
	return capture, err == nil
}

func funnelReleaseCaptureTag(key []byte, scope FunnelReleaseCaptureScope, payload string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "gregale:funnel-release-capture:v1\x00%s\x00%s\x00%s\x00%s\x00%s",
		scope.EnvironmentID, scope.ReportID, scope.AlertID, scope.ActivationID, payload)
	return hex.EncodeToString(mac.Sum(nil))
}
