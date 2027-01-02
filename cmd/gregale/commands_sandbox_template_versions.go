package main

// Template versions (ADR-20270102090000 §1): `gregale sandbox template
// version list` shows a template's builds, and `tag set` and `tag delete`
// choose the builds that NAME:TAG, and the plain name, start.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// checkSandboxTemplateTags checks publish's --tag values. A queued build has
// no result to tag yet.
func checkSandboxTemplateTags(tags []string, wait bool) error {
	if len(tags) > 0 && !wait {
		return fmt.Errorf("--tag needs the finished build: drop --no-wait, or tag it later with `gregale sandbox template tag set`")
	}
	for _, tag := range tags {
		if !api.ValidSandboxTemplateTag(tag) {
			return fmt.Errorf("%q: use 1-128 letters, digits, dots, underscores and hyphens", tag)
		}
	}
	return nil
}

// keepSandboxTemplateDefault pins what the plain name starts before a build
// that only tags name goes live.
func keepSandboxTemplateDefault(ctx context.Context, client *Client, name string, tags []string) error {
	if len(tags) == 0 || hasSandboxTemplateTag(tags, api.SandboxTemplateDefaultTag) {
		return nil
	}
	t, err := client.GetSandboxTemplate(ctx, name)
	var refused *api.APIError
	if errors.As(err, &refused) && refused.Problem.Code == api.CodeSandboxTemplateNotFound {
		return nil
	}
	if err != nil || !t.Ready || sandboxTemplateTagged(t, api.SandboxTemplateDefaultTag) {
		return err
	}
	_, err = client.SetSandboxTemplateTag(ctx, name, api.SandboxTemplateDefaultTag, "")
	return err
}

// refuseUnwaitedSandboxTemplateDefault refuses a build nobody waits for while
// the tag default pins the plain name: only the wait moves it to the new build.
func refuseUnwaitedSandboxTemplateDefault(ctx context.Context, client *Client, name string) error {
	t, err := client.GetSandboxTemplate(ctx, name)
	var refused *api.APIError
	if errors.As(err, &refused) && refused.Problem.Code == api.CodeSandboxTemplateNotFound {
		return nil
	}
	if err != nil || !sandboxTemplateTagged(t, api.SandboxTemplateDefaultTag) {
		return err
	}
	return fmt.Errorf("the tag default keeps %s on an older build, and --no-wait would leave it there: drop --no-wait, or run `gregale sandbox template tag delete %s default` first", name, name)
}

// unfinishedSandboxTemplateTags says how to do what publish does with a
// build once it is live.
func unfinishedSandboxTemplateTags(name, buildID string, tags []string) string {
	if len(tags) == 0 {
		return fmt.Sprintf(". If %s has the tag default, run `gregale sandbox template tag delete %s default` once the build is live, or %s keeps starting the older build", name, name, name)
	}
	return fmt.Sprintf(". Once the build is live, tag it with `gregale sandbox template tag set %s:%s %s`", name, buildID, tags[0])
}

// tagSandboxTemplateBuild tags the build that just went live. Without tags
// the plain name starts it, so a default tag goes.
func tagSandboxTemplateBuild(ctx context.Context, client *Client, t api.SandboxTemplate, tags []string) (api.SandboxTemplate, error) {
	if len(tags) == 0 && !sandboxTemplateTagged(t, api.SandboxTemplateDefaultTag) {
		return t, nil
	}
	for _, tag := range tags {
		if _, err := client.SetSandboxTemplateTag(ctx, t.Name, tag, t.Build.ID); err != nil {
			return t, err
		}
	}
	if len(tags) == 0 {
		if err := client.DeleteSandboxTemplateTag(ctx, t.Name, api.SandboxTemplateDefaultTag); err != nil {
			return t, err
		}
	}
	return client.GetSandboxTemplate(ctx, t.Name)
}

func hasSandboxTemplateTag(tags []string, tag string) bool {
	for _, g := range tags {
		if g == tag {
			return true
		}
	}
	return false
}

func sandboxTemplateTagged(t api.SandboxTemplate, tag string) bool {
	for _, g := range t.Tags {
		if g.Tag == tag {
			return true
		}
	}
	return false
}

func cmdSandboxTemplateVersions(args []string) int {
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale sandbox template version list <name>", "sandbox-templates")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.SandboxTemplateBuilds(context.Background(), args[0])
	if err != nil {
		return printErr("Could not list the template's builds", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Items))
	}
	if len(out.Items) == 0 {
		printEmptyResult("builds", "", "gregale sandbox template publish ./my-template --name "+args[0])
		return 0
	}
	for _, b := range out.Items {
		state := b.Status
		if b.Status == "live" || b.Status == "superseded" {
			state = "deleted"
			if b.Available {
				state = "ready"
			}
		}
		_, _ = fmt.Fprintf(osStdout, "%s  %-10s %s  %s\n", b.ID, state, b.CreatedAt.UTC().Format(time.RFC3339), strings.Join(b.Tags, ", "))
	}
	return 0
}

func cmdSandboxTemplateTag(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, "usage: gregale sandbox template tag set <name>[:<tag or build id>] <tag>", "sandbox-templates")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	name, version := api.SplitSandboxTemplateRef(args[0])
	if version == "" {
		version = api.SandboxTemplateDefaultTag
	}
	buildID := version
	if !api.IsSandboxTemplateBuildID(version) {
		if buildID, err = sandboxTemplateTagBuild(ctx, client, name, version); err != nil {
			return printErr("Could not read the template", err)
		}
	}
	g, err := client.SetSandboxTemplateTag(ctx, name, args[1], buildID)
	if err != nil {
		return printErr("Could not tag the build", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(g))
	}
	PrintOK(osStdout, "%s:%s starts build %s", name, g.Tag, g.BuildID)
	return 0
}

// sandboxTemplateTagBuild is the build a tag names; "" for a default tag that
// is not set, which the API reads as the newest build.
func sandboxTemplateTagBuild(ctx context.Context, client *Client, name, tag string) (string, error) {
	t, err := client.GetSandboxTemplate(ctx, name)
	if err != nil {
		return "", err
	}
	for _, g := range t.Tags {
		if g.Tag == tag {
			return g.BuildID, nil
		}
	}
	if tag == api.SandboxTemplateDefaultTag {
		return "", nil
	}
	return "", api.ErrSandboxTemplateVersionNotFound(name, tag)
}

func cmdSandboxTemplateUntag(args []string) int {
	if len(args) != 2 {
		PrintUsage(os.Stderr, "usage: gregale sandbox template tag delete <name> <tag>", "sandbox-templates")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteSandboxTemplateTag(context.Background(), args[0], args[1]); err != nil {
		return printErr("Could not remove the tag", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Removed tag %s from sandbox template %s", args[1], args[0])
	}
	return 0
}
