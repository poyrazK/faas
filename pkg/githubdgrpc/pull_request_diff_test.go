// adr: 20261027090010
package githubdgrpc_test

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

type pullRequestDiffSvc struct {
	streamSvc
	query githubdgrpc.PullRequestDiffQuery
	diff  githubdgrpc.PullRequestDiff
	err   error
}

func (s *pullRequestDiffSvc) GetPullRequestDiff(_ context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	s.query = q
	return s.diff, s.err
}

func TestGetPullRequestDiffRoundTrip(t *testing.T) {
	svc := &pullRequestDiffSvc{diff: githubdgrpc.PullRequestDiff{Title: "t", Body: "b", BaseRef: "main", BaseSHA: "1", HeadSHA: "2",
		Diff: bytes.Repeat([]byte("x"), api.AgentPullRequestDiffMaxBytes), Truncated: true, TooLarge: true}}
	client := newDiffClient(t, svc)
	q := githubdgrpc.PullRequestDiffQuery{AccountID: "acct", InstallationID: 42, Repository: "octo/api", Number: 7, HeadSHA: "2", MaxDiffBytes: 9}
	got, err := client.GetPullRequestDiff(t.Context(), q)
	if err != nil || svc.query != q || !reflect.DeepEqual(got, svc.diff) {
		t.Fatalf("query %+v, err %v", svc.query, err)
	}
	svc.err = status.Error(codes.NotFound, "no such pull request")
	if _, err := client.GetPullRequestDiff(t.Context(), q); status.Code(err) != codes.NotFound {
		t.Fatalf("not found became %v", err)
	}
	if _, err := newDiffClient(t, &streamSvc{}).GetPullRequestDiff(t.Context(), q); status.Code(err) != codes.Unimplemented {
		t.Fatalf("a service without diffs: %v", err)
	}
}

func newDiffClient(t *testing.T, svc githubdgrpc.Service) *githubdgrpc.Client {
	t.Helper()
	_, client := newStreamServer(t, svc)
	return client
}
