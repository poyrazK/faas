package main_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/sitelearn"
)

// stubWebAgentSite answers every read with site, or with an error for nil. It
// records the addresses that were read.
func stubWebAgentSite(t *testing.T, site *sitelearn.Site) *[]string {
	t.Helper()
	var read []string
	old := *main.ReadWebAgentSite
	*main.ReadWebAgentSite = func(_ context.Context, address string, _ sitelearn.Options) (*sitelearn.Site, error) {
		read = append(read, address)
		if site == nil {
			return nil, errors.New("no site in this test")
		}
		return site, nil
	}
	t.Cleanup(func() { *main.ReadWebAgentSite = old })
	return &read
}

func acmeSite() *sitelearn.Site {
	return &sitelearn.Site{URL: "https://www.acme.com", Name: "Acme", Color: "#220055", Pages: []sitelearn.Page{
		{URL: "https://www.acme.com/", Title: "Home", Text: "Garden tools."},
		{URL: "https://www.acme.com/pricing", Title: "Pricing", Text: "Pro costs $20."},
	}}
}

func TestCmdWebAgentCreateLearnsTheSite(t *testing.T) {
	f := &fakeWebAgentAPI{}
	f.serve(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
	stubWebAgentDeploy(t, 0)
	read := stubWebAgentSite(t, acmeSite())
	out := captureAddDatadogStdout(t)

	args := []string{"create", "support", "--site", "http://localhost:3000", "--site", "https://shop.test", "--site", "www.acme.com"}
	if code := main.CmdWebAgents(args); code != 0 {
		t.Fatalf("agent create = %d\n%s", code, out)
	}
	if got := strings.Join(*read, " "); got != "https://www.acme.com" {
		t.Fatalf("read %q; want the first public site only", got)
	}
	if page := readAgentFile(t, "support", "knowledge/site/pricing.md"); !strings.Contains(page, "Pro costs $20.") {
		t.Fatalf("pricing.md = %q", page)
	}
	var config struct{ Name, Color string }
	if err := json.Unmarshal([]byte(readAgentFile(t, "support", "agent.json")), &config); err != nil || config.Name != "Acme" || config.Color != "#220055" {
		t.Fatalf("agent.json: %+v, %v", config, err)
	}
	for _, want := range []string{`agent.js" data-color="#220055" defer`, "It has read 2 pages of https://www.acme.com"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// A rerun must not read the site again over the developer's pages.
	if code := main.CmdWebAgents(args); code != 0 || len(*read) != 1 {
		t.Fatalf("second agent create = %d after %d reads", code, len(*read))
	}
}

func TestCmdWebAgentCreateWithoutTheSite(t *testing.T) {
	for name, extra := range map[string][]string{"it cannot be read": nil, "--no-learn": {"--no-learn"}} {
		t.Run(name, func(t *testing.T) {
			f := &fakeWebAgentAPI{}
			f.serve(t)
			t.Setenv("ANTHROPIC_API_KEY", "sk-ant-test")
			deploys := stubWebAgentDeploy(t, 0)
			read := stubWebAgentSite(t, nil)
			out := captureAddDatadogStdout(t)
			if code := main.CmdWebAgents(append([]string{"create", "support", "--site", "https://www.acme.com"}, extra...)); code != 0 || len(*deploys) != 1 {
				t.Fatalf("agent create = %d with %d deploys\n%s", code, len(*deploys), out)
			}
			if len(*read) != 1-len(extra) {
				t.Errorf("read %v", *read)
			}
			if _, err := os.Stat("support/knowledge/site"); err == nil {
				t.Error("an empty folder was left behind")
			}
		})
	}
}

func TestCmdWebAgentKnowledgeImport(t *testing.T) {
	site := acmeSite()
	read := stubWebAgentSite(t, site)
	dir := agentProject(t, nil)
	*main.JsonOutput = true
	defer func() { *main.JsonOutput = false }()
	run := func(args ...string) (code int, changes sitelearn.Changes) {
		t.Helper()
		out := captureAddDatadogStdout(t)
		code = main.CmdWebAgents(append([]string{"knowledge", "import", "--path", dir}, args...))
		var got struct{ Sites []sitelearn.Changes }
		if code == 0 {
			if err := json.Unmarshal([]byte(out.String()), &got); err != nil || len(got.Sites) != 1 {
				t.Fatalf("output: %v\n%s", err, out)
			}
			return code, got.Sites[0]
		}
		return code, changes
	}
	if code, _ := run(); code == 0 {
		t.Fatal("a first import without a site was accepted")
	}
	if code, got := run("WWW.acme.com/"); code != 0 || strings.Join(got.Added, " ") != "home.md pricing.md" {
		t.Fatalf("import = %d, %+v", code, got)
	}
	site.Pages[1].Text = "Pro costs $25."
	if code, got := run(); code != 0 || strings.Join(got.Updated, " ") != "pricing.md" || got.Unchanged != 1 {
		t.Fatalf("refresh = %d, %+v", code, got)
	}
	if got := strings.Join(*read, " "); got != "https://www.acme.com https://www.acme.com" {
		t.Fatalf("read %q; a refresh reads the same address", got)
	}
	for _, args := range [][]string{{"a.com", "b.com"}, {"a.com", "--max-pages", "0"}, {"a.com", "--max-pages", "1001"}} {
		if code, _ := run(args...); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
	if err := os.Remove(filepath.Join(dir, "search.js")); err != nil {
		t.Fatal(err)
	}
	if code, _ := run(); code == 0 {
		t.Error("an agent that cannot search took pages")
	}
}
