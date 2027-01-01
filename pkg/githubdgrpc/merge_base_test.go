package githubdgrpc_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
)

// GetMergeBase answers the base it was asked for, or "main" for a refused one.
func (s *streamSvc) GetMergeBase(_ context.Context, account string, installation int64, repository, base, head string) (string, error) {
	if account != "owner" || installation != 77 || repository != "octo/api" || head != strings.Repeat("b", 40) {
		return "main", nil
	}
	return base, nil
}

func TestMergeBaseRoundTrip(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	_, client := newStreamServer(t, &streamSvc{})
	if got, err := client.GetMergeBase(t.Context(), "owner", 77, "octo/api", base, head); err != nil || got != base {
		t.Fatalf("merge base %q, %v", got, err)
	}
	if got, err := client.GetMergeBase(t.Context(), "other", 77, "octo/api", base, head); err == nil {
		t.Fatalf("a branch name passed for a commit: %q", got)
	}
	if _, err := newServer(t).GetMergeBase(t.Context(), &githubdpb.GetMergeBaseRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("an older service answered %v", err)
	}
}

func (s *streamSvc) GetBranchProtection(_ context.Context, account string, installation int64, repository, branch string) (protected, found bool, err error) {
	if account != "owner" || installation != 77 || repository != "octo/api" {
		return false, false, errors.New("wrong request")
	}
	return branch == "main", branch != "gone", nil
}

func TestBranchProtectionRoundTrip(t *testing.T) {
	_, client := newStreamServer(t, &streamSvc{})
	for branch, want := range map[string][2]bool{"main": {true, true}, "next": {false, true}, "gone": {false, false}} {
		if protected, found, err := client.GetBranchProtection(t.Context(), "owner", 77, "octo/api", branch); err != nil || [2]bool{protected, found} != want {
			t.Errorf("%s: protected %t, found %t, %v", branch, protected, found, err)
		}
	}
	if _, _, err := client.GetBranchProtection(t.Context(), "other", 77, "octo/api", "main"); err == nil {
		t.Error("a failed lookup passed for an answer")
	}
	if _, err := newServer(t).GetBranchProtection(t.Context(), &githubdpb.GetBranchHeadRequest{}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("an older service answered %v", err)
	}
}
