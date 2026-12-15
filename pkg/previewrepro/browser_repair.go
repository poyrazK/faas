package previewrepro

import (
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// BrowserRepair identifies the recorded inputs needed for a local replay.
func BrowserRepair(root string, check api.PreviewBrowserCheck) bool {
	if check.Outcome != api.PreviewBrowserCheckFailed || !api.ValidDeploymentResponseCheckID(check.ID) ||
		!api.ValidAgentRepository(check.Repository) || !api.ValidSourceConfigurationCommit(check.CommitSHA) ||
		!api.ValidBrowserCheckSpec(check.Spec) || !api.ValidBrowserSpecDigest(check.SpecSHA256) ||
		!api.ValidPreviewBrowserCheckTitle(check.FirstFailure) ||
		len(check.Workloads) == 0 || len(check.ObservedWorkloads) != len(check.Workloads) {
		return false
	}
	foundRoot := false
	seen := make(map[string]bool, len(check.Workloads))
	for _, workload := range check.Workloads {
		if !api.ValidAppSlug(workload.ParentApp) || !api.ValidPreviewAppSlug(workload.Preview) ||
			!api.ValidDeploymentResponseCheckID(workload.DeploymentID) || !api.ValidSourceConfigurationCommit(workload.CommitSHA) ||
			seen[workload.ParentApp] {
			return false
		}
		seen[workload.ParentApp] = true
		foundRoot = foundRoot || workload.Preview == root
	}
	observed := make(map[string]bool, len(check.ObservedWorkloads))
	for _, id := range check.ObservedWorkloads {
		observed[id] = true
	}
	for _, workload := range check.Workloads {
		if !observed[workload.DeploymentID] {
			return false
		}
	}
	return foundRoot && len(observed) == len(check.Workloads)
}

func BrowserRepairCommand(root string, check api.PreviewBrowserCheck) string {
	if !BrowserRepair(root, check) {
		return ""
	}
	return "gregale --json preview checkout " + root + " --browser-check " + check.ID +
		" --path " + safetext.ShellSingleQuote("../"+root+"-browser-"+check.ID[:8]) + " --fetch --reproduce"
}

func BrowserRepairURL(host, root string, check api.PreviewBrowserCheck) string {
	if !BrowserRepair(root, check) {
		return ""
	}
	for _, workload := range check.Workloads {
		if workload.Preview != root {
			continue
		}
		link, err := url.Parse(api.PreviewDeploymentReviewURL(host, root, workload.DeploymentID))
		if err != nil || link.Host == "" {
			return ""
		}
		link.RawQuery = url.Values{"reproduce_browser": {check.ID}}.Encode()
		link.Fragment = "preview-browser-reproduction"
		return link.String()
	}
	return ""
}
