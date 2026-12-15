package mcpmanagement

import (
	"context"
	"io"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

type previewFailureLookup struct {
	CommitSHA    string `json:"commit_sha" jsonschema:"Full failed commit SHA"`
	DeploymentID string `json:"deployment_id"`
	RequestID    string `json:"request_id,omitempty" jsonschema:"Original HTTP check request ID"`
}

type previewFailureEvidence struct {
	previewFailureLookup
	Source        string                                `json:"source"`
	BuildLog      []logEntry                            `json:"build_log,omitempty"`
	Truncated     bool                                  `json:"truncated,omitempty"`
	ResponseCheck *api.PreviewRequestEvidence           `json:"response_check,omitempty"`
	RecordedCheck *apihostingreceipt.NativePreviewCheck `json:"recorded_check,omitempty"`
}

func (m *management) readPreviewFailure(ctx context.Context, parentSlug, slug string, lookup previewFailureLookup, prepareFix bool) (any, error) {
	if !api.ValidSourceConfigurationCommit(lookup.CommitSHA) || !api.ValidDeploymentResponseCheckID(lookup.DeploymentID) {
		return nil, invalid("invalid_argument", "failure evidence requires the exact commit and deployment")
	}
	if err := validateSegment(slug, "preview"); err != nil {
		return nil, err
	}
	parent, err := m.consentedApp(ctx, parentSlug, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.loadPreviewOf(ctx, parentSlug, parent.ID, slug)
	if err != nil {
		return nil, err
	}
	number := preview.App.PreviewPRNumber
	if expectedSlug, err := api.PRPreviewSlug(parentSlug, number); err != nil || slug != expectedSlug || preview.App.ID == "" {
		return nil, invalid("invalid_target", "failure evidence requires a GitHub PR preview of the selected app")
	}
	d, err := m.client.GetDeployment(ctx, lookup.DeploymentID)
	if err != nil {
		return nil, err
	}
	if d.AppID != preview.App.ID || d.ID != lookup.DeploymentID || d.CommitSHA != lookup.CommitSHA ||
		d.Kind != "preview" || d.PRNumber != number || normalizedScope(d.Scope) != api.DefaultEnvScope || d.Status != "failed" {
		return nil, invalid("invalid_target", "the failed deployment does not match this preview and commit")
	}

	out := previewFailureEvidence{previewFailureLookup: lookup}
	var checkDiagnostic func(context.Context) error
	if lookup.RequestID == "" {
		out.Source = "build"
		out.BuildLog, out.Truncated, err = m.readPreviewBuildExcerpt(ctx, d.ID)
	} else {
		if !m.toolListedForContext(ctx, previewRequestEvidenceTool) {
			return nil, invalid("tool_not_available", "select the diagnose toolset to read retained response evidence")
		}
		var response api.PreviewRequestEvidence
		response, checkDiagnostic, err = m.readPreviewResponseFailure(ctx, parentSlug, lookup)
		out.Source, out.ResponseCheck = "response_check", &response
	}
	if err != nil {
		return nil, err
	}
	value := map[string]any{"preview_failure_evidence": out}
	if prepareFix {
		handoff, err := m.previewFixHandoff(ctx, preview.App, d, out)
		if err != nil {
			return nil, err
		}
		value = map[string]any{"preview_fix_handoff": handoff}
	}
	return &guardedRead{
		value: value,
		check: func(ctx context.Context) error {
			if !m.previewParentStillAllowed(ctx, parentSlug, parent.ID) {
				return invalid("app_access_denied", "the preview parent changed during the evidence read")
			}
			fresh, err := m.loadPreviewOf(ctx, parentSlug, parent.ID, slug)
			if err != nil || fresh.App.ID != preview.App.ID || fresh.App.PreviewPRNumber != number {
				return invalid("app_access_denied", "the preview identity changed during the evidence read")
			}
			if checkDiagnostic != nil {
				return checkDiagnostic(ctx)
			}
			return nil
		},
	}, nil
}

func (m *management) readPreviewResponseFailure(ctx context.Context, parent string, lookup previewFailureLookup) (api.PreviewRequestEvidence, func(context.Context) error, error) {
	result, err := m.readPreviewRequestEvidence(ctx, api.PreviewRequestLookup{
		App: parent, WorkloadApp: parent, DeploymentID: lookup.DeploymentID, RequestID: lookup.RequestID,
	})
	if err != nil {
		return result, nil, err
	}
	if result.CommitSHA != lookup.CommitSHA || result.HTTPStatus < http.StatusMultipleChoices ||
		result.HTTPStatus > 599 || result.Method != http.MethodGet {
		return result, nil, invalid("invalid_response", "response evidence does not match the selected failed check")
	}
	return result, m.guardedPreviewEvidence(result).check, nil
}

const buildExcerptLines = 12

func (m *management) readPreviewBuildExcerpt(ctx context.Context, deploymentID string) ([]logEntry, bool, error) {
	body, err := m.client.StreamDeploymentLogs(ctx, deploymentID, nil, 80, false)
	if err != nil {
		return nil, false, err
	}
	return m.readBuildExcerpt(ctx, body)
}

func (m *management) readBuildExcerpt(ctx context.Context, body io.ReadCloser) ([]logEntry, bool, error) {
	const maxBytes = 128 << 10
	defer func() { _ = body.Close() }()
	source := &countingReader{r: io.LimitReader(body, maxBytes)}
	logs, err := decodeLogStream(ctx, source, buildExcerptLines, m.clean, nil)
	return logs.Items, logs.Truncated || source.n == maxBytes, err
}
