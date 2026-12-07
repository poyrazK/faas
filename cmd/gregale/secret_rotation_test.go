// adr: 20261205144951
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func secretRotationServer(t *testing.T) *[]secretGroupCall {
	return secretRotationServerWith(t, false)
}

// secretRotationServerWith fakes the API; with policyFails, every policy
// write is refused as over the policy limit.
func secretRotationServerWith(t *testing.T, policyFails bool) *[]secretGroupCall {
	t.Helper()
	var mu sync.Mutex
	calls := []secretGroupCall{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		mu.Lock()
		calls = append(calls, secretGroupCall{r.Method, r.URL.RequestURI(), body.String()})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch path := r.URL.Path; {
		case policyFails && r.Method == http.MethodPut && (strings.HasSuffix(path, "/secret-rotation-policies") || strings.HasSuffix(path, "/rotation")):
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(api.ErrSecretRotationPolicyLimitReached(api.SecretRotationPolicyCountMax))
		case strings.HasPrefix(path, "/v1/apps/") && strings.HasSuffix(path, "/rotation") && r.Method == http.MethodPut:
			var req api.SetSecretRotationPolicyRequest
			_ = json.Unmarshal(body.Bytes(), &req)
			_ = json.NewEncoder(w).Encode(api.SecretRotationPolicy{Kind: "app", EveryDays: req.EveryDays})
		case strings.HasPrefix(path, "/v1/apps/") && strings.HasSuffix(path, "/rotation") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(path, "/secret-rotation-policies") && r.Method == http.MethodPut:
			var req api.SetSecretRotationPolicyRequest
			_ = json.Unmarshal(body.Bytes(), &req)
			_ = json.NewEncoder(w).Encode(api.SecretRotationPolicy{Kind: "app", SecretRotationTarget: req.SecretRotationTarget, EveryDays: req.EveryDays})
		case strings.HasSuffix(path, "/secret-rotation-policies") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(path, "/secret-rotation-policies"):
			_ = json.NewEncoder(w).Encode(api.SecretRotationPoliciesResponse{DefaultDays: 180, Limit: 5000, Policies: []api.SecretRotationPolicy{
				{Kind: "default", SecretRotationTarget: api.SecretRotationTarget{Default: true}, EveryDays: 180},
				{Kind: "group", SecretRotationTarget: api.SecretRotationTarget{Group: "stripe-live", Key: "STRIPE_KEY"}, EveryDays: 30},
			}})
		case strings.HasSuffix(path, "/reach"):
			_ = json.NewEncoder(w).Encode(api.SecretGroupReachResponse{Group: "stripe-live"})
		case strings.Contains(path, "/values/"):
			key := path[strings.LastIndex(path, "/values/")+len("/values/"):]
			_ = json.NewEncoder(w).Encode(api.SecretGroupValueResponse{Group: "stripe-live", Value: api.SecretGroupValue{Key: key, Version: 2}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &calls
}

func runSecrets(t *testing.T, args ...string) (int, string) {
	t.Helper()
	out := &bytes.Buffer{}
	old := *main.OsStdout
	*main.OsStdout = out
	defer func() { *main.OsStdout = old }()
	code := main.Run(args)
	return code, out.String()
}

func TestSecretRotationCLI(t *testing.T) {
	calls := secretRotationServer(t)
	for _, tc := range []struct {
		args     []string
		wantCall secretGroupCall
		wantOut  string
	}{
		{[]string{"secrets", "rotation", "set", "STRIPE_KEY", "--app", "api", "--every", "12w"},
			secretGroupCall{"PUT", "/v1/apps/api/secrets/STRIPE_KEY/rotation", `{"every_days":84}`}, "app api (default) STRIPE_KEY: rotate every 84 days."},
		// An app key goes through the app route, which resolves an
		// organization app for its members; --org keeps the owner route.
		{[]string{"secrets", "rotation", "clear", "STRIPE_KEY", "--app", "api", "--scope", "staging"},
			secretGroupCall{"DELETE", "/v1/apps/api/secrets/STRIPE_KEY/rotation?scope=staging", ""}, "Cleared the rotation policy for app api (staging) STRIPE_KEY."},
		{[]string{"secrets", "rotation", "set", "STRIPE_KEY", "--app", "api", "--every", "30d", "--org", "acme"},
			secretGroupCall{"PUT", "/v1/orgs/acme/secret-rotation-policies", `{"app":"api","key":"STRIPE_KEY","every_days":30}`}, "app api (default) STRIPE_KEY: rotate every 30 days."},
		{[]string{"secrets", "rotation", "set", "--default", "--every", "180d", "--org", "acme"},
			secretGroupCall{"PUT", "/v1/orgs/acme/secret-rotation-policies", `{"default":true,"every_days":180}`}, "owner default: rotate every 180 days."},
		{[]string{"secrets", "rotation", "clear", "DB_PASSWORD", "--project", "shop", "--env", "production"},
			secretGroupCall{"DELETE", "/v1/secret-rotation-policies?environment=production&key=DB_PASSWORD&project=shop", ""}, "Cleared the rotation policy for shop/production DB_PASSWORD."},
		{[]string{"secrets", "rotation", "list"},
			secretGroupCall{"GET", "/v1/secret-rotation-policies", ""}, "Owner default: every 180 days\n  group stripe-live STRIPE_KEY  every 30 days\n"},
	} {
		*calls = (*calls)[:0]
		code, out := runSecrets(t, tc.args...)
		if code != 0 || len(*calls) != 1 || (*calls)[0] != tc.wantCall || !strings.Contains(out, tc.wantOut) {
			t.Errorf("%v = %d %q, calls %+v; want %+v and %q", tc.args, code, out, *calls, tc.wantCall, tc.wantOut)
		}
	}
	for _, bad := range [][]string{
		{"secrets", "rotation", "set", "X", "--app", "api"},                    // no --every
		{"secrets", "rotation", "set", "X", "--app", "api", "--every", "0d"},   // below one day
		{"secrets", "rotation", "set", "X", "--app", "api", "--every", "11y"},  // over ten years
		{"secrets", "rotation", "set", "X", "--default", "--every", "90d"},     // default takes no key
		{"secrets", "rotation", "set", "--app", "api", "--every", "90d"},       // key needed
		{"secrets", "rotation", "set", "X", "--app", "api", "--every", "soon"}, // not an interval
	} {
		*calls = (*calls)[:0]
		if code, _ := runSecrets(t, bad...); code == 0 || len(*calls) != 0 {
			t.Errorf("%v = %d with calls %+v; want a local refusal", bad, code, *calls)
		}
	}
}

// secret-group set --rotate-every writes the values, then one policy a key.
func TestSecretGroupSetRotateEvery(t *testing.T) {
	calls := secretRotationServer(t)
	code, out := runSecrets(t, "secret-group", "set", "stripe-live", "STRIPE_KEY=sk", "WEBHOOK_SECRET=wh", "--rotate-every", "30d")
	if code != 0 {
		t.Fatalf("set = %d %q", code, out)
	}
	var puts []string
	for _, c := range *calls {
		if c.method == http.MethodPut {
			puts = append(puts, c.path+" "+c.body)
		}
	}
	want := []string{
		`/v1/secret-groups/stripe-live/values/STRIPE_KEY {"value":"sk"}`,
		`/v1/secret-groups/stripe-live/values/WEBHOOK_SECRET {"value":"wh"}`,
		`/v1/secret-rotation-policies {"group":"stripe-live","key":"STRIPE_KEY","every_days":30}`,
		`/v1/secret-rotation-policies {"group":"stripe-live","key":"WEBHOOK_SECRET","every_days":30}`,
	}
	if strings.Join(puts, "\n") != strings.Join(want, "\n") {
		t.Fatalf("PUTs:\n%s\nwant:\n%s", strings.Join(puts, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(out, "STRIPE_KEY: rotate every 30 days") {
		t.Fatalf("out = %q", out)
	}
}

// --undo restores an earlier value and sets no policy, so --rotate-every is
// refused before anything is written instead of being dropped silently.
func TestSecretGroupUndoRefusesRotateEvery(t *testing.T) {
	calls := secretRotationServer(t)
	code, _ := runSecrets(t, "secret-group", "rotate", "stripe-live", "--undo", "STRIPE_KEY", "--rotate-every", "30d")
	if code == 0 || len(*calls) != 0 {
		t.Fatalf("undo with --rotate-every = exit %d, calls %v; want refused with no request", code, *calls)
	}
}

// A policy that fails after secret-group set stored the values still lets the
// receipt (and --restart) run first: the command reports the failure, but
// linked apps are never left on the old value because of it.
func TestSecretGroupPolicyFailureStillFinishesTheWrite(t *testing.T) {
	calls := secretRotationServerWith(t, true)
	code, out := runSecrets(t, "secret-group", "rotate", "stripe-live", "STRIPE_KEY=new", "--restart", "--rotate-every", "30d")
	if code == 0 {
		t.Fatalf("rotate with a refused policy = exit 0, out %q; want the failure reported", out)
	}
	reach, policy := -1, -1
	for i, c := range *calls {
		switch {
		case strings.HasSuffix(c.path, "/reach") && reach < 0:
			reach = i
		case strings.HasSuffix(c.path, "/secret-rotation-policies") && policy < 0:
			policy = i
		}
	}
	if reach < 0 || policy < 0 || reach > policy {
		t.Fatalf("calls %+v: want the receipt's reach read before the policy write", *calls)
	}
	if !strings.Contains(out, "Set STRIPE_KEY") || !strings.Contains(out, "in stripe-live") {
		t.Fatalf("out = %q; want the stored value reported", out)
	}
}
