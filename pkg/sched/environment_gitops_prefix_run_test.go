package sched_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

type prefixRunReaderFake struct {
	prefixErr, listingErr error
}

func (f prefixRunReaderFake) JobInputPrefix(context.Context, string, string) (state.JobInputPrefix, error) {
	return state.JobInputPrefix{}, f.prefixErr
}

func (f prefixRunReaderFake) JobPrefixListingForDispatch(context.Context, string) (state.JobPrefixListing, error) {
	return state.JobPrefixListing{}, f.listingErr
}

// adr: 20261211103408 amendment 1 — a transient store error while proving a
// GitOps prefix run is returned for retry, never read as "not a prefix run"
// (which would fail the run as a binding contract mismatch).
func TestEnvironmentGitOpsPrefixRunLookupErrors(t *testing.T) {
	blip := errors.New("connection reset")
	intent := state.EnvironmentWorkloadIntent{Schedule: &api.EnvironmentJobSchedule{InputPrefix: &api.EnvironmentJobInputPrefix{Bucket: "uploads"}}}
	for _, tc := range []struct {
		name    string
		fake    prefixRunReaderFake
		wantErr bool
	}{
		{name: "no stored prefix", fake: prefixRunReaderFake{prefixErr: state.ErrNotFound}},
		{name: "no listing", fake: prefixRunReaderFake{listingErr: state.ErrNotFound}},
		{name: "prefix lookup fails", fake: prefixRunReaderFake{prefixErr: blip}, wantErr: true},
		{name: "listing lookup fails", fake: prefixRunReaderFake{listingErr: blip}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ok, err := sched.EnvironmentGitOpsPrefixRunFrom(t.Context(), tc.fake, state.Job{}, state.JobRun{}, intent)
			if ok || errors.Is(err, blip) != tc.wantErr {
				t.Fatalf("prefix run = %v, %v; want error %v", ok, err, tc.wantErr)
			}
		})
	}
}
