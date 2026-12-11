package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSubjectHash(t *testing.T) {
	// sha256("user-1")
	const want = "c6c289e49e9c05b2145860387b73bcb18df43fb09a1e4a4a9713c76c88bb541b"
	if got := api.SubjectHash("user-1"); got != want {
		t.Fatalf("SubjectHash = %s, want %s", got, want)
	}
	for _, tc := range []struct {
		h    string
		want bool
	}{
		{want, true},
		{strings.ToUpper(want), false},
		{want[:63], false},
		{want + "0", false},
		{strings.Repeat("g", 64), false},
		{"", false},
	} {
		if got := api.ValidSubjectHash(tc.h); got != tc.want {
			t.Errorf("ValidSubjectHash(%q) = %v, want %v", tc.h, got, tc.want)
		}
	}
}
