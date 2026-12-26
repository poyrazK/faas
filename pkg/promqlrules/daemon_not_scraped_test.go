package promqlrules_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// jobsWithoutFaasUnit are the prom_targets jobs that no faas-<daemon>.service
// serves, so FaasDaemonNotScraped does not list them.
var jobsWithoutFaasUnit = []string{"alertmanager", "node", "prometheus", "promtail", "s3-replication"}

// unitForJob names the units that are not faas-<job>.service.
var unitForJob = map[string]string{"gatewayd": "gatewayd-public", "mcp-bridged": "mcp-bridge"}

// TestDaemonNotScrapedCoversEveryTarget keeps FaasDaemonNotScraped's unit
// list equal to the daemons Prometheus is configured to scrape locally: a
// daemon left out could lose its scrape job without an alert.
func TestDaemonNotScrapedCoversEveryTarget(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRootDir, "deploy/ansible/roles/prometheus/defaults/main.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var defaults struct {
		Targets []struct {
			Job string `yaml:"job"`
		} `yaml:"prom_targets"`
	}
	if err := yaml.Unmarshal(raw, &defaults); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, target := range defaults.Targets {
		if slices.Contains(jobsWithoutFaasUnit, target.Job) {
			continue
		}
		unit := target.Job
		if u, ok := unitForJob[target.Job]; ok {
			unit = u
		}
		want = append(want, unit)
	}
	var got []string
	for _, rule := range loadShippedRules(t) {
		if rule.Alert != "FaasDaemonNotScraped" {
			continue
		}
		m := regexp.MustCompile(`name=~"faas-\(([^)]+)\)`).FindStringSubmatch(rule.Expr)
		if m == nil {
			t.Fatalf("no unit list in %q", rule.Expr)
		}
		got = strings.Split(m[1], "|")
	}
	slices.Sort(want)
	slices.Sort(got)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("FaasDaemonNotScraped lists %v, want the prom_targets daemons %v", got, want)
	}
}
