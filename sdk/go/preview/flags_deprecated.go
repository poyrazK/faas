package preview

import "github.com/gregale-dev/gregale-go/flags"

// The flags client moved to package flags when feature flags entered beta
// (ADR-20261210122852 §3). These aliases keep existing imports compiling for
// at least one release cycle after the beta release.

// Deprecated: use flags.GregaleFlags.
type GregaleFlags = flags.GregaleFlags

// Deprecated: use flags.GregaleFlagsOptions.
type GregaleFlagsOptions = flags.GregaleFlagsOptions

// Deprecated: use flags.GregaleFlagsTransport.
type GregaleFlagsTransport = flags.GregaleFlagsTransport

// Deprecated: use flags.FlagDecision.
type FlagDecision = flags.FlagDecision

// Deprecated: use flags.FlagDecisionOrigin.
type FlagDecisionOrigin = flags.FlagDecisionOrigin

// Deprecated: use flags.FlagEvidence.
type FlagEvidence = flags.FlagEvidence

// Deprecated: use flags.TrackOptions.
type TrackOptions = flags.TrackOptions

// NewGregaleFlags creates a flags client.
//
// Deprecated: use flags.NewGregaleFlags.
func NewGregaleFlags(options GregaleFlagsOptions) (*GregaleFlags, error) {
	return flags.NewGregaleFlags(options)
}

// Deprecated: use the constants of package flags.
const (
	GregaleFlagEvidenceHeader   = flags.GregaleFlagEvidenceHeader
	GregaleFlagCustomerHeader   = flags.GregaleFlagCustomerHeader
	GregaleFlagContextHeader    = flags.GregaleFlagContextHeader
	GregaleClientCountryHeader  = flags.GregaleClientCountryHeader
	GregaleClientUAFamilyHeader = flags.GregaleClientUAFamilyHeader
	GregaleFlagKillsHeader      = flags.GregaleFlagKillsHeader
	GregaleFlagCohortsHeader    = flags.GregaleFlagCohortsHeader
)

// Deprecated: use the errors of package flags. errors.Is matches either name.
var (
	ErrFlagRequestMissing = flags.ErrFlagRequestMissing
	ErrFlagsClosed        = flags.ErrFlagsClosed
)
