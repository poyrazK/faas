package api

import (
	"fmt"
	"net/http"
)

// ErrReleaseIngressMismatch refuses a release that would share traffic with a
// serving release whose public ingress differs. The gateway cannot route an
// app whose serving releases disagree on it, so every request would fail.
func ErrReleaseIngressMismatch(app, candidate, serving string) *Problem {
	return NewProblem(http.StatusConflict, CodeReleaseIngressMismatch, "Releases use different public proxies",
		fmt.Sprintf("Public traffic to this release of %s would enter through %s, and the serving release uses %s. Two releases can share traffic only when these match; otherwise the app would stop answering requests.", app, candidate, serving)).
		WithHint("To change the proxy, move all traffic at once: deploy with `--rollout immediate`, or give a waiting release 100% of the traffic. To keep the canary, deploy the same primary_ingress companion and port as the serving release.").
		WithDocs(docsBase + "/companions#changing-the-proxy")
}
