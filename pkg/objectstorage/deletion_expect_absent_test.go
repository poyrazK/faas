package objectstorage

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestExpectAbsentDeletionHead(t *testing.T) {
	version := func(id string, latest, marker bool) ListedObjectVersion {
		return ListedObjectVersion{Object: Object{Key: "key"}, ProviderVersionID: id, IsLatest: latest, DeleteMarker: marker}
	}
	for _, test := range []struct {
		name    string
		entries []ListedObjectVersion
		want    error
	}{
		{name: "no history"},
		{name: "noncurrent only", entries: []ListedObjectVersion{version("old", false, false)}},
		{name: "latest delete marker", entries: []ListedObjectVersion{version("marker", true, true), version("old", false, false)}},
		{name: "live current", entries: []ListedObjectVersion{version("live", true, false)}, want: ErrConflict},
		{name: "live over marker", entries: []ListedObjectVersion{version("live", true, false), version("marker", false, true)}, want: ErrConflict},
		{name: "two latest", entries: []ListedObjectVersion{version("a", true, true), version("b", true, true)}, want: ErrUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := DeletionService{}.verifyExpectedDeletionHead(t.Context(), state.ObjectBucket{},
				state.ObjectDeletion{ExpectedCurrentVersionID: api.ObjectDeletionExpectAbsent}, test.entries)
			if test.want == nil && err != nil || test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
}

func TestExpectedDeletionHeadUnknownVersionConflicts(t *testing.T) {
	err := DeletionService{Store: state.NewMemStore()}.verifyExpectedDeletionHead(t.Context(), state.ObjectBucket{},
		state.ObjectDeletion{ExpectedCurrentVersionID: uuid.NewString()}, []ListedObjectVersion{
			{Object: Object{Key: "key"}, ProviderVersionID: "live", IsLatest: true},
		})
	if !errors.Is(err, ErrConflict) || errors.Is(err, state.ErrNotFound) {
		t.Fatalf("an unknown expected version must fail the precondition, got %v", err)
	}
}
