package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestNormalizeConsumerCredentialField(t *testing.T) {
	no := false
	cases := []struct {
		name    string
		field   string
		req     api.PutConsumerCredentialFieldRequest
		wantErr string
		check   func(api.ConsumerCredentialField) bool
	}{
		{name: "defaults", field: "github_token", req: api.PutConsumerCredentialFieldRequest{Label: " GitHub token "},
			check: func(f api.ConsumerCredentialField) bool {
				return f.Required && f.Delivery == "header" && f.Label == "GitHub token"
			}},
		{name: "optional fetch", field: "key", req: api.PutConsumerCredentialFieldRequest{Label: "Key", Required: &no, Delivery: "fetch"},
			check: func(f api.ConsumerCredentialField) bool { return !f.Required && f.Delivery == "fetch" }},
		{name: "upper case name", field: "Key", req: api.PutConsumerCredentialFieldRequest{Label: "Key"}, wantErr: "name"},
		{name: "leading digit", field: "1key", req: api.PutConsumerCredentialFieldRequest{Label: "Key"}, wantErr: "name"},
		{name: "long name", field: "k" + strings.Repeat("x", 32), req: api.PutConsumerCredentialFieldRequest{Label: "Key"}, wantErr: "name"},
		{name: "no label", field: "key", req: api.PutConsumerCredentialFieldRequest{}, wantErr: "label"},
		{name: "bad delivery", field: "key", req: api.PutConsumerCredentialFieldRequest{Label: "Key", Delivery: "env"}, wantErr: "delivery"},
		{name: "http help", field: "key", req: api.PutConsumerCredentialFieldRequest{Label: "Key", HelpURL: "http://x.example"}, wantErr: "help URL"},
		{name: "bad pattern", field: "key", req: api.PutConsumerCredentialFieldRequest{Label: "Key", Pattern: "("}, wantErr: "pattern"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := api.NormalizeConsumerCredentialField(tc.field, tc.req)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one about %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || !tc.check(got) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}

func TestValidateConsumerCredentialValue(t *testing.T) {
	f := api.ConsumerCredentialField{Name: "github_token", Label: "GitHub token", Pattern: `^gh[ps]_[A-Za-z0-9]+$`}
	cases := []struct {
		value string
		ok    bool
	}{
		{"ghp_abc123", true},
		{"sk-abc", false},
		{"", false},
		{" ghp_abc", false},
		{"ghp_a\nb", false},
		{"ghp_" + strings.Repeat("a", api.ConsumerCredentialValueMaxBytes), false},
	}
	for _, tc := range cases {
		err := api.ValidateConsumerCredentialValue(f, tc.value)
		if (err == nil) != tc.ok {
			t.Fatalf("value %q: err = %v, want ok=%v", tc.value, err, tc.ok)
		}
		if err != nil && strings.Contains(err.Error(), tc.value) && tc.value != "" {
			t.Fatalf("error quotes the value: %v", err)
		}
	}
}

func TestConsumerCredentialHeaders(t *testing.T) {
	if got := api.ConsumerCredentialHeaderName("github_token"); got != "Gregale-Credential-github-token" {
		t.Fatalf("header = %q", got)
	}
	for name, want := range map[string]bool{
		"gregale-consumer-id": true, "GREGALE-CREDENTIAL-X": true, "Gregale-Credential-Ticket": true,
		"Gregale-Mcp-Gateway-Authorized": false, "Authorization": false,
	} {
		if got := api.ReservedConsumerHeader(name); got != want {
			t.Fatalf("ReservedConsumerHeader(%q) = %v", name, got)
		}
	}
}
