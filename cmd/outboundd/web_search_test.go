package main

import "testing"

func TestWebSearchDark(t *testing.T) {
	for _, v := range []string{"", "0", "true", "1"} {
		t.Setenv("FAAS_AGENT_WEB_SEARCH", v)
		if webSearchEnabled() != (v == "1") {
			t.Errorf("unexpected web search state for %q", v)
		}
	}
}
