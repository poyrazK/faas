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
	if s := string(runtime); strings.Contains(s, "- --writes") || strings.Contains(s, "'--writes'") {
		t.Error("runtime.yml: the runtime recipient check passes --writes, which refuses a post-quantum key in auto mode")
	}
	for _, d := range []string{"alerting", "build", "delivery", "edge", "outbound", "source", "storage"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "seal_domains", "tasks", d+".yml"))
		if err != nil {
			t.Fatal(err)
		}
		want := "(['--writes', faas_seal_domain_" + d + "_writes] if faas_seal_domain_verify_takes_writes else [])"
		if strings.Count(string(raw), want) != 1 || strings.Count(string(raw), "--writes") != 1 {
			t.Errorf("%s.yml: the recipient check must pass --writes only to a gregalectl that takes it: want %q once", d, want)
		}
	}
}

// The role finds --writes in the installed gregalectl's help, because it runs
// before the release activates: rc.422 failed on production when rc.421's
// gregalectl refused the option. This CLI's help must match the role's search.
func TestSealDomainRoleFindsWritesInHelp(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "deploy", "ansible", "roles", "seal_domains", "tasks", "main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`is search\('([^']+)'\)`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("main.yml: no search for --writes in the installed gregalectl's help")
	}
	search := regexp.MustCompile(string(m[1]))
	const flagLine = "  -writes string\n"
	if !search.MatchString("Usage of seal-domain verify:\n" + flagLine) {
		t.Errorf("search %s misses the flag package's line %q", m[1], flagLine)
	}
	if search.MatchString("  -recipient-only\n    \tchecks what writers seal to\n") {
		t.Errorf("search %s matches help without the option", m[1])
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
