package apidserver

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// stagedContextsOverLimit returns why a staged build archive that carries
// local build.additional_contexts (ADR-20261209090000) is refused: with them
// it must still fit the plan's source tarball limit. It returns "" otherwise.
func stagedContextsOverLimit(app state.App, stagedBytes int64, plan api.Plan) string {
	if len(app.Manifest.DockerfileBuild.LocalContextDirs()) == 0 {
		return ""
	}
	limitMB := api.MustLimitsFor(plan).SourceTarballMaxMB
	if stagedBytes <= int64(limitMB)<<20 {
		return ""
	}
	return fmt.Sprintf("the build context with its additional contexts is %d MB; the limit is %d MB "+
		"(https://gregale.dev/docs/container-compatibility#named-build-contexts)", (stagedBytes+(1<<20)-1)>>20, limitMB)
}
