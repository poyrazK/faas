package secretsync_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/secretimport"
	"github.com/onebox-faas/faas/pkg/secretsync"
)

func pairs(kv ...string) []secretimport.Pair {
	out := make([]secretimport.Pair, 0, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		out = append(out, secretimport.Pair{Key: kv[i], Value: kv[i+1]})
	}
	return out
}

func fp(key, value string) string { return key + "=" + value }

func owned(kv ...string) map[string]string {
	out := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i]] = fp(kv[i], kv[i+1])
	}
	return out
}

func TestBuildPlan(t *testing.T) {
	cases := []struct {
		name                            string
		source                          []secretimport.Pair
		target                          secretsync.Target
		opts                            secretsync.Options
		create, update, adopt, remove   []string
		skippedExisting, invalid, empty []string
		large, changed                  bool
	}{
		{name: "first run creates", source: pairs("A", "1", "B", "2"),
			create: []string{"A", "B"}, changed: true},
		{name: "unchanged value writes nothing", source: pairs("A", "1"), target: secretsync.Target{Owned: owned("A", "1")}},
		{name: "changed value updates", source: pairs("A", "2", "B", "1"), target: secretsync.Target{Owned: owned("A", "1", "B", "1")},
			update: []string{"A"}, changed: true},
		{name: "key gone from source is removed", source: pairs("A", "1", "B", "1"), target: secretsync.Target{Owned: owned("A", "1", "B", "1", "C", "1")},
			remove: []string{"C"}, changed: true},
		{name: "existing key not owned is skipped", source: pairs("A", "1"), target: secretsync.Target{Other: map[string]bool{"A": true}},
			skippedExisting: []string{"A"}},
		{name: "adopt takes an existing key", source: pairs("A", "1"), target: secretsync.Target{Other: map[string]bool{"A": true}}, opts: secretsync.Options{Adopt: true},
			adopt: []string{"A"}, changed: true},
		{name: "a key not owned is never removed", source: pairs(), target: secretsync.Target{Other: map[string]bool{"X": true}}},
		{name: "invalid key is skipped, not fatal", source: pairs("my-key", "1", "A", "1"),
			create: []string{"A"}, invalid: []string{"my-key"}, changed: true},
		{name: "empty value keeps an owned key", source: pairs("A", ""), target: secretsync.Target{Owned: owned("A", "1", "B", "1")},
			empty: []string{"A"}, remove: []string{"B"}, changed: true},
		{name: "prefix applies before ownership", source: pairs("A", "2"), target: secretsync.Target{Owned: owned("P_A", "1")}, opts: secretsync.Options{Prefix: "P_"},
			update: []string{"P_A"}, changed: true},
		{name: "only leaves other owned keys alone", source: pairs("A", "2"), target: secretsync.Target{Owned: owned("A", "1", "B", "1")}, opts: secretsync.Options{Only: []string{"A"}},
			update: []string{"A"}, changed: true},
		{name: "removing every owned key is guarded", source: pairs(), target: secretsync.Target{Owned: owned("A", "1")},
			remove: []string{"A"}, large: true, changed: true},
		{name: "removing more than half of five is guarded", source: pairs("A", "1", "B", "1"), target: secretsync.Target{Owned: owned("A", "1", "B", "1", "C", "1", "D", "1", "E", "1")},
			remove: []string{"C", "D", "E"}, large: true, changed: true},
		{name: "removing half of four is not guarded", source: pairs("A", "1", "B", "1"), target: secretsync.Target{Owned: owned("A", "1", "B", "1", "C", "1", "D", "1")},
			remove: []string{"C", "D"}, changed: true},
		{name: "confirmed removal is applied", source: pairs(), target: secretsync.Target{Owned: owned("A", "1")}, opts: secretsync.Options{ConfirmRemovals: true},
			remove: []string{"A"}, changed: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Fingerprint = fp
			p := secretsync.BuildPlan(tc.source, tc.target, tc.opts)
			check := func(what string, got, want []string) {
				t.Helper()
				if len(got) == 0 && len(want) == 0 {
					return
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v, want %v", what, got, want)
				}
			}
			check("create", secretimport.Keys(p.Create), tc.create)
			check("update", secretimport.Keys(p.Update), tc.update)
			check("adopt", secretimport.Keys(p.Adopt), tc.adopt)
			check("remove", p.Remove, tc.remove)
			check("skipped existing", p.SkippedExisting, tc.skippedExisting)
			check("invalid", p.SkippedInvalid, tc.invalid)
			check("empty", p.SkippedEmpty, tc.empty)
			if p.LargeRemoval != tc.large || p.Changed() != tc.changed {
				t.Errorf("large=%v changed=%v, want %v %v", p.LargeRemoval, p.Changed(), tc.large, tc.changed)
			}
			if (p.Blocked() != nil) != tc.large {
				t.Errorf("blocked = %v", p.Blocked())
			}
		})
	}
}

