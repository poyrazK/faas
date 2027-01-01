package main

import (
	"strings"
	"testing"
)

func TestNeedsProjectUsage(t *testing.T) {
	without := needsProjectUsage("insight saved compare", "", " and a saved insight KEY")
	if !strings.HasPrefix(without, "gregale insight saved compare needs --project (or a linked checkout) and a saved insight KEY\n") ||
		!strings.Contains(without, "gregale deploy --project --project-slug APP --adopt") {
		t.Fatalf("usage without a project = %q", without)
	}
	if with := needsProjectUsage("flag set", "shop", " and a flag KEY"); strings.Contains(with, "No project yet") {
		t.Fatalf("usage with a project = %q", with)
	}
}
