package mcpmanagement

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewregression"
)

type previewRegressionArgs struct {
	previewregression.Request
	Changes    bool `json:"changes,omitempty" jsonschema:"Diff the confirmed passing and failing releases"`
	FixHandoff bool `json:"fix_handoff,omitempty" jsonschema:"Read the first failure repair handoff and diff"`
}

func (m *management) findPreviewRegression(ctx context.Context, app, slug string, request previewRegressionArgs) (any, error) {
	if err := request.Validate(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	parent, err := m.consentedApp(ctx, app, false)
	if err != nil {
		return nil, err
	}
	preview, err := m.loadPreviewOf(ctx, app, parent.ID, slug)
	if err != nil {
		return nil, err
	}
	result, err := previewregression.Find(ctx, m.client, preview.App, request.Request, "")
	if errors.Is(err, previewregression.ErrInvalidTarget) {
		return nil, invalid("invalid_argument", err.Error())
	}
	if err != nil {
		return nil, err
	}
	if request.Changes || request.FixHandoff {
		result.ReadChanges(ctx, m.client)
	}
	value := map[string]any{"preview_regression": result}
	if request.FixHandoff && result.FirstFailing != nil {
		handoff, err := m.regressionFixHandoff(ctx, preview.App, result)
		if err != nil {
			value["preview_fix_handoff_status"] = "unavailable"
		} else {
			value["preview_fix_handoff"] = handoff
		}
	}
	return &guardedRead{
		value: value,
		check: func(ctx context.Context) error {
			if !m.previewParentStillAllowed(ctx, app, parent.ID) {
				return invalid("app_access_denied", "the preview parent changed during the regression lookup")
			}
			fresh, err := m.loadPreviewOf(ctx, app, parent.ID, slug)
			if err != nil || fresh.App.ID != preview.App.ID || fresh.App.PreviewPRNumber != preview.App.PreviewPRNumber {
				return invalid("app_access_denied", "the preview identity changed during the regression lookup")
			}
			return nil
		},
	}, nil
}

func (m *management) regressionFixHandoff(ctx context.Context, preview api.AppResponse, result previewregression.Result) (previewFixHandoff, error) {
	failed, err := m.client.GetDeployment(ctx, result.FirstFailing.DeploymentID)
	if err != nil {
		return previewFixHandoff{}, err
	}
	check := result.FirstFailureCheck(preview, failed)
	if check == nil {
		return previewFixHandoff{}, invalid("invalid_target", "the first failing release's recorded check changed")
	}
	evidence := previewFailureEvidence{
		previewFailureLookup: previewFailureLookup{DeploymentID: failed.ID, CommitSHA: failed.CommitSHA},
		Source:               "recorded_http_check", RecordedCheck: check,
	}
	handoff, err := m.previewFixHandoff(ctx, preview, failed, evidence)
	handoff.ReleaseDiff = result.ReleaseDiff
	return handoff, err
}