func TestBuildPlanRefusesValuesOverTheLimit(t *testing.T) {
	p := secretsync.BuildPlan(pairs("A", "12345", "B", "1"), secretsync.Target{}, secretsync.Options{ValueMaxBytes: 4})
	if !reflect.DeepEqual(p.TooLarge, []string{"A"}) || secretsync.ErrorCode(p.Blocked()) != secretsync.CodeTargetLimit {
		t.Fatalf("too large = %v, blocked = %v", p.TooLarge, p.Blocked())
	}
}

func TestDigestIsOrderFreeKeyedAndValueSensitive(t *testing.T) {
	d := func(key string, in secretsync.DigestInput) string { return secretsync.Digest([]byte(key), in) }
	base := secretsync.DigestInput{Pairs: pairs("A", "1", "B", "2"), Owned: []string{"A", "B"}}
	a := d("k", base)
	if a != d("k", secretsync.DigestInput{Pairs: pairs("B", "2", "A", "1"), Owned: []string{"B", "A"}}) {
		t.Fatal("digest depends on order")
	}
	for name, other := range map[string]string{
		"value":  d("k", secretsync.DigestInput{Pairs: pairs("A", "1", "B", "3"), Owned: base.Owned}),
		"key":    d("other", base),
		"prefix": d("k", secretsync.DigestInput{Pairs: base.Pairs, Owned: base.Owned, Prefix: "APP_"}),
		"only":   d("k", secretsync.DigestInput{Pairs: base.Pairs, Owned: base.Owned, Only: []string{"A"}}),
		"owned":  d("k", secretsync.DigestInput{Pairs: base.Pairs, Owned: []string{"A"}}),
	} {
		if other == a {
			t.Errorf("digest ignores the %s", name)
		}
	}
	// Length prefixes keep a value with NUL bytes apart from two pairs.
	if d("k", secretsync.DigestInput{Pairs: pairs("A", "x\x00B\x00y")}) == d("k", secretsync.DigestInput{Pairs: pairs("A", "x", "B", "y")}) {
		t.Fatal("digest is ambiguous across NUL bytes")
	}
	// Equal keys hash the same whatever their order.
	if d("k", secretsync.DigestInput{Pairs: pairs("A", "1", "A", "2")}) != d("k", secretsync.DigestInput{Pairs: pairs("A", "2", "A", "1")}) {
		t.Fatal("digest of duplicate keys depends on order")
	}
}

func TestBuildPlanRefusesDuplicateSourceKeys(t *testing.T) {
	p := secretsync.BuildPlan(pairs("DB_URL", "a", "DB_URL", "b", "X", "1"), secretsync.Target{Owned: owned("DB_URL", "a")}, secretsync.Options{Fingerprint: fp})
	if !reflect.DeepEqual(p.Duplicates, []string{"DB_URL"}) || len(p.Remove) != 0 || len(p.Update) != 0 {
		t.Fatalf("plan = %+v; want DB_URL duplicated, kept, not written", p)
	}
	if secretsync.ErrorCode(p.Blocked()) != secretsync.CodeSourceInvalid {
		t.Fatalf("blocked = %v", p.Blocked())
	}
}

