package apidserver_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/logarchive"
)

type fakeBucketLister struct{ err error }

func (f fakeBucketLister) ListObjectKeys(context.Context, string, string, int) ([]string, string, error) {
	return nil, "", f.err
}

func TestLogArchiveBucketReachable(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"listed", nil, true},
		{"no such bucket", &logarchive.Permanent{StatusCode: 404}, false},
		{"access denied", &logarchive.Permanent{StatusCode: 403}, false},
		{"transient", errors.New("dial tcp: i/o timeout"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := apidserver.LogArchiveBucketReachable(context.Background(), fakeBucketLister{tc.err}, "b", log)
			if got != tc.want {
				t.Fatalf("reachable = %v, want %v", got, tc.want)
			}
		})
	}
}
