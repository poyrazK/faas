package journeys

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// TestEnvExec covers `gregale env exec` (ADR-20261128195037 §3) on the shared
// probe: a non-production scope's sealed and plain values reach a local
// child process, and production is refused by the CLI and by apid.
//
// Opening values needs the account's authenticator: set
// GREGALE_E2E_TOTP_SECRET to the base32 secret the test account enrolled
// with. Without it only the checks that send no code run, so the journey
// never spends the account's code attempts (10 per 15 minutes, reset only by
// a correct code). With it, the wrong-code check is followed by a correct
// code, which resets the count.
func TestEnvExec(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	slug, _ := tg.sharedProbe(t)
	scope := tg.slug("exec")
	const sealedKey, plainKey = "E2E_EXEC_SEALED", "E2E_EXEC_PLAIN"
	sealedValue := "sealed-" + tg.runID
	plainValue := "plain-" + tg.runID
	tg.addSensitive(sealedValue)
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		for _, args := range [][]string{
			{"env", "unset", "--app", slug, "--scope", scope, sealedKey},
			{"env", "unset", "--app", slug, "--scope", scope, "--plain", plainKey},
		} {
			if res := tg.run(t, time.Minute, args...); res.exit != 0 && res.problemCode() != "not_found" {
				t.Logf("warning: cleanup %s: %s", strings.Join(args, " "), tg.redact(res.problem()))
			}
		}
	})
	// The CLI refuses production locally, so this sends nothing; it also
	// tells whether this CLI has `env exec` at all.
	prod := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", "production", "--mfa-code", "000000", "--", "true")
	if msg := strings.ToLower(prod.problem()); prod.exit != 0 && strings.Contains(msg, "unknown") && strings.Contains(msg, "command") {
		t.Skip("this CLI has no `env exec` (a release before #8282)")
	}
	s := newStory(t)

	s.step("production_refused_by_cli", func(t *testing.T) {
		res := prod
		if res.exit == 0 || res.problemCode() != "env_exec_production_refused" {
			t.Fatalf("production exec = exit %d, %s; want env_exec_production_refused", res.exit, tg.redact(res.problem()))
		}
	})
	s.step("set_values", func(t *testing.T) {
		tg.ok(t, time.Minute, "env", "set", "--app", slug, "--scope", scope, sealedKey+"="+sealedValue)
		tg.ok(t, time.Minute, "env", "set", "--app", slug, "--scope", scope, "--plain", plainKey+"="+plainValue)
	})
	s.check("code_required", func(t *testing.T) {
		// No terminal and no --mfa-code: the CLI asks for the flag instead of
		// prompting or calling the API.
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--", "true")
		if res.exit == 0 || !strings.Contains(string(res.stderr), "--mfa-code") {
			t.Fatalf("exec without a code = exit %d, %s; want a --mfa-code hint", res.exit, tg.redact(res.problem()))
		}
	})
	totp := &totpClock{secret: os.Getenv("GREGALE_E2E_TOTP_SECRET")}
	if totp.secret == "" {
		s.check("exec_runs", func(t *testing.T) {
			t.Skip("set GREGALE_E2E_TOTP_SECRET to the test account's authenticator secret to open values")
		})
		return
	}
	s.check("wrong_code_refused", func(t *testing.T) {
		res := tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--mfa-code", totp.wrong(t), "--", "true")
		if strings.Contains(string(res.stdout)+string(res.stderr), sealedValue) {
			t.Fatal("refused exec disclosed a sealed value")
		}
		skipEnvExecUnservable(t, res.problemCode())
		if res.exit == 0 || res.problemCode() != "mfa_invalid_code" {
			t.Fatalf("wrong code = exit %d, %s; want mfa_invalid_code", res.exit, tg.redact(res.problem()))
		}
	})
	s.step("exec_runs", func(t *testing.T) {
		run := func() cliResult {
			return tg.run(t, time.Minute, "env", "exec", "--app", slug, "--env", scope, "--mfa-code", totp.fresh(t), "--",
				"sh", "-c", `printf '%s|%s' "$`+sealedKey+`" "$`+plainKey+`"`)
		}
		res := run()
		if res.problemCode() == "mfa_invalid_code" && strings.Contains(res.problem(), "already used") {
			// Someone else used this window's code (another run, or a person
			// signing in to the test account): wait for the next one.
			totp.used()
			res = run()
		}
		skipEnvExecUnservable(t, res.problemCode())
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
	s.check("production_refused_by_apid", func(t *testing.T) {
		// The CLI refuses production before calling; this checks apid's own
		// refusal with a valid code, which the CLI never sends.
		if tg.token == "" {
			t.Skip("needs GREGALE_E2E_TOKEN (a full-access key) for a raw API call")
		}
		status, body := tg.envExecRaw(t, slug, "production", totp.fresh(t))
		if status != http.StatusForbidden || !strings.Contains(body, "env_exec_production_refused") {
			t.Fatalf("raw production exec = %d %s; want 403 env_exec_production_refused", status, tg.redact(tail(body, 500)))
		}
	})
}

// envExecRaw calls POST /v1/apps/{slug}/env/exec directly with an
// authenticator code and returns the status and body.
func (tg *target) envExecRaw(t *testing.T, slug, scope, code string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, tg.api+"/v1/apps/"+url.PathEscape(slug)+"/env/exec?scope="+url.QueryEscape(scope), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tg.token)
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	req.Header.Set("Gregale-MFA-Code", code)
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatal(err)
	}
	var problem struct{ Code string }
	if json.Unmarshal(b, &problem) == nil {
		skipEnvExecUnservable(t, problem.Code)
	}
	return resp.StatusCode, string(b)
}

