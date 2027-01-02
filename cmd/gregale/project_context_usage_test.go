package main

import (
	"strings"
	"testing"
)

func TestNeedsProjectUsage(t *testing.T) {
	without := needsProjectUsage("insight saved compare", "", " and a saved insight KEY")
	if !strings.HasPrefix(without, "gregale insight saved compare needs --project (or a linked checkout) and a saved insight KEY\n") ||
		!strings.Contains(without, "`gregale project add-app APP APP`") {
		t.Fatalf("usage without a project = %q", without)
	}
	if flag := needsProjectUsage("flag set", "", " and a flag KEY"); !strings.Contains(flag, "`gregale flag init KEY`") {
		t.Fatalf("flag usage without a project = %q", flag)
	}
	if with := needsProjectUsage("flag set", "shop", " and a flag KEY"); strings.Contains(with, "No project yet") {
		t.Fatalf("usage with a project = %q", with)
	}
}
