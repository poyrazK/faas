package deploymentrebuild

import (
	"github.com/onebox-faas/faas/pkg/api"
)

type OpenResult struct {
	Status    string                     `json:"status"`
	SourceURL string                     `json:"source_url"`
	Choices   []api.ReleaseRebuildChoice `json:"choices"`
	More      bool                       `json:"more,omitempty"`
	Preview   *api.ReleasePreview        `json:"preview,omitempty"`
}

func OpenLookup(result api.ReleaseRebuildLookup) OpenResult {
	status := "choose_rebuild"
	if result.Preview != nil {
		status = "preview_release"
	} else if len(result.Choices) == 0 && !result.More {
		status = "not_found"
	}
	return OpenResult{Status: status, SourceURL: result.SourceURL, Choices: result.Choices, More: result.More, Preview: result.Preview}
}

func MatchesChoice(watch Watch, choice api.ReleaseRebuildChoice) bool {
	return watch.ID == choice.RebuildID && watch.OriginalDeploymentID == choice.OriginalDeploymentID &&
		watch.App == choice.App && watch.CommitSHA == choice.CommitSHA && watch.CacheMode == choice.CacheMode &&
		(choice.DeploymentID == "" || watch.DeploymentID == choice.DeploymentID) &&
		(choice.BuildID == "" || watch.BuildID == choice.BuildID)
}