// skipEnvExecUnservable skips when the target cannot serve env exec to this
// journey's credential, rather than failing:
//   - not_found: an apid from a release before #8282 has no route (the scope
//     itself exists, set_values wrote it);
//   - env_exec_unavailable: the operator flag faas_env_exec_enabled is off;
//   - env_exec_session_required / step_up_required: the credential is not the
//     person's own full-access key (a limited key, or a cli-login session that
//     takes the browser step-up path).
func skipEnvExecUnservable(t *testing.T, code string) {
	t.Helper()
	switch code {
	case "not_found":
		t.Skip("this apid has no env exec route (a release before #8282)")
	case "env_exec_unavailable":
		t.Skip("env exec is not enabled on this target (faas_env_exec_enabled)")
	case "env_exec_session_required", "step_up_required":
		t.Skipf("env exec needs the person's own full-access key with a code (%s)", code)
	}
}

// totpClock hands out authenticator codes without reusing a 30-second
// window: apid accepts each window's code once per account.
type totpClock struct {
	secret   string
	lastStep int64
}

func totpStep(now time.Time) int64 { return now.Unix() / 30 }

// fresh waits for a window after the last one used and returns its code.
func (c *totpClock) fresh(t *testing.T) string {
	t.Helper()
	for totpStep(time.Now()) <= c.lastStep {
		time.Sleep(time.Until(time.Unix((c.lastStep+1)*30, 0)) + 200*time.Millisecond)
	}
	now := time.Now()
	c.lastStep = totpStep(now)
	return totpCode(t, c.secret, now)
}

// used marks the current window as taken by someone else.
func (c *totpClock) used() { c.lastStep = max(c.lastStep, totpStep(time.Now())) }

// wrong is a six-digit code that is not valid in the current, previous or
// next window.
func (c *totpClock) wrong(t *testing.T) string {
	t.Helper()
	now := time.Now()
	valid := map[string]bool{}
	for _, d := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		valid[totpCode(t, c.secret, now.Add(d))] = true
	}
	for _, code := range []string{"000000", "111111", "222222", "333333"} {
		if !valid[code] {
			return code
		}
	}
	t.Fatal("no invalid code found")
	return ""
}

// totpCode is the RFC 6238 code (SHA-1, 30 s, 6 digits) for secret at now.
func totpCode(t *testing.T, secret string, now time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.ReplaceAll(strings.TrimRight(secret, "="), " ", "")))
	if err != nil {
		t.Fatalf("GREGALE_E2E_TOTP_SECRET is not base32: %v", err)
	}
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(totpStep(now)))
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
