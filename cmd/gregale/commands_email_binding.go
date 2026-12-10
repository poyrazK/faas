package main

// Keyless email bindings (ADR-20261209094951 §6): `gregale email binding`.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const emailBindingUsage = "usage: gregale email binding <list|create|delete> [--app APP] [--environment ENV]"

func cmdEmailBinding(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, emailBindingUsage, emailDocSlug)
		return 1
	}
	switch cliTreeStandardVerb(args[0]) {
	case subList:
		return cmdEmailBindingList(args[1:])
	case subCreate:
		return cmdEmailBindingCreate(args[1:])
	case "delete":
		return cmdEmailBindingDelete(args[1:])
	default:
		PrintUsage(os.Stderr, emailBindingUsage, emailDocSlug)
		return 1
	}
}

// emailBindingFlags are the --app and --environment flags of the binding
// commands; --app defaults to the linked app.
func emailBindingFlags(fs *flag.FlagSet) (app, environment *string) {
	app = fs.String("app", "", "app that sends the email")
	environment = fs.String("environment", "production", "environment whose deployments may send")
	return app, environment
}

func cmdEmailBindingList(args []string) int {
	fs := newFlagSet("email binding list", flag.ContinueOnError)
	app := fs.String("app", "", "app whose bindings to list")
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, "usage: gregale email binding list [--app APP]", emailDocSlug)
		return 1
	}
	fillLinkedApp(app)
	if fs.NArg() != 0 || *app == "" {
		PrintUsage(os.Stderr, "usage: gregale email binding list [--app APP]", emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	list, err := client.ListEmailBindings(context.Background(), *app)
	if err != nil {
		return printErr("Could not list email bindings", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(list))
	}
	if len(list.Bindings) == 0 {
		_, _ = fmt.Fprintf(osStdout, "%s has no email bindings.\n", *app)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s  %s\n", "ENVIRONMENT", "SINCE")
	for _, b := range list.Bindings {
		_, _ = fmt.Fprintf(osStdout, "%-24s  %s\n", b.Environment, b.CreatedAt.UTC().Format(time.DateTime))
	}
	return 0
}

// emailBindingResult is the --json shape of `email binding create`.
type emailBindingResult struct {
	api.EmailBinding
	Env map[string]string `json:"env,omitempty"`
}

func cmdEmailBindingCreate(args []string) int {
	const usage = "usage: gregale email binding create [--app APP] [--env ENV] [--no-env]"
	fs := newFlagSet("email binding create", flag.ContinueOnError)
	app, environment := emailBindingFlags(fs)
	noEnv := fs.Bool("no-env", false, "don't set GREGALE_EMAIL_URL on the app")
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	fillLinkedApp(app)
	if fs.NArg() != 0 || *app == "" {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	binding, err := client.BindEmail(ctx, *app, *environment)
	if err != nil {
		return printErr("Could not bind email", err)
	}
	result := emailBindingResult{EmailBinding: binding}
	if !*noEnv {
		result.Env = map[string]string{api.CustomerEmailURLEnv: strings.TrimRight(client.BaseURL(), "/") + "/v1/email"}
		if err := client.SetSecretWithScope(ctx, *app, api.CustomerEmailURLEnv, result.Env[api.CustomerEmailURLEnv], emailBindingSecretScope(binding.Environment)); err != nil {
			return printErr("Bound email, but could not set "+api.CustomerEmailURLEnv, err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintf(osStdout, "%s can send email from its %s deployments with its workload identity; no API key is stored.\n", binding.App, binding.Environment)
	if result.Env != nil {
		_, _ = fmt.Fprintf(osStdout, "Set %s=%s; it applies from the next deployment or restart.\n", api.CustomerEmailURLEnv, result.Env[api.CustomerEmailURLEnv])
	}
	return 0
}

// emailBindingSecretScope is the variable scope of a binding environment:
// the default scope for production.
func emailBindingSecretScope(environment string) string {
	if environment == "production" {
		return ""
	}
	return environment
}

func cmdEmailBindingDelete(args []string) int {
	const usage = "usage: gregale email binding delete [--app APP] [--env ENV]"
	fs := newFlagSet("email binding delete", flag.ContinueOnError)
	app, environment := emailBindingFlags(fs)
	if err := fs.Parse(args); err != nil {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	fillLinkedApp(app)
	if fs.NArg() != 0 || *app == "" {
		PrintUsage(os.Stderr, usage, emailDocSlug)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.UnbindEmail(context.Background(), *app, *environment); err != nil {
		return printErr("Could not remove the email binding", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]string{"app": *app, "environment": *environment, "status": "deleted"}))
	}
	_, _ = fmt.Fprintf(osStdout, "%s can no longer send email from its %s deployments with its workload identity. %s stays set; unset it with `gregale env unset`.\n", *app, *environment, api.CustomerEmailURLEnv)
	return 0
}
