package preview_test

import (
	"errors"
	"testing"

	"github.com/gregale-dev/gregale-go/flags"
	"github.com/gregale-dev/gregale-go/preview"
)

// The deprecated preview names must stay the flags package's own types and
// values, so code that mixes the two import paths keeps compiling and errors.Is
// keeps matching (ADR-20261210122852 §3).
func TestPreviewFlagsAliasesAreTheFlagsPackage(t *testing.T) {
	var opts preview.GregaleFlagsOptions = flags.GregaleFlagsOptions{}
	var _ flags.GregaleFlagsOptions = opts
	var _ *flags.GregaleFlags = (*preview.GregaleFlags)(nil)
	var _ flags.FlagDecision = preview.FlagDecision{}
	var _ flags.TrackOptions = preview.TrackOptions{}
	if !errors.Is(preview.ErrFlagsClosed, flags.ErrFlagsClosed) || !errors.Is(preview.ErrFlagRequestMissing, flags.ErrFlagRequestMissing) {
		t.Fatal("preview flag errors must be the flags package's errors")
	}
	if preview.GregaleFlagEvidenceHeader != flags.GregaleFlagEvidenceHeader || preview.GregaleFlagCohortsHeader != flags.GregaleFlagCohortsHeader {
		t.Fatal("preview flag headers must match the flags package")
	}
}
