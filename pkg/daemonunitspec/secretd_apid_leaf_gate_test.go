package daemonunitspec

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The rc.399 control-plane converge (2026-12-08) installed apid's
// 53-faas-registry-check.conf, whose LoadCredential= named a leaf that the
// host's previous-release gregalectl could not issue yet; systemd refused to
// start apid (243/CREDENTIALS) for ~10 minutes. Every apid drop-in the
// secretd_service role installs that hands apid a key as a credential must
// wait until that key exists, and its removal must run when it does not.

var loadCredentialPath = regexp.MustCompile(`(?m)^LoadCredential=[^:]+:/etc/faas/tls/([^/]+)/[^/\s]+$`)

func TestSecretdApidDropinsWaitForTheirLeaf(t *testing.T) {
	role := filepath.Join("..", "..", "deploy", "ansible", "roles", "secretd_service")
	tasks, err := os.ReadFile(filepath.Join(role, "tasks", "main.yml"))
	if err != nil {
		t.Fatalf("read tasks: %v", err)
	}
	body := string(tasks)
	statLoop := regexp.MustCompile(`(?s)look for apid's secretd client leaves.*?loop: \[([^\]]*)\]`).FindStringSubmatch(body)
	if statLoop == nil {
		t.Fatal("secretd_service no longer looks for apid's client leaves before installing their drop-ins")
	}
	checked := map[string]bool{}
	for _, dir := range strings.Split(statLoop[1], ",") {
		checked[strings.TrimSpace(dir)] = true
	}
	blocks := strings.Split(body, "\n- name: ")
	installs := 0
	for _, block := range blocks {
		dest := regexp.MustCompile(`dest: /etc/systemd/system/faas-apid\.service\.d/(\S+)`).FindStringSubmatch(block)
		src := regexp.MustCompile(`src: (\S+\.j2)`).FindStringSubmatch(block)
		if dest == nil || src == nil {
			continue
		}
		tmpl, err := os.ReadFile(filepath.Join(role, "templates", src[1]))
		if err != nil {
			t.Fatalf("read %s: %v", src[1], err)
		}
		m := loadCredentialPath.FindStringSubmatch(string(tmpl))
		if m == nil {
			continue
		}
		installs++
		dir := m[1]
		if !checked[dir] {
			t.Errorf("%s loads a credential from /etc/faas/tls/%s, which the leaf check does not look for", dest[1], dir)
		}
		if !strings.Contains(block, "faas_secretd_apid_leaf['"+dir+"']") {
			t.Errorf("%s is installed without waiting for /etc/faas/tls/%s/apid.key", dest[1], dir)
		}
		removal := false
		for _, other := range blocks {
			if strings.Contains(other, "path: /etc/systemd/system/faas-apid.service.d/"+dest[1]) &&
				strings.Contains(other, "state: absent") &&
				strings.Contains(other, "not faas_secretd_apid_leaf['"+dir+"']") {
				removal = true
			}
		}
		if !removal {
			t.Errorf("%s is not removed while /etc/faas/tls/%s/apid.key is missing", dest[1], dir)
		}
	}
	if installs < 3 {
		t.Fatalf("found %d apid drop-ins with a leaf credential, want at least 3 (51, 52, 53)", installs)
	}
}
