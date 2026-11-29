package sandboxes_test

// adr: 20261129120000 — secrets on create are sealed, never shown and
// bounded; a git source names a GitHub repository for an ephemeral session;
// a session's usage carries an integer cost estimate.

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *fakeStore) SandboxSessionUsage(_ context.Context, _, id string) (agentstore.SandboxUsage, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	u, ok := f.usage[id]
	return u, ok, nil
}

func withSecrets(f *fixture) *[]map[string]string {
	var sealed []map[string]string
	f.h.SealSecrets = func(accountID string, secrets map[string]string) ([]byte, *api.Problem) {
		if accountID != account {
			return nil, api.ErrValidation("sealed for another account")
		}
		sealed = append(sealed, secrets)
		return []byte("sealed"), nil
	}
	return &sealed
}

func TestCreateWithSecrets(t *testing.T) {
	f := newFixture(t)
	sealed := withSecrets(f)
	var raw json.RawMessage
	code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes",
		`{"preset":"codex","secrets":{"OPENAI_API_KEY":"sk-live-1","DB_URL":"postgres://x"}}`, "", &raw)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, raw)
	}
	if strings.Contains(string(raw), "sk-live-1") || strings.Contains(string(raw), "postgres://x") {
		t.Fatalf("a secret value is in the response: %s", raw)
	}
	var sb api.Sandbox
	if err := json.Unmarshal(raw, &sb); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sb.SecretNames, []string{"DB_URL", "OPENAI_API_KEY"}) {
		t.Fatalf("secret_names = %v", sb.SecretNames)
	}
	a := f.store.admitted
	if string(a.SecretsSealed) != "sealed" || len(*sealed) != 1 || (*sealed)[0]["OPENAI_API_KEY"] != "sk-live-1" {
		t.Fatalf("admitted = %q, sealed %v", a.SecretsSealed, *sealed)
	}
}

func TestCreateRefusesBadSecrets(t *testing.T) {
	big := strings.Repeat("x", api.SandboxSecretValueMaxBytes+1)
	many := map[string]string{}
	for i := range api.SandboxSecretsMax + 1 {
		many["K"+strings.Repeat("A", i)] = "v"
	}
	manyJSON, _ := json.Marshal(many)
	total := map[string]string{"A": strings.Repeat("x", 4000), "B": strings.Repeat("x", 4000), "C": strings.Repeat("x", 400)}
	totalJSON, _ := json.Marshal(total)
	for _, tc := range []struct{ name, secrets string }{
		{"lower-case name", `{"api_key":"v"}`},
		{"reserved prefix", `{"GREGALE_TOKEN":"v"}`},
		{"faas prefix", `{"FAAS_X":"v"}`},
		{"value too long", `{"KEY":"` + big + `"}`},
		{"NUL", `{"KEY":"a\u0000b"}`},
		{"too many", string(manyJSON)},
		{"too large together", string(totalJSON)},
	} {
		f := newFixture(t)
		withSecrets(f)
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","secrets":`+tc.secrets+`}`, "", &p); code != http.StatusBadRequest &&
			code != http.StatusUnprocessableEntity || p.Code != api.CodeValidation {
			t.Errorf("%s: create = %d %+v", tc.name, code, p)
		}
	}
	f := newFixture(t)
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","secrets":{"KEY":"v"}}`, "", &p); code/100 != 4 ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("secrets while off = %d %+v", code, p)
	}
}

func TestCreateWithASource(t *testing.T) {
	f := newFixture(t)
	f.h.Source = true
	sb, code := f.create(t, pro(), `{"preset":"codex","source":{"repository":"acme/app","ref":"main"}}`)
	if code != http.StatusCreated || sb.Source == nil || sb.Source.Repository != "acme/app" || sb.Source.Ref != "main" {
		t.Fatalf("create = %d %+v", code, sb.Source)
	}
	sha := strings.Repeat("AB", 20)
	if _, code := f.create(t, pro(), `{"preset":"codex","source":{"repository":"acme/app","ref":"`+sha+`","installation_id":7}}`); code != http.StatusCreated {
		t.Fatalf("create by commit = %d", code)
	}
	if got := f.store.admitted.Source; got == nil || got.Ref != strings.ToLower(sha) || got.InstallationID != 7 {
		t.Fatalf("admitted source = %+v", got)
	}
}

