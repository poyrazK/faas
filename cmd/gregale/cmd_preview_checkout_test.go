package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func TestPreviewCheckoutPinsSourceAndPreservesOriginal(t *testing.T) {
	source := initTestRepo(t)
	mustGit(t, source, "remote", "add", "origin", "https://user:fixture-only@github.com/octo/shop")
	mustGit(t, source, "remote", "set-url", "--push", "origin", "git@github.com:octo/shop.git")
	failed, err := resolveHEAD(source)
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, source, "commit", "--allow-empty", "-qm", "newer head")
	head, err := resolveHEAD(source)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(source, "README.md")
	if err := os.WriteFile(file, []byte("keep the local edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plan := &previewrepro.DeploymentPlan{PreviewReproductionPlan: api.PreviewReproductionPlan{
		RepoFullName: "octo/shop", CommitSHA: failed, SourceRoot: ".", PreviewSlug: "pr-42-shop",
		DeploymentID: strings.Repeat("d", 32),
	}, CheckCommand: "recorded", CheckFixCommand: "fix"}
	plan.UseReviewHost("gregale.dev")
	destination := filepath.Join(t.TempDir(), "repair checkout")
	receipt, err := preparePreviewCheckout(t.Context(), source, destination, plan, true)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.CommitSHA != failed || receipt.DeploymentID != plan.DeploymentID || receipt.WorkloadDirectory != receipt.CheckoutPath ||
		!strings.HasSuffix(receipt.CheckCommand, " --path '"+receipt.CheckoutPath+"'") {
		t.Fatalf("checkout receipt = %+v", receipt)
	}
	if data, err := os.ReadFile(filepath.Join(destination, "README.md")); err != nil || string(data) != "hello\n" {
		t.Fatalf("repair checkout did not start at the original commit: %q (%v)", data, err)
	}
	origin, err := gitRemoteOrigin(destination)
	if err != nil || origin != "https://github.com/octo/shop" {
		t.Fatalf("checkout origin = %q (%v)", origin, err)
	}
	push, err := runGitCmd(destination, "remote", "get-url", "--push", "origin")
	if err != nil || strings.TrimSpace(push) != "git@github.com:octo/shop.git" {
		t.Fatalf("checkout push URL = %q (%v)", push, err)
	}
	if _, err := preparePreviewCheckout(t.Context(), source, destination, plan, false); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("existing repair checkout returned %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveHEAD(source); err != nil || got != head {
		t.Fatalf("source HEAD changed to %q (%v)", got, err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "keep the local edit\n" {
		t.Fatalf("source edit changed to %q (%v)", data, err)
	}
	plan.CommitSHA = strings.Repeat("f", 40)
	missing := filepath.Join(t.TempDir(), "missing commit")
	if _, err := preparePreviewCheckout(t.Context(), source, missing, plan, false); err == nil || !strings.Contains(err.Error(), "fetch commit "+plan.CommitSHA) {
		t.Fatalf("missing commit returned %v", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing commit left a checkout: %v", err)
	}
}

func TestPreviewCheckoutRejectsGitHubFetchRewrite(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	config := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(config, []byte(`[url "https://example.test/"]
	insteadOf = https://github.com/
`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	plan := &previewrepro.DeploymentPlan{PreviewReproductionPlan: api.PreviewReproductionPlan{
		RepoFullName: "octo/shop", CommitSHA: strings.Repeat("a", 40), SourceRoot: ".",
	}}
	path := filepath.Join(dir, "repair")
	got, err := preparePreviewCheckout(t.Context(), "", path, plan, true)
	if err == nil || !strings.Contains(err.Error(), plan.CommitSHA) ||
		!strings.Contains(err.Error(), "Git HTTPS configuration") || got.CheckoutPath != "" {
		t.Fatalf("expected an exact-commit Git configuration error, got %+v (%v)", got, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("rejected Git URL rewrite left a checkout: %v", err)
	}
}
