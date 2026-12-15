// Package previewrepro projects reproduction inputs from an exact preview deployment.
package previewrepro

import (
	"errors"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type DeploymentPlan struct {
	api.PreviewReproductionPlan
	RecordedCheck      *apihostingreceipt.NativePreviewCheck `json:"recorded_check,omitempty"`
	RecordedBuild      *apihostingreceipt.PreviewBuild       `json:"recorded_build,omitempty"`
	NodeVersion        string                                `json:"node_version,omitempty"`
	ReviewURL          string                                `json:"review_url,omitempty"`
	CheckCommand       string                                `json:"check_command,omitempty"`
	CheckFixCommand    string                                `json:"check_fix_command,omitempty"`
	CheckoutCommand    string                                `json:"checkout_command,omitempty"`
	StartRepairCommand string                                `json:"start_repair_command,omitempty"`
}

// UseReviewHost makes the copy commands use the exact deployment's review URL.
func (p *DeploymentPlan) UseReviewHost(host string) {
	if p == nil {
		return
	}
	link := api.PreviewDeploymentReviewURL(host, p.PreviewSlug, p.DeploymentID)
	if link == "" {
		return
	}
	p.ReviewURL = link
	p.Command = "gregale dev --local --from-preview " + safetext.ShellSingleQuote(link)
	if p.CheckCommand != "" {
		p.CheckCommand = p.Command + " --check"
	}
	if p.CheckFixCommand != "" {
		p.CheckFixCommand = p.Command + " --check-fix"
	}
	if p.RecordedBuild != nil {
		p.CheckCommand = "gregale preview check-build " + safetext.ShellSingleQuote(link)
		p.CheckFixCommand = p.CheckCommand + " --fix"
	}
	if p.CheckFixCommand != "" {
		p.CheckoutCommand = "gregale preview checkout " + safetext.ShellSingleQuote(link) + " --path ../" + p.PreviewSlug + "-repair"
		p.StartRepairCommand = p.CheckoutCommand + " --fetch --reproduce --json"
	}
}

// ForDeployment uses the selected release's source rather than the current
// head's workload directory or configuration report.
func ForDeployment(preview api.AppResponse, recordedRepo string, d api.DeploymentResponse) (*DeploymentPlan, error) {
	slug, err := api.PRPreviewSlug(preview.PreviewOfSlug, preview.PreviewPRNumber)
	if err != nil || slug != preview.Slug || preview.ID == "" || d.AppID != preview.ID || d.Kind != "preview" ||
		d.PRNumber != preview.PreviewPRNumber || (d.Scope != "" && d.Scope != api.DefaultEnvScope) ||
		!api.ValidDeploymentResponseCheckID(d.ID) || !api.ValidSourceConfigurationCommit(d.CommitSHA) {
		return nil, errors.New("the deployment does not belong to this recorded PR preview")
	}
	repo, ok := apihostingreceipt.PinnedPreviewRepository(d)
	root := d.SourceRoot
	if root == "" {
		root = "."
	}
	if !ok || !strings.EqualFold(repo, recordedRepo) || !api.ValidPreviewReproductionRoot(root) {
		return nil, errors.New("the deployment has no matching pinned GitHub source and workload directory")
	}
	plan := &DeploymentPlan{PreviewReproductionPlan: api.PreviewReproductionPlan{
		PreviewSlug: preview.Slug, ParentApp: preview.PreviewOfSlug, RepoFullName: repo, PRNumber: d.PRNumber,
		CommitSHA: d.CommitSHA, SourceRoot: root, DeploymentID: d.ID, RequiredKeys: []string{}, PostgresKeys: []string{},
		Command: fmt.Sprintf("gregale dev --local --from-preview %s --deployment %s", preview.Slug, d.ID),
	}}
	if check, _ := apihostingreceipt.ReadNativePreviewCheck(d); check != nil && check.Path != "" {
		plan.RecordedCheck = check
		plan.CheckCommand = plan.Command + " --check"
		if !check.Verified {
			plan.CheckFixCommand = plan.Command + " --check-fix"
		}
	} else if d.BuildPlan != nil && d.BuildPlan.Framework == "node" && d.BuildPlan.Class == "app" {
		if build := apihostingreceipt.ReadPreviewBuildFailure(d); build != nil {
			plan.RecordedBuild, plan.NodeVersion = build, d.BuildPlan.Version
		}
	}
	return plan, nil
}
