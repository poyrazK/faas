package main

// `gregale agent update` (dispatched as `web-agents update`;
// ADR-20261223163000 decision 7): brings an agent's files to the starter this
// CLI ships and never loses a change the developer made.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
)

const webAgentUpdateUsage = "usage: gregale agent update [--path DIR] [--dry-run] [--replace-changed], or gregale agent update --app NAME"

// webAgentUpdate says what happens to each file. It is the --json shape.
type webAgentUpdate struct {
	Path    string   `json:"path"`
	DryRun  bool     `json:"dry_run"`
	Updated []string `json:"updated"`
	Added   []string `json:"added"`
	// Kept files are the developer's to change; theirs differs from the
	// starter's and still works with it.
	Kept []string `json:"kept"`
	// Blocked files hold the developer's changes to the agent's own code. The
	// code works only as a set, so one of them stops the update.
	Blocked []string `json:"blocked"`
	// Saved maps a file replaced on request to the copy of the old one.
	Saved map[string]string `json:"saved"`
	// Dependencies the developer's package.json lacks or has at another range.
	Dependencies []string `json:"dependencies"`

	write []templates.StarterFile
}

func cmdWebAgentUpdate(args []string) int {
	fs := newFlagSet("web-agents update", flag.ContinueOnError)
	app := fs.String("app", "", "an agent that Gregale deployed itself")
	dir := fs.String("path", ".", "the agent's directory")
	dryRun := fs.Bool("dry-run", false, "show what would change and change nothing")
	replace := fs.Bool("replace-changed", false, "also replace agent code you changed; your version is kept beside it")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 0 {
		return printErr("Invalid agent update arguments", errors.New(webAgentUpdateUsage))
	}
	if *app != "" {
		if fs.NFlag() != 1 {
			return printErr("Invalid agent update arguments", errors.New("--app is for an agent without files here; leave out the other flags"))
		}
		return updateHostedWebAgent(*app)
	}
	if !webAgentProject(*dir) {
		return printErr("No agent here", fmt.Errorf("%s was not made by gregale agent create; name its directory with --path", *dir))
	}
	update, err := planWebAgentUpdate(*dir, *replace)
	if err != nil {
		return printErr("Could not read the agent's files; nothing was changed", err)
	}
	update.DryRun = *dryRun
	if !*dryRun && len(update.Blocked) == 0 {
		if err := update.apply(); err != nil {
			return printErr("The update stopped partway; run it again to finish", err)
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(update)); code != 0 {
			return code
		}
	} else {
		update.print()
	}
	if len(update.Blocked) > 0 {
		return 1
	}
	return 0
}

// updateHostedWebAgent deploys the newest starter to an agent that was made
// from a website's address, which has no files here.
func updateHostedWebAgent(app string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	agent, err := client.UpdateWebAgent(context.Background(), app)
	if err != nil {
		return printErr("Could not update the agent", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(agent))
	}
	PrintOK(osStdout, "Deploying the newest version of %s (deployment %s)", app, agent.DeploymentID)
	return 0
}

// webAgentFileOwner tells who a starter file belongs to.
type webAgentFileOwner int

const (
	// ownerStarter is the agent's code. Its files need each other's version.
	ownerStarter webAgentFileOwner = iota
	// ownerShared files are updated until the developer changes them.
	ownerShared
	// ownerDeveloper files say what the agent is. They are never touched.
	ownerDeveloper
)

func ownerOfWebAgentFile(path string) webAgentFileOwner {
	switch {
	case path == "agent.json", path == "agent.md", strings.HasPrefix(path, "knowledge/"):
		return ownerDeveloper
	case path == "tools.js", path == "gregale.yaml", path == "Procfile", path == "README.md", path == "public/chat.css",
		path == "package.json", path == "package-lock.json", strings.HasPrefix(path, "test/"):
		return ownerShared
	}
	return ownerStarter
}

