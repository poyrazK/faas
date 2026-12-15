package main_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// Release and seed output is printed unasked, so it lands in CI logs; on
// rc.401 a migration's echoed DATABASE_URL showed its password (2026-12-09).
func TestRedactCommandOutput(t *testing.T) {
	for _, tc := range []struct {
		name, line, want, secret string
	}{
		{"url", "dial postgres://app:s3cret@db:5432/app failed", "dial postgres://app:[redacted]@db:5432/app failed", "s3cret"},
		{"raw @ in password", "postgres://app:p@ss@db:5432/app", "postgres://app:[redacted]@db:5432/app", "p@ss"},
		{"escaped / in password", "postgres://app:ab%2Fcd@db/app", "postgres://app:[redacted]@db/app", "ab%2Fcd"},
		{"port and @ in query kept", "GET https://api.example.com:8080/p?u=a@b", "GET https://api.example.com:8080/p?u=a@b", ""},
		{"keyword dsn", "host=db user=app password=s3cret dbname=app", "host=db user=app password=[redacted] dbname=app", "s3cret"},
		{"env dump", "PGPASSWORD=s3cret", "PGPASSWORD=[redacted]", "s3cret"},
		{"yaml style", "DATABASE_PASSWORD: s3cret", "DATABASE_PASSWORD: [redacted]", "s3cret"},
		{"quoted", `api_key="abc def"`, `api_key=[redacted]`, "abc def"},
		{"plain error kept", `Error: relation "widgets" does not exist`, `Error: relation "widgets" does not exist`, ""},
		{"user-only url kept", "https://user@example.com/x", "https://user@example.com/x", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := main.RedactCommandOutput(tc.line)
			if got != tc.want {
				t.Fatalf("redact(%q) = %q, want %q", tc.line, got, tc.want)
			}
			if tc.secret != "" && strings.Contains(got, tc.secret) {
				t.Fatalf("redact(%q) leaks %q", tc.line, tc.secret)
			}
		})
	}
}

// A truncated tail can begin inside a connection string, where no pattern
// sees the scheme; that partial first line is left out.
func TestReleaseOutputDropsPartialFirstLineWhenTruncated(t *testing.T) {
	stderr := "app_user:s3cret@db.internal:5432/app\nError: boom"
	got := strings.Join(main.ReleaseOutputLines("", stderr, true), "\n")
	if strings.Contains(got, "s3cret") || !strings.Contains(got, "Error: boom") {
		t.Fatalf("truncated output = %q", got)
	}
	full := strings.Join(main.ReleaseOutputLines("", "first line\nError: boom", false), "\n")
	if !strings.Contains(full, "first line") {
		t.Fatalf("untruncated output dropped its first line: %q", full)
	}
}
