package main_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestPageLoadProblem(t *testing.T) {
	tests := []struct {
		name, output string
		want         int // 0: not a page-load failure
		retry        bool
	}{
		{"site error with an empty body", "could not load https://httpbin.org/status/500: net::ERR_HTTP_RESPONSE_CODE_FAILURE", http.StatusUnprocessableEntity, false},
		{"name does not resolve", "could not load https://nope.example/: net::ERR_NAME_NOT_RESOLVED\n", http.StatusUnprocessableEntity, false},
		{"connection reset", "could not load https://a.example/: net::ERR_CONNECTION_RESET", http.StatusBadGateway, true},
		{"timed out", "could not load https://a.example/x?y=1: net::ERR_TIMED_OUT", http.StatusBadGateway, true},
		{"another failure", "no element matches selector \"#nope\"", 0, false},
		{"empty", "", 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := main.PageLoadProblem("The browser action failed", tc.output)
			if tc.want == 0 {
				if got != nil {
					t.Fatalf("pageLoadProblem(%q) = %+v, want nil", tc.output, got.Problem)
				}
				return
			}
			if got == nil {
				t.Fatalf("pageLoadProblem(%q) = nil", tc.output)
			}
			p := got.Problem
			if p.Status != tc.want || p.Code != "page_load_failed" || p.Retryable == nil || *p.Retryable != tc.retry {
				t.Fatalf("pageLoadProblem(%q) = status %d code %q retryable %v; want %d page_load_failed %v",
					tc.output, p.Status, p.Code, p.Retryable, tc.want, tc.retry)
			}
		})
	}
}

func TestHumanControlProblem(t *testing.T) {
	held, other := 75, 1
	msg := "a person is controlling this browser in its live view; take a snapshot after they hand back\n"
	got := main.HumanControlProblem("A person holds the browser", msg, &held)
	if got == nil || got.Problem.Status != http.StatusConflict || got.Problem.Code != "browser_human_control" ||
		got.Problem.Retryable == nil || !*got.Problem.Retryable || got.Problem.Detail != msg[:len(msg)-1] {
		t.Fatalf("exit 75 = %+v, want a retryable 409 browser_human_control", got)
	}
	for _, code := range []*int{nil, &other} {
		if p := main.HumanControlProblem("x", msg, code); p != nil {
			t.Errorf("exit %v = %+v, want nil", code, p.Problem)
		}
	}
}
