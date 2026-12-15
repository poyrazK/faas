package mcpmanagement

import (
	"context"
	"maps"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const previewRequestEvidenceTool = "gregale_get_preview_request_evidence"

type previewRequestEvidenceArgs struct {
	App          string `json:"app,omitempty"`
	WorkloadApp  string `json:"workload_app,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	URL          string `json:"url,omitempty" jsonschema:"Signed-in request evidence link or managed preview URL for a public request ID"`
	RequestID    string `json:"request_id,omitempty" jsonschema:"Required for a managed preview URL or exact app selectors. Omit for a signed-in evidence link."`
}

func (m *management) getPreviewRequestEvidence(ctx context.Context, args previewRequestEvidenceArgs) (any, error) {
	if args.URL != "" {
		return m.previewRequestEvidenceByURL(ctx, args)
	}
	lookup := api.PreviewRequestLookup{App: args.App, WorkloadApp: args.WorkloadApp, DeploymentID: args.DeploymentID, RequestID: args.RequestID}
	evidence, err := m.readPreviewRequestEvidence(ctx, lookup)
	if err != nil {
		return nil, err
	}
	return m.guardedPreviewEvidence(evidence), nil
}

func (m *management) readPreviewRequestEvidence(ctx context.Context, lookup api.PreviewRequestLookup) (api.PreviewRequestEvidence, error) {
	if err := lookup.Validate(); err != nil {
		return api.PreviewRequestEvidence{}, invalid("invalid_argument", err.Error())
	}
	parent, workload, err := m.previewDiagnosticApps(ctx, lookup.App, lookup.WorkloadApp)
	if err != nil {
		return api.PreviewRequestEvidence{}, err
	}
	evidence, err := m.client.GetPreviewRequestEvidence(ctx, lookup)
	if err != nil {
		return api.PreviewRequestEvidence{}, err
	}
	if evidence.AppID != parent || evidence.WorkloadAppID != workload {
		return api.PreviewRequestEvidence{}, invalid("request_access_denied", "diagnostic app identity changed")
	}
	return evidence, nil
}

func (m *management) previewDiagnosticApps(ctx context.Context, root, member string) (string, string, error) {
	parent, err := m.requestApp(ctx, root)
	if err != nil {
		return "", "", err
	}
	if member == root {
		return parent.ID, parent.ID, nil
	}
	workload, err := m.requestApp(ctx, member)
	return parent.ID, workload.ID, err
}

func (m *management) guardedPreviewEvidence(evidence api.PreviewRequestEvidence) *guardedRead {
	return &guardedRead{value: evidence, check: func(ctx context.Context) error {
		parent, workload, err := m.previewDiagnosticApps(ctx, evidence.App, evidence.WorkloadApp)
		if err != nil {
			return err
		}
		if evidence.AppID != parent || evidence.WorkloadAppID != workload {
			return invalid("request_access_denied", "diagnostic app identity changed")
		}
		return nil
	}}
}

func (m *management) previewRequestEvidenceByURL(ctx context.Context, args previewRequestEvidenceArgs) (any, error) {
	if args.App != "" || args.WorkloadApp != "" || args.DeploymentID != "" {
		return nil, invalid("invalid_argument", "use url or the exact app, workload and deployment")
	}
	lookup := api.PreviewRequestURLLookup{URL: args.URL, RequestID: args.RequestID}
	if args.RequestID == "" {
		if _, _, err := api.ParsePreviewRequestEvidenceURL(args.URL); err != nil {
			return nil, invalid("invalid_argument", err.Error())
		}
	} else if _, err := lookup.Host(); err != nil {
		return nil, invalid("invalid_argument", err.Error())
	}
	if m.opts.Environments != nil {
		for slug, id := range m.opts.Environments.RequestReadApps {
			if m.requestReadAllowed(slug, id) {
				lookup.AllowedAppIDs = append(lookup.AllowedAppIDs, id)
			}
		}
		slices.Sort(lookup.AllowedAppIDs)
	} else if m.opts.AllowedApps != nil {
		lookup.AllowedAppIDs = slices.Sorted(maps.Values(m.opts.AllowedApps))
	}
	if len(lookup.AllowedAppIDs) == 0 && (m.opts.Environments != nil || m.opts.AllowedApps != nil) {
		return nil, invalid("request_access_denied", "preview diagnostics require per-app consent")
	}
	evidence, err := m.client.GetPreviewRequestEvidenceByURL(ctx, lookup)
	if err != nil {
		return nil, err
	}
	return m.guardedPreviewEvidence(evidence), nil
}
