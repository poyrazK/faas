package api

// SandboxPackageRulesFeature marks a sealed credential set and a broker
// registration with package rules: a node or a proxy from before them refuses
// the set instead of running the session without its rules
// (ADR-20270101150000 §5).
const SandboxPackageRulesFeature = "package_rules"

// What happens to a package on the malware list. Report records what block
// would have refused.
const (
	SandboxPackageMalwareOff    = "off"
	SandboxPackageMalwareReport = "report"
	SandboxPackageMalwareBlock  = "block"
)

// SandboxPackages are rules for the npm and PyPI packages a sandbox session
// installs (ADR-20270101150000). On a create or a network update they are the
// session's own, which can make the account's stricter and never weaker; an
// empty field leaves the account's.
type SandboxPackages struct {
	// Malware is off, report or block: what happens to a package on the public
	// list of malicious packages. Empty is the platform's default.
	Malware string `json:"malware,omitempty"`
	// MinAgeDays refuses versions published less than this many days ago, up
	// to SandboxPackageMinAgeDaysMax. 0 is no age rule.
	MinAgeDays int `json:"min_age_days,omitempty"`
	// AgeExempt are packages the age rule skips: npm:<name>[@<version>] or
	// pypi:<name>[@<version>].
	AgeExempt []string `json:"age_exempt,omitempty"`
	// Deny are packages refused whatever their age, in the same form.
	Deny []string `json:"deny,omitempty"`
}

// SandboxPackagePolicy is the account's package rules for every web and
// registries session, as GET and PUT /v1/sandbox-package-policy answer them.
type SandboxPackagePolicy struct {
	SandboxPackages
	// Effective is what a session without rules of its own starts with: the
	// account's rules over the platform's default.
	Effective SandboxPackages `json:"effective"`
}
