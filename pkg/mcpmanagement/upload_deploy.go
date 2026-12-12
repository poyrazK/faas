package mcpmanagement

import (
	"context"
	"os"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

const defaultSourceLimit = 100 << 20

type createUploadArgs struct {
	App string `json:"app" jsonschema:"App slug to deploy the upload to; created on apply if missing"`
}

type planUploadDeployArgs struct {
	App         string       `json:"app" jsonschema:"App slug; created on apply if missing"`
	Reason      string       `json:"reason" jsonschema:"Reason, up to 280 characters"`
	UploadID    string       `json:"upload_id,omitempty" jsonschema:"ID from gregale_create_source_upload"`
	Files       []inlineFile `json:"files,omitempty" jsonschema:"Inline alternative: up to 200 files and 96 KiB"`
	CreateOnly  bool         `json:"create_only,omitempty" jsonschema:"Create the app without deploying"`
	FirstDeploy bool         `json:"first_deploy,omitempty" jsonschema:"Resume with gregale_continue_first_deploy. Requires an undeployed app."`
}

// registerUploadDeploys lists remote deploys on a hosted grant with write
// consent (ADR-20261026195952).
func registerUploadDeploys(s *mcp.Server, m *management) {
	if m.opts.uploads == nil || m.opts.LocalCLI == nil || !m.remote() || !m.opts.AllowWrites {
		return
	}
	registerTool(s, m, "gregale_create_source_upload", "Get a 15-minute .tar.gz upload URL and command. Pass upload_id to gregale_plan_upload_deploy.", false, m.createSourceUpload)
	register(s, m, "gregale_plan_upload_deploy", "Review uploaded or inline source for one app. Pins the files and release state. Apply stages a serving app at 0%. With first_deploy, continue by plan ID after approval.", m.planUploadDeploy)
	registerTool(s, m, "gregale_apply_upload_deploy", "Deploy reviewed source and create the app if planned. May incur costs. Reuse the plan ID and follow gregale_wait_deployment.", false, m.applyLocalDeploy)
	registerTool(s, m, continueFirstDeployTool, "Resume a first deploy by plan ID. Set apply after review or approval. Repeat with the same ID and path to verify the exact live release, including private apps. The GET may wake the app and incur costs.", false, m.continueFirstDeploy)
}

func (m *management) createSourceUpload(ctx context.Context, args createUploadArgs) (any, error) {
	if !api.ValidAppSlug(args.App) {
		return nil, invalid("invalid_argument", "app must be a valid Gregale app slug")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	limit := int64(defaultSourceLimit)
	if limits, ok := api.LimitsFor(api.Plan(account.Plan)); ok && limits.SourceTarballMaxMB > 0 {
		limit = int64(limits.SourceTarballMaxMB) << 20
	}
	up, url, err := m.opts.uploads.create(m.opts.grantID, account.ID, args.App, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"upload_id":  up.id,
		"upload_url": url,
		"method":     "PUT",
		"max_bytes":  limit,
		"expires_at": up.expires.Format(time.RFC3339),
		"command":    "tar -czf - --exclude=.git --exclude=.gregale --exclude=node_modules . | curl --fail -T - '" + url + "'",
		"next":       "Run command in the project directory, then call gregale_plan_upload_deploy with this upload_id. Links, devices and .git are refused.",
	}, nil
}

func (m *management) planUploadDeploy(ctx context.Context, args planUploadDeployArgs) (any, error) {
	if err := validateReason(args.App, args.Reason); err != nil {
		return nil, err
	}
	if !api.ValidAppSlug(args.App) {
		return nil, invalid("invalid_argument", "app must be a valid Gregale app slug")
	}
	if (args.UploadID == "") == (len(args.Files) == 0) {
		return nil, invalid("invalid_argument", "pass either upload_id or files")
	}
	if args.FirstDeploy && args.CreateOnly {
		return nil, invalid("invalid_argument", "first_deploy requires a source deployment")
	}
	deployArgs := planLocalDeployArgs{uploaded: true, firstDeploy: args.FirstDeploy, App: args.App, Reason: args.Reason, CreateOnly: args.CreateOnly}
	target, err := m.preflightDirectoryDeploy(ctx, deployArgs)
	if err != nil {
		return nil, err
	}
	dir, err := m.uploadedProject(args.App, args.UploadID, args.Files)
	if err != nil {
		return nil, err
	}
	deployArgs.Path = dir
	plan, err := m.planDirDeployWithTarget(ctx, dir, deployArgs, target)
	if err != nil {
		m.opts.uploads.removeDir(dir)
		return nil, err
	}
	return plan, nil
}

// Both hosted deployment workflows consume the same connection-bound upload
// or bounded inline source. Neither accepts a management-host path.
func (m *management) uploadedProject(app, uploadID string, files []inlineFile) (string, error) {
	var dir string
	if uploadID != "" {
		up, archive, err := m.opts.uploads.take(m.opts.grantID, uploadID)
		if err != nil {
			return "", err
		}
		if up.app != app || up.accountID != m.opts.accountID && m.opts.accountID != "" {
			_ = os.Remove(archive)
			return "", invalid("invalid_argument", "this upload belongs to another app or account")
		}
		// The reviewed source takes over the consumed upload's reservation.
		dir, err = m.opts.uploads.newDir(up.accountID, up.maxBytes*unpackFactor)
		if err != nil {
			_ = os.Remove(archive)
			return "", err
		}
		err = extractUpload(archive, dir, up.maxBytes*unpackFactor)
		_ = os.Remove(archive)
		if err != nil {
			m.opts.uploads.removeDir(dir)
			return "", invalid("invalid_upload", err.Error())
		}
	} else {
		accountID := m.opts.accountID
		if accountID == "" {
			accountID = "grant:" + m.opts.grantID
		}
		var err error
		dir, err = m.opts.uploads.newDir(accountID, maxInlineBytes)
		if err != nil {
			return "", err
		}
		if err := writeInlineFiles(dir, files); err != nil {
			m.opts.uploads.removeDir(dir)
			return "", invalid("invalid_argument", err.Error())
		}
	}
	return dir, nil
}
