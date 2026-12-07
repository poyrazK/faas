package secretimport_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/secretimport"
)

func TestParseSource(t *testing.T) {
	tests := []struct {
		ref      string
		wantName string
		wantArgs []string
		wantErr  string
	}{
		{ref: "doppler:", wantName: "doppler", wantArgs: []string{"secrets", "download", "--no-file", "--format", "json"}},
		{ref: "doppler:shop/prd", wantName: "doppler", wantArgs: []string{"secrets", "download", "--no-file", "--format", "json", "--project", "shop", "--config", "prd"}},
		{ref: "doppler:shop", wantErr: "want doppler:<project>/<config>"},
		{ref: "doppler:shop/", wantErr: "want doppler:<project>/<config>"},
		{ref: "doppler:shop/prd/x", wantErr: "want doppler:<project>/<config>"},
		{ref: "doppler:-x/prd", wantErr: "starts with '-'"},
		{ref: "op://Production/stripe", wantName: "op", wantArgs: []string{"item", "get", "stripe", "--vault", "Production", "--format", "json"}},
		{ref: "op://Production/stripe/password", wantErr: "want op://<vault>/<item>"},
		{ref: "op://Production/--vault", wantErr: "starts with '-'"},
		{ref: "aws-sm:arn:aws:secretsmanager:us-east-1:123:secret:prod/api", wantName: "aws", wantArgs: []string{"secretsmanager", "get-secret-value", "--secret-id", "arn:aws:secretsmanager:us-east-1:123:secret:prod/api", "--output", "json"}},
		{ref: "aws-sm:", wantErr: "want aws-sm:"},
		{ref: "vault:secret/shop", wantName: "vault", wantArgs: []string{"kv", "get", "-format=json", "secret/shop"}},
		{ref: "vault:/", wantErr: "want vault:"},
		{ref: "gcp:x", wantErr: "unknown provider"},
		{ref: "shop", wantErr: "want doppler:"},
	}
	for _, tt := range tests {
		t.Run(tt.ref, func(t *testing.T) {
			src, err := secretimport.ParseSource(tt.ref)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			name, args := src.Command()
			if name != tt.wantName || !reflect.DeepEqual(args, tt.wantArgs) {
				t.Fatalf("command = %s %v, want %s %v", name, args, tt.wantName, tt.wantArgs)
			}
		})
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		p       secretimport.Provider
		out     string
		awsKey  string
		want    []secretimport.Pair
		wantErr string
	}{
		{name: "doppler drops its own keys", p: secretimport.Doppler,
			out:  `{"DOPPLER_CONFIG":"prd","DOPPLER_ENVIRONMENT":"prd","DOPPLER_PROJECT":"shop","STRIPE_KEY":"sk_live_1","DATABASE_URL":"postgres://x"}`,
			want: []secretimport.Pair{{Key: "DATABASE_URL", Value: "postgres://x"}, {Key: "STRIPE_KEY", Value: "sk_live_1"}}},
		{name: "doppler not json", p: secretimport.Doppler, out: `nope`, wantErr: "JSON object"},
		{name: "1password fields", p: secretimport.OnePass,
			out:  `{"id":"x","fields":[{"id":"username","label":"username","value":"svc"},{"id":"password","type":"CONCEALED","label":"password","value":"pw"},{"id":"notesPlain","purpose":"NOTES","label":"notesPlain","value":"hi"},{"id":"e","label":"EMPTY"},{"id":"api","label":"API_KEY","value":"k"}]}`,
			want: []secretimport.Pair{{Key: "API_KEY", Value: "k"}, {Key: "password", Value: "pw"}, {Key: "username", Value: "svc"}}},
		{name: "1password duplicate label kept for the plan to judge", p: secretimport.OnePass,
			out:  `{"fields":[{"label":"K","value":"1"},{"label":"K","value":"2"}]}`,
			want: []secretimport.Pair{{Key: "K", Value: "1"}, {Key: "K", Value: "2"}}},
		{name: "aws json object", p: secretimport.AWSSM,
			out:  `{"Name":"prod/api","SecretString":"{\"DB_PASSWORD\":\"pw\",\"PORT\":5432,\"DEBUG\":false}"}`,
			want: []secretimport.Pair{{Key: "DB_PASSWORD", Value: "pw"}, {Key: "DEBUG", Value: "false"}, {Key: "PORT", Value: "5432"}}},
		{name: "aws plain string needs key", p: secretimport.AWSSM, out: `{"SecretString":"hunter2"}`, wantErr: "--key NAME"},
		{name: "aws plain string with key", p: secretimport.AWSSM, out: `{"SecretString":"hunter2"}`, awsKey: "TOKEN",
			want: []secretimport.Pair{{Key: "TOKEN", Value: "hunter2"}}},
		{name: "aws key keeps a JSON-looking string whole", p: secretimport.AWSSM, out: `{"SecretString":"{\"A\":\"1\"}"}`, awsKey: "TOKEN",
			want: []secretimport.Pair{{Key: "TOKEN", Value: `{"A":"1"}`}}},
		{name: "aws brace string needs key", p: secretimport.AWSSM, out: `{"SecretString":"{abc}secret"}`, wantErr: "--key NAME"},
		{name: "aws brace string with key", p: secretimport.AWSSM, out: `{"SecretString":"{abc}secret"}`, awsKey: "TOKEN",
			want: []secretimport.Pair{{Key: "TOKEN", Value: "{abc}secret"}}},
		{name: "aws binary", p: secretimport.AWSSM, out: `{"SecretBinary":"AAE="}`, wantErr: "binary"},
		{name: "aws nested", p: secretimport.AWSSM, out: `{"SecretString":"{\"A\":{\"b\":1}}"}`, wantErr: "key A holds a nested value"},
		{name: "vault kv v2", p: secretimport.HashiVault,
			out:  `{"request_id":"r","data":{"data":{"API_KEY":"k","RETRIES":3},"metadata":{"created_time":"2026-12-01T00:00:00Z","version":4}}}`,
			want: []secretimport.Pair{{Key: "API_KEY", Value: "k"}, {Key: "RETRIES", Value: "3"}}},
		{name: "vault kv v1", p: secretimport.HashiVault,
			out:  `{"data":{"API_KEY":"k","data":"plain"}}`,
			want: []secretimport.Pair{{Key: "API_KEY", Value: "k"}, {Key: "data", Value: "plain"}}},
		{name: "vault kv v1 with its own data and metadata keys", p: secretimport.HashiVault,
			out:  `{"data":{"data":"{}","metadata":"x","TOKEN":"t"}}`,
			want: []secretimport.Pair{{Key: "TOKEN", Value: "t"}, {Key: "data", Value: "{}"}, {Key: "metadata", Value: "x"}}},
		{name: "vault no data", p: secretimport.HashiVault, out: `{}`, wantErr: "no data"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := secretimport.Parse(tt.p, []byte(tt.out), tt.awsKey)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("pairs = %v, want %v", got, tt.want)
			}
		})
	}
}

