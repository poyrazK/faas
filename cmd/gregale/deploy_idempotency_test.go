package main_test

import (
	"github.com/onebox-faas/faas/cmd/gregale"
	"strings"
	"testing"
)

func TestDeployIdempotencyKeyIsStableForTheSameIntent(t *testing.T) {
	intent := main.DeployIdempotencyIntent{Slug: "demo", Shape: main.ShapeApp, SourceSHA256: "abc123"}
	first, err := main.DeployIdempotencyKey("", intent)
	if err != nil {
		t.Fatalf("first key: %v", err)
	}
	second, err := main.DeployIdempotencyKey("", intent)
	if err != nil {
		t.Fatalf("second key: %v", err)
	}
	if first != second {
		t.Fatalf("same intent produced different keys: %q vs %q", first, second)
	}
	intent.SourceSHA256 = "different"
	third, err := main.DeployIdempotencyKey("", intent)
	if err != nil {
		t.Fatalf("changed key: %v", err)
	}
	if first == third {
		t.Fatalf("different source digest reused key %q", first)
	}
	if !strings.HasPrefix(first, "gregale-deploy-") {
		t.Fatalf("default key = %q, want gregale-deploy- prefix", first)
	}
}

func TestDeployIdempotencyKeyValidatesExplicitKeysAndScopesOperations(t *testing.T) {
	key, err := main.DeployIdempotencyKey("  release-42  ", main.DeployIdempotencyIntent{})
	if err != nil {
		t.Fatalf("explicit key: %v", err)
	}
	if key != "release-42" {
		t.Fatalf("explicit key = %q, want release-42", key)
	}
	if _, err := main.DeployIdempotencyKey("bad\nkey", main.DeployIdempotencyIntent{}); err == nil {
		t.Fatal("control character key unexpectedly accepted")
	}
	if _, err := main.DeployIdempotencyKey(strings.Repeat("x", main.MaxDeployIdempotencyKeyLength+1), main.DeployIdempotencyIntent{}); err == nil {
		t.Fatal("overlong key unexpectedly accepted")
	}

	multipart := main.DeployOperationIdempotencyKey(key, "multipart")
	json := main.DeployOperationIdempotencyKey(key, "json")
	if multipart == json || multipart == "" || json == "" {
		t.Fatalf("operation keys not distinct: multipart=%q json=%q", multipart, json)
	}
	if got := main.DeployOperationIdempotencyKey(key, "multipart"); got != multipart {
		t.Fatalf("operation key not deterministic: %q vs %q", multipart, got)
	}
	if len(multipart) > main.MaxDeployIdempotencyKeyLength {
		t.Fatalf("operation key length = %d, want <= %d", len(multipart), main.MaxDeployIdempotencyKeyLength)
	}
}

func TestDeployIdempotencyMutableRefsAndSecretBundles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		intent main.DeployIdempotencyIntent
		stable bool
	}{
		{"branch", main.DeployIdempotencyIntent{Repo: "acme/demo", Ref: "main"}, false},
		{"tag", main.DeployIdempotencyIntent{Repo: "acme/demo", Ref: "v1.0"}, false},
		{"short SHA", main.DeployIdempotencyIntent{Repo: "acme/demo", Ref: "abcdef1"}, false},
		{"commit", main.DeployIdempotencyIntent{Repo: "acme/demo", Ref: strings.Repeat("a", 40)}, true},
		{"secrets", main.DeployIdempotencyIntent{SourceSHA256: "abc", HasSecrets: true}, false},
		{"image tag", main.DeployIdempotencyIntent{Image: "ghcr.io/acme/app:latest"}, false},
		{"untagged image", main.DeployIdempotencyIntent{Image: "ghcr.io/acme/app"}, false},
		{"image digest", main.DeployIdempotencyIntent{Image: "ghcr.io/acme/app@sha256:" + strings.Repeat("b", 64)}, true},
		{"tag and digest", main.DeployIdempotencyIntent{Image: "ghcr.io/acme/app:v1@sha256:" + strings.Repeat("c", 64)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first, err := main.DeployIdempotencyKey("", tc.intent)
			if err != nil {
				t.Fatal(err)
			}
			second, err := main.DeployIdempotencyKey("", tc.intent)
			if err != nil {
				t.Fatal(err)
			}
			if (first == second) != tc.stable {
				t.Fatalf("keys equal=%v, want %v", first == second, tc.stable)
			}
			for i := 0; i < 2; i++ {
				key, err := main.DeployIdempotencyKey("release-42", tc.intent)
				if err != nil || key != "release-42" {
					t.Fatalf("explicit key=%q err=%v", key, err)
				}
			}
		})
	}
}

// `mcp server deploy` stages a zero-traffic candidate. Repeating it after a
// failed check resumes that candidate; repeating it after the candidate was
// promoted must build a new one, not replay the release that now serves
// (production journey, 2026-12-30: "became live with 100% production traffic;
// expected 0%").
func TestDeployIdempotencyKeyFollowsTheReplacedDeployment(t *testing.T) {
	key := func(replaces string) string {
		t.Helper()
		got, err := main.DeployIdempotencyKey("", main.DeployIdempotencyIntent{Slug: "demo", Shape: main.ShapeApp, SourceSHA256: "abc123", Replaces: replaces})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if key("dep-1") != key("dep-1") {
		t.Error("a retry against the same serving deployment changed its key")
	}
	if key("") == key("dep-1") || key("dep-1") == key("dep-2") {
		t.Error("a deploy after a promotion reuses the promoted deployment's key")
	}
}
