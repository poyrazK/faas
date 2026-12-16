package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sealdomain"
)

// A post-quantum domain recipient is refused for writers that also seal to
// the classical fleet recipient (ADR-20261203090749 §2): the deploy checks
// it before apid restarts with it, since init and rotate cannot see the
// writers' write mode.
func TestCheckRecipientWriteMode(t *testing.T) {
	classic, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	hybrid, err := agekey.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	mode := func(m sealdomain.WriteMode) *sealdomain.WriteMode { return &m }
	for _, tc := range []struct {
		name    string
		r       *agekey.Recipient
		mode    *sealdomain.WriteMode
		wantErr bool
	}{
		{"hybrid auto", hybrid.Recipient(), mode(sealdomain.WriteAuto), true},
		{"hybrid dual", hybrid.Recipient(), mode(sealdomain.WriteDual), true},
		{"hybrid domain", hybrid.Recipient(), mode(sealdomain.WriteDomain), false},
		{"hybrid fleet", hybrid.Recipient(), mode(sealdomain.WriteFleet), false},
		{"hybrid, mode not given", hybrid.Recipient(), nil, false},
		{"classic auto", classic.Recipient(), mode(sealdomain.WriteAuto), false},
		{"classic dual", classic.Recipient(), mode(sealdomain.WriteDual), false},
	} {
		err := checkRecipientWriteMode(sealdomain.Outbound, tc.r, tc.mode)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, want error %v", tc.name, err, tc.wantErr)
		}
	}
}

// Every role task that checks a recipient writers mix with the fleet
// recipient passes their write mode, so a post-quantum recipient cannot
// reach them in auto or dual. Runtime writers seal to one recipient in every
// mode, so its check passes none: --writes "" would refuse a post-quantum
// runtime key that apid seals to the fleet key alone.
func TestSealDomainRoleRecipientChecksPassWriteMode(t *testing.T) {
	runtime, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "seal_domains", "tasks", "runtime.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(runtime), "- --writes") {
		t.Error("runtime.yml: the runtime recipient check passes --writes, which refuses a post-quantum key in auto mode")
	}
	for _, d := range []string{"alerting", "build", "delivery", "edge", "outbound", "source", "storage"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "seal_domains", "tasks", d+".yml"))
		if err != nil {
			t.Fatal(err)
		}
		want := regexp.MustCompile(`- --recipient-only\n\s+- --writes\n\s+- "\{\{ faas_seal_domain_` + d + `_writes \}\}"\n`)
		if !want.Match(raw) {
			t.Errorf("%s.yml: the recipient check does not pass --writes {{ faas_seal_domain_%s_writes }}", d, d)
		}
	}
}

func TestSealDomainFlagRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func([]string) error
		args []string
		want string
	}{
		{"writes without recipient-only", runSealDomainVerify, []string{"--domain", "outbound", "--writes", "domain"}, "--writes applies to --recipient-only"},
		{"unknown write mode", runSealDomainVerify, []string{"--domain", "outbound", "--recipient-only", "--writes", "both"}, "write mode"},
		{"metrics file without previous", runSealDomainMigrate, []string{"--domain", "outbound", "--check", "--metrics-file", filepath.Join(t.TempDir(), "x.prom")}, "--metrics-file applies to --check --previous only"},
		{"previous without check", runSealDomainMigrate, []string{"--domain", "outbound", "--previous"}, "apply to --check only"},
	} {
		err := tc.run(tc.args)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to mention %q", tc.name, err, tc.want)
		}
	}
}

func TestRemoveTextfileMetric(t *testing.T) {
	path := filepath.Join(t.TempDir(), "classical.prom")
	if err := removeTextfileMetric(path); err != nil {
		t.Fatalf("missing file: %v", err)
	}
	if err := writeSealDomainClassicalMetric(path, sealdomain.Outbound, 3); err != nil {
		t.Fatal(err)
	}
	if err := removeTextfileMetric(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("textfile still there: %v", err)
	}
}

// A census with --previous that fails before it counts removes the classical
// metric's file: an older count, 0 included, would keep a dashboard saying
// the move to a post-quantum key is done after the census stopped running.
func TestSealDomainCheckFailureRemovesClassicalMetric(t *testing.T) {
	path := filepath.Join(t.TempDir(), "classical.prom")
	if err := writeSealDomainClassicalMetric(path, sealdomain.Outbound, 0); err != nil {
		t.Fatal(err)
	}
	err := runSealDomainCheck(sealDomainCheckOptions{
		dsn:         "postgres://%zz",
		domain:      sealdomain.Outbound,
		dir:         t.TempDir(),
		previous:    true,
		metricsFile: path,
	})
	if err == nil {
		t.Fatal("check with an unparseable DSN passed")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("classical metric left behind after a failed census: %v", statErr)
	}
}
