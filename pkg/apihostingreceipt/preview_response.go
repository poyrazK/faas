package apihostingreceipt

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

type NativePreviewCheck struct {
	Name           string    `json:"name"`
	Path           string    `json:"path,omitempty"`
	ContractSHA256 string    `json:"contract_sha256"`
	HTTPStatus     int       `json:"http_status"`
	Verified       bool      `json:"verified"`
	CheckedAt      time.Time `json:"checked_at"`
}

// ReadNativePreviewCheck projects the required, candidate-proven GET from
// the exact preview deployment's hosting receipt. Failure correlation stays
// separate because deployment readers do not necessarily have log access.
func ReadNativePreviewCheck(d api.DeploymentResponse) (*NativePreviewCheck, *PreviewResponseFailure) {
	if d.Kind != "preview" || d.PRNumber <= 0 || !api.ValidDeploymentResponseCheckID(d.ID) {
		return nil, nil
	}
	var stages struct {
		ContractSHA256 string `json:"preview_response_contract_sha256"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil || stages.ContractSHA256 == "" {
		return nil, nil
	}
	receipt, err := Decode(d.APIHostingReceipt)
	if err != nil || receipt.DeploymentID != d.ID || receipt.AppID != d.AppID || receipt.Source.Kind != d.Kind ||
		receipt.Source.CommitSHA != d.CommitSHA || receipt.Smoke.DeploymentID != d.ID ||
		receipt.Smoke.Authentication != AuthenticationPlatformChallenge {
		return nil, nil
	}
	marker, report := receipt.Smoke.PreviewResponseCheck, receipt.Smoke.VerificationContract
	if marker == nil || marker.Name == "" || marker.CheckedAt.IsZero() || report == nil ||
		report.ContractSHA256 != stages.ContractSHA256 || report.Environment != verifycontract.EnvironmentNonProduction {
		return nil, nil
	}
	for _, check := range report.Checks {
		if check.Name != marker.Name || !check.Required || check.Kind != verifycontract.KindHTTP {
			continue
		}
		if check.HTTPStatus < 200 || check.HTTPStatus > 599 {
			return nil, nil
		}
		verified := check.HTTPStatus < http.StatusMultipleChoices
		if verified {
			if check.Status != verifycontract.StatusPassed || report.Status != verifycontract.StatusPassed ||
				receipt.Smoke.Status != SmokeVerified || (d.Status != "live" && d.Status != "superseded") {
				return nil, nil
			}
		} else if check.Status != verifycontract.StatusFailed || receipt.Smoke.Status != SmokeFailed || d.Status != "failed" {
			return nil, nil
		}
		out := &NativePreviewCheck{Name: marker.Name, ContractSHA256: report.ContractSHA256, CheckedAt: marker.CheckedAt,
			HTTPStatus: check.HTTPStatus, Verified: verified}
		if api.ValidDeploymentResponseCheckPath(marker.Path) && !strings.Contains(marker.Path, "?") {
			out.Path = marker.Path
		}
		return out, marker.Failure
	}
	return nil, nil
}
