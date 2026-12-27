package githubd

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type compareClient func(*http.Request) (*http.Response, error)

func (f compareClient) Do(r *http.Request) (*http.Response, error) { return f(r) }

// adr: 20261225190000
func TestCompareCommits(t *testing.T) {
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	status, body := http.StatusOK, `{"total_commits":2,"behind_by":3,"files":[{"filename":"x"}],"commits":[
		{"sha":"`+head+`","commit":{"message":"One","author":{"name":"Ada","email":"ada@example.com"}},"author":null},
		{"sha":"`+base+`","commit":{"message":"Two","author":{"name":"Zoe"}},"author":{"login":"zoe"}}]}`
	client := compareClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/repos/acme/shop/compare/"+base+"..."+head || r.URL.RawQuery != "" || r.Header.Get("Authorization") == "" {
			t.Errorf("request = %s", r.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	got, err := CompareCommits(context.Background(), client, "token", "acme/shop", base, head)
	if err != nil || got.Total != 2 || got.Behind != 3 || len(got.Commits) != 2 || got.Commits[0].Author != "Ada" || got.Commits[1].Author != "zoe" {
		t.Fatalf("comparison = %+v, %v", got, err)
	}
	status = http.StatusNotFound
	if _, err := CompareCommits(context.Background(), client, "token", "acme/shop", base, head); !errors.Is(err, ErrCommitsNotFound) {
		t.Errorf("missing commit = %v", err)
	}
	status, body = http.StatusOK, "{"
	if _, err := CompareCommits(context.Background(), client, "token", "acme/shop", base, head); err == nil {
		t.Error("a cut-off answer passed")
	}
	if _, err := CompareCommits(context.Background(), client, "token", "acme/shop", "main", head); err == nil {
		t.Error("a branch name passed as a commit")
	}
}
