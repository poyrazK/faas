// adr: 20261224190100
package githubdgrpc_test

import (
	"context"
	"reflect"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
)

type agentResultSvc struct {
	githubdgrpc.UnimplementedService
	got []any
	err error
}

func (s *agentResultSvc) answer(got ...any) (githubdgrpc.AgentResult, error) {
	s.got = got
	return githubdgrpc.AgentResult{ID: 5, URL: "https://github.com/x"}, s.err
}

func (s *agentResultSvc) CreateAgentReview(_ context.Context, t githubdgrpc.AgentTarget, r api.AgentReview) (githubdgrpc.AgentResult, error) {
	return s.answer(t, r)
}

func (s *agentResultSvc) WriteAgentCheck(_ context.Context, t githubdgrpc.AgentTarget, name string, c api.AgentCheck) (githubdgrpc.AgentResult, error) {
	return s.answer(t, name, c)
}

func (s *agentResultSvc) OpenAgentPullRequest(_ context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	return s.answer(t, pr)
}

func (s *agentResultSvc) AgentSourceBlobs(_ context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, error) {
	s.got = []any{t, paths}
	return map[string]string{"a": "1"}, s.err
}

func (s *agentResultSvc) AgentSetupSource(_ context.Context, t githubdgrpc.AgentTarget, paths []string) (map[string]string, bool, error) {
	s.got = []any{t, paths}
	return map[string]string{"a": "1"}, true, s.err
}

func TestAgentSetupSourceRoundTrip(t *testing.T) {
	svc := &agentResultSvc{}
	client := commentClient(t, svc)
	target := githubdgrpc.AgentTarget{AccountID: "owner", InstallationID: 42, Repository: "acme/app", Commit: "c", Marker: "m"}
	got, trusted, err := client.AgentSetupSource(t.Context(), target, []string{"a"})
	if err != nil || !trusted || got["a"] != "1" || !reflect.DeepEqual(svc.got, []any{target, []string{"a"}}) {
		t.Fatalf("%v %v %v, request %+v", got, trusted, err, svc.got)
	}
}

func TestAgentSourceBlobsRoundTrip(t *testing.T) {
	svc := &agentResultSvc{}
	client, old := commentClient(t, svc), commentClient(t, githubdgrpc.UnimplementedService{})
	target := githubdgrpc.AgentTarget{AccountID: "owner", InstallationID: 42, Repository: "acme/app", Commit: "c", Marker: "m"}
	paths := []string{"a", "b"}
	if got, err := client.AgentSourceBlobs(t.Context(), target, paths); err != nil || got["a"] != "1" || len(got) != 1 || !reflect.DeepEqual(svc.got, []any{target, paths}) {
		t.Fatalf("%v %v, request %+v", got, err, svc.got)
	}
	svc.err = status.Error(codes.FailedPrecondition, "x")
	if _, err := client.AgentSourceBlobs(t.Context(), target, paths); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("the refusal became %v", err)
	}
	if _, err := old.AgentSourceBlobs(t.Context(), target, paths); status.Code(err) != codes.Unimplemented {
		t.Fatalf("a githubd without it: %v", err)
	}
}

func TestAgentResultRoundTrip(t *testing.T) {
	svc := &agentResultSvc{}
	client, old := commentClient(t, svc), commentClient(t, githubdgrpc.UnimplementedService{})
	target := githubdgrpc.AgentTarget{AccountID: "owner", InstallationID: 42, Repository: "acme/app", Number: 7, Commit: "c", Marker: "m"}
	review := api.AgentReview{Body: "b", Comments: []api.AgentReviewComment{{Path: "a", Line: 3, StartLine: 2, Side: "LEFT", Body: "c"}}}
	check := api.AgentCheck{Conclusion: "failure", Title: "t", Summary: "s"}
	pr := githubdgrpc.AgentPullRequest{Branch: "x", Title: "t", Body: "b", Base: "release", Files: []githubdgrpc.AgentFileChange{
		{Path: "a", Mode: "100644", Content: []byte("\xff")}, {Path: "b", Deleted: true}}}
	draft := pr
	draft.Draft = true
	for name, tc := range map[string]struct {
		call func(*githubdgrpc.Client) (githubdgrpc.AgentResult, error)
		want []any
	}{
		"review": {func(c *githubdgrpc.Client) (githubdgrpc.AgentResult, error) {
			return c.CreateAgentReview(t.Context(), target, review)
		}, []any{target, review}},
		"check": {func(c *githubdgrpc.Client) (githubdgrpc.AgentResult, error) {
			return c.WriteAgentCheck(t.Context(), target, "n", check)
		}, []any{target, "n", check}},
		"pull request": {func(c *githubdgrpc.Client) (githubdgrpc.AgentResult, error) {
			return c.OpenAgentPullRequest(t.Context(), target, pr)
		}, []any{target, pr}},
		"draft pull request": {func(c *githubdgrpc.Client) (githubdgrpc.AgentResult, error) {
			return c.OpenAgentPullRequest(t.Context(), target, draft)
		}, []any{target, draft}},
	} {
		svc.err = nil
		if got, err := tc.call(client); err != nil || got.ID != 5 || got.URL == "" || !reflect.DeepEqual(svc.got, tc.want) {
			t.Errorf("%s: %+v %v, request %+v", name, got, err, svc.got)
		}
		svc.err = status.Error(codes.FailedPrecondition, "x")
		if _, err := tc.call(client); status.Code(err) != codes.FailedPrecondition {
			t.Errorf("%s: the refusal became %v", name, err)
		}
		if _, err := tc.call(old); status.Code(err) != codes.Unimplemented {
			t.Errorf("%s: a githubd without it: %v", name, err)
		}
	}
}
