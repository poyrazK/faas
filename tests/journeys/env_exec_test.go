package journeys

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestEnvExec covers `gregale env exec` (ADR-20261128195037 §3) on the shared
// probe: a non-production scope's sealed and plain values reach a local
// child process, production is refused before any code is asked for, and a
// key without a current authenticator code is refused.
//
// The run itself needs the account's authenticator: set
// GREGALE_E2E_TOTP_SECRET to the base32 secret the test account enrolled
// with. Without it the journey checks only the refusals. A wrong code counts
// toward the account's attempt limit, so the journey sends at most one.
func TestEnvExec(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	slug, _ := tg.sharedProbe(t)
	scope := tg.slug("exec")
	const sealedKey, plainKey = "E2E_EXEC_SEALED", "E2E_EXEC_PLAIN"
	sealedValue := "sealed-" + tg.runID
	plainValue := "plain-" + tg.runID
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		for _, args := range [][]string{
			{"env", "unset", "--app", slug, "--scope", scope, sealedKey},
			{"env", "unset", "--app", slug, "--scope", scope, plainKey},
		} {
			if res := tg.run(t, time.Minute, args...); res.exit != 0 {
				t.Logf("warning: cleanup %s: %s", strings.Join(args[:2], " "), tg.redact(res.problem()))
			}
		}
	})
	s := newStory(t)

	s.step("set_values", func(t *testing.T) {
		tg.ok(t, time.Minute, "env", "set", "--app", slug, "--scope", scope, sealedKey+"="+sealedValue)
		tg.ok(t, time.Minute, "env", "set", "--app", slug, "--scope", scope, "--plain", plainKey+"="+plainValue)
	})
	s.check("production_refused", func(t *testing.T) {
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", "production", "--mfa-code", "000000", "--", "true")
		if res.exit == 0 || res.problemCode() != "env_exec_production_refused" {
			t.Fatalf("production exec = exit %d, %s; want env_exec_production_refused", res.exit, tg.redact(res.problem()))
		}
	})
	s.check("code_required", func(t *testing.T) {
		// No terminal and no --mfa-code: the CLI asks for the flag instead of
		// prompting or calling the API.
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--", "true")
		if res.exit == 0 || !strings.Contains(string(res.stderr), "--mfa-code") {
			t.Fatalf("exec without a code = exit %d, %s; want a --mfa-code hint", res.exit, tg.redact(res.problem()))
		}
	})
	totpSecret := os.Getenv("GREGALE_E2E_TOTP_SECRET")
	s.check("wrong_code_refused", func(t *testing.T) {
		code := "000000"
		if totpSecret != "" {
			// Not the current code, nor a neighbouring window's.
			code = otherThanCurrent(t, totpSecret)
		}
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--mfa-code", code, "--", "true")
		if strings.Contains(string(res.stdout)+string(res.stderr), sealedValue) {
			t.Fatal("refused exec disclosed a sealed value")
		}
		// An account without an authenticator answers mfa_required; one with
		// it (GREGALE_E2E_TOTP_SECRET set) must answer mfa_invalid_code.
		switch got := res.problemCode(); {
		case res.exit == 0:
			t.Fatal("exec ran with a wrong code")
		case got == "mfa_invalid_code", totpSecret == "" && got == "mfa_required":
		default:
			t.Fatalf("wrong code = %s; want mfa_invalid_code", tg.redact(res.problem()))
		}
	})
	s.check("exec_runs", func(t *testing.T) {
		if totpSecret == "" {
			t.Skip("set GREGALE_E2E_TOTP_SECRET to the test account's authenticator secret to run env exec")
		}
		code := totpCode(t, totpSecret, time.Now())
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--mfa-code", code, "--",
			"sh", "-c", `printf '%s|%s' "$`+sealedKey+`" "$`+plainKey+`"`)
		if res.exit != 0 {
			t.Fatalf("env exec failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		if got, want := string(res.stdout), sealedValue+"|"+plainValue; got != want {
			t.Fatalf("child saw %q; want %q", tg.redact(got), tg.redact(want))
		}
		if strings.Contains(string(res.stderr), sealedValue) {
			t.Fatal("env exec printed a sealed value on stderr")
		}
	})
}

// totpCode is the RFC 6238 code (SHA-1, 30 s, 6 digits) for secret at now.
func totpCode(t *testing.T, secret string, now time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.ReplaceAll(strings.TrimRight(secret, "="), " ", "")))
	if err != nil {
		t.Fatalf("GREGALE_E2E_TOTP_SECRET is not base32: %v", err)
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(now.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1_000_000)
}

// TestTOTPCodeMatchesRFC6238 checks totpCode offline against the RFC 6238
// SHA-1 vectors (secret "12345678901234567890"), last six digits.
func TestTOTPCodeMatchesRFC6238(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	for unix, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		if got := totpCode(t, secret, time.Unix(unix, 0)); got != want {
			t.Errorf("T=%d: %s, want %s", unix, got, want)
		}
	}
}

// otherThanCurrent is a six-digit code that is not valid in the current,
// previous or next 30-second window.
func otherThanCurrent(t *testing.T, secret string) string {
	t.Helper()
	now := time.Now()
	valid := map[string]bool{}
	for _, d := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		valid[totpCode(t, secret, now.Add(d))] = true
	}
	for _, c := range []string{"000000", "111111", "222222", "333333"} {
		if !valid[c] {
			return c
		}
	}
	t.Fatal("no invalid code found")
	return ""
}