func planWebAgentUpdate(dir string, replace bool) (*webAgentUpdate, error) {
	files, err := templates.WebAgentFiles()
	if err != nil {
		return nil, err
	}
	// Empty lists, not null, in --json.
	u := &webAgentUpdate{Path: dir, Updated: []string{}, Added: []string{}, Kept: []string{}, Blocked: []string{}, Saved: map[string]string{}, Dependencies: []string{}}
	mine := map[string][]byte{}
	for _, f := range files {
		content, err := readWebAgentFile(dir, f.Path)
		if err != nil {
			return nil, err
		}
		mine[f.Path] = content
	}
	// npm refuses a lock file that does not match package.json, so the two
	// are updated together or not at all.
	keepPackage := slices.ContainsFunc(files, func(f templates.StarterFile) bool {
		return strings.HasPrefix(f.Path, "package") && mine[f.Path] != nil && !f.Shipped(mine[f.Path])
	})
	for _, f := range files {
		content, owner := mine[f.Path], ownerOfWebAgentFile(f.Path)
		npm := strings.HasPrefix(f.Path, "package")
		switch {
		case owner == ownerDeveloper, content != nil && f.Current(content):
		case npm && keepPackage:
			u.Kept = append(u.Kept, f.Path)
			if f.Path == "package.json" {
				if u.Dependencies, err = missingWebAgentDependencies(content, f.Content); err != nil {
					return nil, fmt.Errorf("%s: %w", filepath.Join(dir, f.Path), err)
				}
			}
		case content == nil && owner == ownerShared && !npm:
			// Deleted on purpose, or never there.
		case content == nil:
			u.Added = append(u.Added, f.Path)
			u.write = append(u.write, f)
		case f.Shipped(content):
			u.Updated = append(u.Updated, f.Path)
			u.write = append(u.write, f)
		case owner == ownerShared:
			u.Kept = append(u.Kept, f.Path)
		case replace:
			if u.Saved[f.Path], err = freeWebAgentCopy(dir, f.Path); err != nil {
				return nil, err
			}
			u.Updated = append(u.Updated, f.Path)
			u.write = append(u.write, f)
		default:
			u.Blocked = append(u.Blocked, f.Path)
		}
	}
	return u, nil
}

// readWebAgentFile returns nil for a file that is not there.
func readWebAgentFile(dir, path string) ([]byte, error) {
	name := filepath.Join(dir, filepath.FromSlash(path))
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", name)
	}
	content, err := os.ReadFile(name)
	if content == nil && err == nil {
		content = []byte{}
	}
	return content, err
}

// missingWebAgentDependencies lists what the starter needs, as npm install
// takes it, that the developer's package.json does not ask for.
func missingWebAgentDependencies(mine, starter []byte) ([]string, error) {
	type manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	var have, need manifest
	if mine != nil {
		if err := json.Unmarshal(mine, &have); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(starter, &need); err != nil {
		return nil, err
	}
	missing := []string{}
	for name, version := range need.Dependencies {
		if have.Dependencies[name] != version {
			missing = append(missing, name+"@"+version)
		}
	}
	slices.Sort(missing)
	return missing, nil
}

// freeWebAgentCopy names a copy that does not exist yet.
func freeWebAgentCopy(dir, path string) (string, error) {
	for i := 1; ; i++ {
		name := path + ".old"
		if i > 1 {
			name = fmt.Sprintf("%s.old%d", path, i)
		}
		_, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
}

// apply keeps every old version first, so stopping anywhere loses nothing.
func (u *webAgentUpdate) apply() error {
	for path, copyPath := range u.Saved {
		content, err := os.ReadFile(filepath.Join(u.Path, filepath.FromSlash(path)))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(u.Path, filepath.FromSlash(copyPath)), content, 0o644); err != nil {
			return err
		}
	}
	for _, f := range u.write {
		target := filepath.Join(u.Path, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, f.Content, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (u *webAgentUpdate) print() {
	out := osStdout
	list := func(title string, paths []string) {
		if len(paths) > 0 {
			_, _ = fmt.Fprintf(out, "%s: %s\n", title, strings.Join(paths, ", "))
		}
	}
	if len(u.Blocked) > 0 {
		PrintWarn(out, "Nothing was changed: you edited files the update has to replace")
		list("Edited", u.Blocked)
		_, _ = fmt.Fprintln(out, "Replace them and keep your versions beside them as .old, then move your changes over:\n  gregale agent update --replace-changed")
		return
	}
	verb := map[bool]string{true: "Would update", false: "Updated"}[u.DryRun]
	switch {
	case len(u.write) > 0:
		PrintOK(out, "%s the agent in %s", verb, u.Path)
	default:
		PrintOK(out, "The agent in %s is up to date", u.Path)
	}
	list(verb, u.Updated)
	list(map[bool]string{true: "Would add", false: "Added"}[u.DryRun], u.Added)
	for _, path := range u.Updated {
		if saved := u.Saved[path]; saved != "" {
			_, _ = fmt.Fprintf(out, "Your version of %s: %s\n", path, saved)
		}
	}
	list("Kept, because you changed them", u.Kept)
	if len(u.Dependencies) > 0 {
		_, _ = fmt.Fprintf(out, "Your package.json needs: npm install %s\n", strings.Join(u.Dependencies, " "))
	}
	if len(u.write) > 0 && !u.DryRun {
		_, _ = fmt.Fprintln(out, "\nTry it, then deploy it from that directory:\n  gregale deploy --rollout immediate")
	}
}
