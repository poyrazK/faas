package featurehints

// Project apply reports configuration-only changes separately from accepted
// deployment builds. The preview also notes that apply-only secrets can add
// build targets without exposing the secret keys or values.
const (
	IDProjectConfigurationOnly = "project-configuration-only"
	IDProjectApplyOnlySecrets  = "project-apply-only-secrets"
	IDProjectPathRoutes        = "project-path-routes"
)
