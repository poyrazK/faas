package main

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCredentialRe(t *testing.T) {
	for _, tc := range []struct {
		line string
		want string
	}{
		{"LoadCredential=faas_fleet_age_identity:/etc/faas/secrets/fleet.age", "/etc/faas/secrets/fleet.age"},
		{"LoadCredential=prev:/etc/faas/secrets/fleet.age.previous\n", "/etc/faas/secrets/fleet.age.previous"},
		{`          LoadCredential=x:/etc/faas/secrets/domains/outbound.age "`, "/etc/faas/secrets/domains/outbound.age"},
		{"LoadCredential=faas_fleet_age_recipient:/etc/faas/secrets/fleet.age.pub", ""},
		{"LoadCredential=faas_host_hmac_key:/etc/faas/secrets/host.hmac.key", ""},
		{"# LoadCredential=a:/srv/other.age", ""},
	} {
		m := credentialRe.FindStringSubmatch(tc.line)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestOwnIdentity(t *testing.T) {
	for _, tc := range []struct {
		daemon, path string
		want         bool
	}{
		{"outboundd", "/etc/faas/secrets/domains/outbound.age", true},
		{"outboundd", "/etc/faas/secrets/domains/outbound.age.previous", true},
		{"apid", "/etc/faas/secrets/domains/outbound.age", false},
		{"maild", "/etc/faas/secrets/internal-mail/mail.age", true},
		{"outboundd", "/etc/faas/secrets/fleet.age", false},
	} {
		if got := ownIdentity(tc.daemon, tc.path); got != tc.want {
			t.Errorf("ownIdentity(%s, %s) = %v, want %v", tc.daemon, tc.path, got, tc.want)
		}
	}
	if d := sealDomainReaderTemplate("deploy/ansible/roles/seal_domains/templates/60-faas-seal-domain-outbound-reader.conf.j2"); d != "outbound" {
		t.Errorf("reader template domain = %q", d)
	}
	if d := sealDomainReaderTemplate("deploy/ansible/roles/seal_domains/templates/60-faas-seal-domain-outbound-writer.conf.j2"); d != "" {
		t.Errorf("a writer template counted as a reader: %q", d)
	}
	for rel, want := range map[string]string{
		"deploy/ansible/roles/seal_domains/templates/30-faas-seal-domain-schedd-contract.conf.j2": "faas-schedd",
		"deploy/ansible/roles/seal_domains/templates/30-faas-seal-domain-edge-contract.conf.j2":   "",
		"deploy/ansible/roles/seal_domains/templates/60-faas-seal-domain-outbound-reader.conf.j2": "",
		"deploy/ansible/roles/other/templates/30-faas-seal-domain-schedd-contract.conf.j2":        "",
	} {
		if got := sealDomainContractTemplate(rel); got != want {
			t.Errorf("sealDomainContractTemplate(%s) = %q, want %q", rel, got, want)
		}
	}
	for rel, want := range map[string]string{
		"deploy/ansible/roles/secretd_service/templates/50-faas-secretd.conf.j2":                     "faas-secretd",
		"deploy/ansible/roles/gatewayd_internal_service/templates/50-faas-gatewayd-internal.conf.j2": "faas-gatewayd-internal",
		"deploy/ansible/roles/secretd_service/templates/50-faas-vmmd.conf.j2":                        "",
		"deploy/ansible/roles/other/templates/50-faas-secretd.conf.j2":                               "",
	} {
		if got := serviceRoleDropIn(rel); got != want {
			t.Errorf("serviceRoleDropIn(%s) = %q, want %q", rel, got, want)
		}
	}
}

func TestCountLoaderCalls(t *testing.T) {
	src := `package x
// secretbox.LoadHostKey in a comment does not count.
func f() {
	_, _ = secretbox.LoadHostKey("a")
	load := secretbox.LoadFleetAndHostKeys
	_, _ = age.ParseX25519Identity("k")
	_, _ = agekey.ParseIdentity("k")
	_, _ = sealdomain.LoadReaderIdentities("a")
	_ = load
}`
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	if n := countLoaderCalls(f); n != 4 {
		t.Fatalf("countLoaderCalls = %d, want 4 (call, function value, age parse, agekey parse)", n)
	}
}

func TestScanPlainColumns(t *testing.T) {
	schema := filepath.Join(t.TempDir(), "schema.sql")
	body := `CREATE TABLE public.app_secrets (
    ciphertext bytea NOT NULL,
    kid text
);
CREATE TABLE public.github_webhook_secrets (
    secret_value bytea NOT NULL,
    secret_sealed bytea
);
CREATE TABLE public.object_download_batch_receipts (
    fingerprint bytea NOT NULL,
    request_id bytea NOT NULL,
    sealed_parts bytea[]
);
CREATE TABLE public.object_download_batch_releases (
    request_id bytea NOT NULL
);
CREATE TABLE public.new_feature_tokens (
    token_sealed bytea NOT NULL
);
CREATE TABLE public.new_feature_tokens_202612 (
    token_sealed bytea NOT NULL
);
ALTER TABLE ONLY public.new_feature_tokens ATTACH PARTITION public.new_feature_tokens_202612 FOR VALUES FROM ('2026-12-01') TO ('2027-01-01');
`
	if err := os.WriteFile(schema, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := scanPlainColumns(schema)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "new_feature_tokens.token_sealed" {
		t.Fatalf("unowned columns = %v; want only the unregistered one", got)
	}
}

func TestCompare(t *testing.T) {
	baseline := map[string]bool{"loader cmd/a/main.go 2": true, "credential unit:faas-x /etc/faas/secrets/fleet.age": true}
	found := map[string]bool{"loader cmd/a/main.go 1": true, "plain t.c": true}
	problems := compare(found, baseline)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		"new: loader cmd/a/main.go 1 — fewer loaders than the baseline; lower it",
		"new: plain t.c",
		"stale baseline entry (remove it, or run -write): credential unit:faas-x /etc/faas/secrets/fleet.age",
		"stale baseline entry (remove it, or run -write): loader cmd/a/main.go 2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if len(compare(baseline, baseline)) != 0 {
		t.Error("an exact baseline reported problems")
	}
}

func TestRunFileDataKeyExceptionIsNarrow(t *testing.T) {
	src := `package runfilestore
func fileIdentity() { _, _ = age.ParseX25519Identity("delegated-object-key"); _, _ = secretbox.LoadHostKey("must-count") }
func other() { _, _ = age.ParseX25519Identity("must-also-count") }
`
	pq := `package runfilestore
func fileIdentity() { _, _ = agekey.ParseIdentity("delegated-object-key") }
`
	f, err := parser.ParseFile(token.NewFileSet(), "keys.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := countLoaderCalls(f) - countRunFileDataKeyParses(f); got != 2 {
		t.Fatalf("exception hid credential loaders: %d", got)
	}
	g, err := parser.ParseFile(token.NewFileSet(), "keys.go", pq, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := countLoaderCalls(g) - countRunFileDataKeyParses(g); got != 0 {
		t.Fatalf("agekey parse in fileIdentity counted: %d", got)
	}
}
