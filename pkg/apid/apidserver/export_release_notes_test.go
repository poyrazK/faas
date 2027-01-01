package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
)

type releaseNotesGithubd struct{ stubGithubdClient }

func (releaseNotesGithubd) MintInstallationToken(context.Context, string, int64) (string, time.Time, error) {
	return "install-token", time.Now().Add(time.Hour), nil
}

// SetReleaseNotesGitHub answers release note comparisons with compare.
func SetReleaseNotesGitHub(e TestEnv, compare releasenotes.CompareFunc) {
	e.s.githubd, e.s.compareCommits = releaseNotesGithubd{}, compare
}