func TestCreateRefusesABadSource(t *testing.T) {
	for _, tc := range []struct{ name, body, code string }{
		{"no owner", `{"preset":"codex","source":{"repository":"app"}}`, api.CodeValidation},
		{"dot owner", `{"preset":"codex","source":{"repository":"../app"}}`, api.CodeValidation},
		{"bad ref", `{"preset":"codex","source":{"repository":"acme/app","ref":"a..b"}}`, api.CodeValidation},
		{"dash ref", `{"preset":"codex","source":{"repository":"acme/app","ref":"-x"}}`, api.CodeValidation},
		{"commit given", `{"preset":"codex","source":{"repository":"acme/app","commit":"abc"}}`, api.CodeValidation},
		{"with snapshot", `{"preset":"codex","snapshot_id":"33333333-3333-3333-3333-333333333333","source":{"repository":"acme/app"}}`, api.CodeValidation},
	} {
		f := newFixture(t)
		f.h.Source = true
		var p api.Problem
		if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", tc.body, "", &p); code/100 != 4 || p.Code != tc.code {
			t.Errorf("%s: create = %d %+v, want %s", tc.name, code, p, tc.code)
		}
	}
	f := newFixture(t)
	var p api.Problem
	if code := f.call(t, f.h.Create, pro(), http.MethodPost, "/v1/sandboxes", `{"preset":"codex","source":{"repository":"acme/app"}}`, "", &p); code/100 != 4 ||
		p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("source while off = %d %+v", code, p)
	}
}

func TestSessionUsage(t *testing.T) {
	f := newFixture(t)
	sb, code := f.create(t, pro(), `{"preset":"codex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	var u api.SandboxUsage
	if code := f.call(t, f.h.Usage, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/usage", "", sb.ID, &u); code != http.StatusOK ||
		u.BillableMBMS != 0 || u.Estimate.Basis != "estimate" || u.Estimate.Currency != "usd" {
		t.Fatalf("usage before any record = %d %+v", code, u)
	}
	// Two GB-hours and a half: 2048 MB for 1.25 h.
	billable := int64(2048) * 4_500_000
	f.store.usage = map[string]agentstore.SandboxUsage{sb.ID: {Usage: agentstore.Usage{MeasuredMillis: 4_500_000, BillableMBMillis: billable,
		PeakPrivateMB: 900}, FrozenMillis: 60_000, Final: true}}
	if code := f.call(t, f.h.Usage, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID+"/usage", "", sb.ID, &u); code != http.StatusOK {
		t.Fatalf("usage = %d", code)
	}
	want := int64(api.SandboxEstimatedMillicentsPerGBHour) * 5 / 2
	if u.MeasuredMS != 4_500_000 || u.FrozenMS != 60_000 || u.PeakPrivateMB != 900 || !u.Final || u.Estimate.ComputeMillicents != want {
		t.Fatalf("usage = %+v, want estimate %d", u, want)
	}
	var got api.Sandbox
	if code := f.call(t, f.h.Get, pro(), http.MethodGet, "/v1/sandboxes/"+sb.ID, "", sb.ID, &got); code != http.StatusOK || got.Usage == nil ||
		got.Usage.Estimate.ComputeMillicents != want {
		t.Fatalf("get = %d %+v", code, got.Usage)
	}
}

func TestUsageEstimateRoundsDown(t *testing.T) {
	for _, tc := range []struct{ mbMS, want int64 }{
		{0, 0},
		{1, 0},
		{1024 * 3_600_000, int64(api.SandboxEstimatedMillicentsPerGBHour)},
		{512 * 3_600_000, int64(api.SandboxEstimatedMillicentsPerGBHour) / 2},
		{-5, 0},
	} {
		if got := api.SandboxUsageEstimateFor(tc.mbMS).ComputeMillicents; got != tc.want {
			t.Errorf("estimate(%d) = %d, want %d", tc.mbMS, got, tc.want)
		}
	}
}
