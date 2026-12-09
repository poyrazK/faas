package middleware

import "net/http"

func allowsGitHubCIDeployRequest(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	switch r.Pattern {
	case "POST /v1/apps/{slug}/source-review", "POST /v1/apps/{slug}/deployments/source-ref":
		return r.Method == http.MethodPost
	default:
		return false
	}
}