func TestValidateDopplerToken(t *testing.T) {
	for token, ok := range map[string]bool{"dp.st.prd.abc": true, "": false, "dp.pt.abc": false, "dp.ct.abc": false, "dp.st.a b": false} {
		if err := secretsync.ValidateDopplerToken(token); (err == nil) != ok {
			t.Errorf("%q: err = %v", token, err)
		}
	}
}

func TestDopplerFetch(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   []secretimport.Pair
		code   string
	}{
		{name: "ok", status: 200, body: `{"B":"2","A":"1","DOPPLER_PROJECT":"shop","DOPPLER_CONFIG":"prd"}`, want: pairs("A", "1", "B", "2")},
		{name: "token for another config", status: 200, body: `{"A":"1","DOPPLER_PROJECT":"shop","DOPPLER_CONFIG":"dev"}`, code: secretsync.CodeSourceInvalid},
		{name: "token for another project", status: 200, body: `{"A":"1","DOPPLER_PROJECT":"blog","DOPPLER_CONFIG":"prd"}`, code: secretsync.CodeSourceInvalid},
		{name: "no descriptors", status: 200, body: `{"A":"1"}`, code: secretsync.CodeSourceInvalid},
		{name: "revoked token", status: 401, body: `{"messages":["Invalid token dp.st.x"]}`, code: secretsync.CodeProviderAuthFailed},
		{name: "config gone", status: 404, code: secretsync.CodeProviderNotFound},
		{name: "rate limited", status: 429, code: secretsync.CodeProviderRateLimited},
		{name: "outage", status: 503, code: secretsync.CodeProviderUnavailable},
		{name: "not JSON", status: 200, body: `<html>`, code: secretsync.CodeSourceInvalid},
		{name: "empty config", status: 200, body: `{"DOPPLER_PROJECT":"shop","DOPPLER_CONFIG":"prd"}`, code: secretsync.CodeSourceInvalid},
		{name: "empty object", status: 200, body: `{}`, code: secretsync.CodeSourceInvalid},
		{name: "null", status: 200, body: `null`, code: secretsync.CodeSourceInvalid},
		{name: "only Doppler's own keys", status: 200, body: `{"DOPPLER_CONFIG":"prd","DOPPLER_PROJECT":"shop"}`, code: secretsync.CodeSourceInvalid},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer dp.st.prd.token" || r.URL.Path != "/v3/configs/config/secrets/download" || r.URL.Query().Get("format") != "json" {
					t.Errorf("request = %s %v", r.URL, r.Header)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			d := secretsync.NewDoppler(srv.Client())
			d.BaseURL = srv.URL
			got, err := d.Fetch(context.Background(), "dp.st.prd.token", "doppler:shop/prd")
			if tc.code != "" {
				if secretsync.ErrorCode(err) != tc.code || strings.Contains(err.Error(), "dp.st.") {
					t.Fatalf("err = %v, want code %s and no token", err, tc.code)
				}
				return
			}
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestDopplerFetchFollowsNoRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.invalid/", http.StatusFound)
	}))
	defer srv.Close()
	d := secretsync.NewDoppler(srv.Client())
	d.BaseURL = srv.URL
	_, err := d.Fetch(context.Background(), "dp.st.prd.token", "doppler:shop/prd")
	var fe *secretsync.FetchError
	if !errors.As(err, &fe) || fe.Code != secretsync.CodeProviderUnavailable {
		t.Fatalf("err = %v", err)
	}
}

func TestDopplerFetchRefusesANonServiceTokenWithoutCalling(t *testing.T) {
	d := secretsync.Doppler{BaseURL: "http://127.0.0.1:1"}
	if _, err := d.Fetch(context.Background(), "dp.pt.personal", "doppler:shop/prd"); secretsync.ErrorCode(err) != secretsync.CodeProviderAuthFailed {
		t.Fatalf("err = %v", err)
	}
}