type fakeRunner struct {
	out     string
	err     error
	gotName string
	gotArgs []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string) ([]byte, error) {
	f.gotName, f.gotArgs = name, args
	return []byte(f.out), f.err
}

func TestFetch(t *testing.T) {
	src, err := secretimport.ParseSource("doppler:shop/prd")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{out: `{"A":"1"}`}
	pairs, err := secretimport.Fetch(context.Background(), r, src, "")
	if err != nil || len(pairs) != 1 || r.gotName != "doppler" {
		t.Fatalf("pairs=%v err=%v name=%s", pairs, err, r.gotName)
	}
	r = &fakeRunner{out: `{"broken"`}
	if _, err := secretimport.Fetch(context.Background(), r, src, ""); err == nil || !strings.Contains(err.Error(), "could not read doppler output") {
		t.Fatalf("err = %v", err)
	}
	r = &fakeRunner{err: secretimport.ErrCLIMissing}
	if _, err := secretimport.Fetch(context.Background(), r, src, ""); !errors.Is(err, secretimport.ErrCLIMissing) {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildPlanDuplicateKeys(t *testing.T) {
	pairs := []secretimport.Pair{{Key: "API_KEY", Value: "k"}, {Key: "password", Value: "1"}, {Key: "password", Value: "2"}}
	plan, err := secretimport.BuildPlan(pairs, nil, secretimport.PlanOptions{})
	if err == nil || !strings.Contains(err.Error(), "two source fields map to password") {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(secretimport.Keys(plan.Create), ",") != "API_KEY,password" {
		t.Fatalf("plan not complete next to the error: %v", secretimport.Keys(plan.Create))
	}
	if _, err := secretimport.BuildPlan(pairs, nil, secretimport.PlanOptions{Only: []string{"API_KEY"}}); err != nil {
		t.Fatalf("--only left the duplicate out, yet: %v", err)
	}
}

func TestBuildPlanValueLimit(t *testing.T) {
	pairs := []secretimport.Pair{{Key: "A", Value: "12345"}, {Key: "B", Value: "1"}, {Key: "C", Value: "123456"}}
	existing := map[string]bool{"C": true}
	plan, err := secretimport.BuildPlan(pairs, existing, secretimport.PlanOptions{ValueMaxBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	// C is skipped as existing, so its size does not matter.
	if strings.Join(plan.TooLarge, ",") != "A" || plan.TooLargeError() == nil {
		t.Fatalf("too large = %v", plan.TooLarge)
	}
	plan, err = secretimport.BuildPlan(pairs, existing, secretimport.PlanOptions{ValueMaxBytes: 4, Overwrite: true})
	if err != nil || strings.Join(plan.TooLarge, ",") != "A,C" {
		t.Fatalf("too large = %v err = %v", plan.TooLarge, err)
	}
	if plan, _ := secretimport.BuildPlan(pairs, existing, secretimport.PlanOptions{}); plan.TooLargeError() != nil {
		t.Fatal("no limit set, yet values were refused")
	}
}

func TestBuildPlan(t *testing.T) {
	pairs := []secretimport.Pair{{Key: "A", Value: "1"}, {Key: "B", Value: "2"}, {Key: "C", Value: ""}, {Key: "bad-key", Value: "x"}}
	existing := map[string]bool{"B": true}
	tests := []struct {
		name    string
		opts    secretimport.PlanOptions
		create  []string
		over    []string
		skipped []string
		invalid []string
		empty   []string
		wantErr string
	}{
		{name: "invalid stops", opts: secretimport.PlanOptions{}, wantErr: "bad-key"},
		{name: "skip invalid, skip existing", opts: secretimport.PlanOptions{SkipInvalid: true},
			create: []string{"A"}, skipped: []string{"B"}, invalid: []string{"bad-key"}, empty: []string{"C"}},
		{name: "overwrite", opts: secretimport.PlanOptions{SkipInvalid: true, Overwrite: true},
			create: []string{"A"}, over: []string{"B"}, skipped: []string{}, invalid: []string{"bad-key"}, empty: []string{"C"}},
		{name: "prefix", opts: secretimport.PlanOptions{Prefix: "X_", SkipInvalid: true},
			create: []string{"X_A", "X_B"}, skipped: []string{}, invalid: []string{"X_bad-key"}, empty: []string{"X_C"}},
		{name: "only", opts: secretimport.PlanOptions{Only: []string{"A"}},
			create: []string{"A"}, skipped: []string{}, invalid: []string{}, empty: []string{}},
		{name: "only missing", opts: secretimport.PlanOptions{Only: []string{"Z"}}, wantErr: "does not have: Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plan, err := secretimport.BuildPlan(pairs, existing, tt.opts)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(field string, got, want []string) {
				if len(got) == 0 && len(want) == 0 {
					return
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s = %v, want %v", field, got, want)
				}
			}
			check("create", secretimport.Keys(plan.Create), tt.create)
			check("overwrite", secretimport.Keys(plan.Overwrite), tt.over)
			check("skipped", plan.SkippedExisting, tt.skipped)
			check("invalid", plan.SkippedInvalid, tt.invalid)
			check("empty", plan.SkippedEmpty, tt.empty)
		})
	}
}

func TestExecRunnerNamesATimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := secretimport.ExecRunner{}.Run(ctx, "sleep", []string{"5"})
	if err == nil || !strings.Contains(err.Error(), "did not finish in time") {
		t.Fatalf("err = %v", err)
	}
}
