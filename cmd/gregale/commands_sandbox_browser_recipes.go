package main

// `gregale sandbox browser recipes` (ADR-20261226090000): save a succeeded
// browser run under a name, and repeat it with run --recipe.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxBrowserRecipesUsage    = "usage: gregale sandbox browser recipes <save|list|get|rm> [args]"
	sandboxBrowserRecipeSaveUsage = "usage: gregale sandbox browser recipes create <name> <sandbox-id> <run-id> [--input K=V]... [--replace]"
)

func cmdSandboxBrowserRecipes(args []string) int {
	if len(args) > 0 {
		switch sub, rest := args[0], args[1:]; {
		case sub == "save":
			return cmdSandboxBrowserRecipeSave(rest)
		case sub == subList && len(rest) == 0:
			return cmdSandboxBrowserRecipeList()
		case sub == subGet && len(rest) == 1:
			return cmdSandboxBrowserRecipeGet(rest[0])
		case sub == subRm && len(rest) == 1:
			return sandboxBrowserDelete("recipe", rest[0], (*api.Client).DeleteSandboxBrowserRecipe)
		}
	}
	PrintUsage(os.Stderr, sandboxBrowserRecipesUsage, "sandbox-browser")
	return 1
}

func cmdSandboxBrowserRecipeSave(args []string) int {
	flags, positional := splitArgsForFlags(args, "replace")
	fs := newFlagSet("sandbox browser recipes create", flag.ContinueOnError)
	var inputs multiFlag
	fs.Var(&inputs, "input", "a value that changes from run to run, as the saved run used it: K=V (repeatable)")
	replace := fs.Bool("replace", false, "save over a recipe with this name")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 3 {
		PrintUsage(os.Stderr, sandboxBrowserRecipeSaveUsage, "sandbox-browser")
		return 1
	}
	req := api.SandboxBrowserRecipeRequest{Name: positional[0], SandboxID: positional[1], RunID: positional[2], Replace: *replace}
	var err error
	if req.Inputs, err = sandboxBrowserRunInputs(inputs); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if problem := api.ValidateSandboxBrowserRecipeRequest(req); problem != "" {
		printCommandValidation(os.Stderr, "%s\n", problem)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	recipe, err := client.SaveSandboxBrowserRecipe(context.Background(), req)
	if err != nil {
		return printErr("Could not save the recipe", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(recipe))
	}
	printSandboxBrowserRecipe(recipe)
	_, _ = fmt.Fprintf(os.Stderr, "Repeat it with: gregale sandbox browser run --recipe %s%s\n", recipe.Name, recipeInputFlags(recipe.Inputs))
	return 0
}

func recipeInputFlags(inputs []string) string {
	var b strings.Builder
	for _, name := range inputs {
		b.WriteString(" --input " + name + "=VALUE")
	}
	return b.String()
}

func cmdSandboxBrowserRecipeList() int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListSandboxBrowserRecipes(context.Background())
	if err != nil {
		return printErr("Could not list recipes", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Recipes))
	}
	if len(out.Recipes) == 0 {
		printEmptyResult("browser recipes", "", "gregale sandbox browser recipes create <name> <sandbox-id> <run-id>")
	}
	for _, r := range out.Recipes {
		printSandboxBrowserRecipe(r)
	}
	return 0
}

func cmdSandboxBrowserRecipeGet(name string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	recipe, err := client.GetSandboxBrowserRecipe(context.Background(), name)
	if err != nil {
		return printErr("Could not read the recipe", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(recipe))
	}
	printSandboxBrowserRecipe(recipe)
	_, _ = fmt.Fprintf(osStdout, "page: %s\ngoal: %s\nmodel: %s\n", oneLine(recipe.StartURL), oneLine(recipe.Goal), recipe.Model)
	if len(recipe.Credentials) > 0 {
		_, _ = fmt.Fprintf(osStdout, "signs in with: %s\n", strings.Join(recipe.Credentials, ", "))
	}
	return 0
}

func printSandboxBrowserRecipe(r api.SandboxBrowserRecipe) {
	inputs := "-"
	if len(r.Inputs) > 0 {
		inputs = strings.Join(r.Inputs, ",")
	}
	_, _ = fmt.Fprintf(osStdout, "%-24s  revision %d  %d steps  inputs %s\n", r.Name, r.Revision, r.StepCount, inputs)
}

// sandboxBrowserDelete deletes a recipe or a schedule by name.
func sandboxBrowserDelete(kind, name string, del func(*api.Client, context.Context, string) error) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := del(client, context.Background(), name); err != nil {
		return printErr("Could not delete the "+kind, err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"name": name, "deleted": true}))
	}
	_, _ = fmt.Fprintf(osStdout, "Deleted %s %s\n", kind, name)
	return 0
}
