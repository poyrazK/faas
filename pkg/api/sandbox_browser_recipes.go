package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Browser recipes (ADR-20261226090000): a succeeded browser run saved under
// a name, to repeat without the model.

// SandboxBrowserRecipeRequest is POST /v1/browser-recipes (§1).
type SandboxBrowserRecipeRequest struct {
	Name string `json:"name"`
	// SandboxID and RunID name the succeeded run to save.
	SandboxID string `json:"sandbox_id"`
	RunID     string `json:"run_id"`
	// Inputs names the values that change from run to run, each with the
	// value the saved run used.
	Inputs map[string]string `json:"inputs,omitempty"`
	// Replace saves over a recipe with this name.
	Replace bool `json:"replace,omitempty"`
}

// SandboxBrowserRecipe is a saved recipe. {{name}} marks an input in its
// goal, start URL and steps.
type SandboxBrowserRecipe struct {
	Name          string          `json:"name"`
	Revision      int             `json:"revision"`
	Goal          string          `json:"goal"`
	StartURL      string          `json:"start_url,omitempty"`
	IntegrationID string          `json:"integration_id"`
	Model         string          `json:"model"`
	Schema        json.RawMessage `json:"schema,omitempty"`
	Confirm       string          `json:"confirm"`
	Inputs        []string        `json:"inputs"`
	StepCount     int             `json:"step_count"`
	// Credentials are the typed credentials the steps sign in with: a run
	// needs ones of these names.
	Credentials []string `json:"credentials,omitempty"`
	// Steps are left out of a list.
	Steps       json.RawMessage `json:"steps,omitempty"`
	SourceRunID string          `json:"source_run_id"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// SandboxBrowserRecipeList is GET /v1/browser-recipes, by name.
type SandboxBrowserRecipeList struct {
	Recipes []SandboxBrowserRecipe `json:"recipes"`
}

// SandboxBrowserRunRecipe is how a run's repeat of a recipe went (§4).
type SandboxBrowserRunRecipe struct {
	Name     string `json:"name"`
	Revision int    `json:"revision"`
	Steps    int    `json:"steps"`
	// State is replaying, completed (every step ran), model_took_over or
	// interrupted.
	State string `json:"state"`
	// StoppedAtStep, from 1, and Reason say where and why the model took over.
	StoppedAtStep int    `json:"stopped_at_step,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// SandboxBrowserRunRecipe states.
const (
	SandboxBrowserRecipeReplaying = "replaying"
	SandboxBrowserRecipeCompleted = "completed"
	SandboxBrowserRecipeTakenOver = "model_took_over"
	// SandboxBrowserRecipeInterrupted is a run that ended in the middle: it
	// failed or was cancelled.
	SandboxBrowserRecipeInterrupted = "interrupted"
)

// SandboxBrowserRecipeSkippedAnswer is the answer of a run that asked for
// none: nothing read the page after the last step.
const SandboxBrowserRecipeSkippedAnswer = "Every step of the recipe ran. The result was not checked, because the run set skip_answer."

const (
	CodeBrowserRecipeUnavailable = "browser_recipe_unavailable"
	CodeBrowserRecipeNotFound    = "browser_recipe_not_found"
	CodeBrowserRecipeExists      = "browser_recipe_exists"
	CodeBrowserRecipeRun         = "browser_recipe_run_unsupported"
)

var (
	sandboxBrowserRecipeName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	sandboxBrowserRecipeInput = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// ValidSandboxBrowserRecipeName reports whether name may name a recipe.
func ValidSandboxBrowserRecipeName(name string) bool {
	return sandboxBrowserRecipeName.MatchString(name)
}

// ValidateSandboxBrowserRecipeInputs says why inputs are not a recipe's, or "".
func ValidateSandboxBrowserRecipeInputs(inputs map[string]string) string {
	if len(inputs) > SandboxBrowserRecipeInputsMax {
		return "inputs takes at most " + strconv.Itoa(SandboxBrowserRecipeInputsMax) + " values"
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		v := inputs[name]
		switch {
		case !sandboxBrowserRecipeInput.MatchString(name):
			return "an input's name must be 1-40 lowercase letters, digits or _, starting with a letter"
		case strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > SandboxBrowserRecipeInputMaxChars || !utf8.ValidString(v):
			return "input " + name + " must be 1 to " + strconv.Itoa(SandboxBrowserRecipeInputMaxChars) + " characters of UTF-8"
		case strings.ContainsFunc(v, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }):
			return "input " + name + " must not hold control characters"
		}
	}
	return ""
}

// ValidateSandboxBrowserRecipeRequest says why r does not save a recipe, or "".
func ValidateSandboxBrowserRecipeRequest(r SandboxBrowserRecipeRequest) string {
	switch {
	case !ValidSandboxBrowserRecipeName(r.Name):
		return "name must be 1-63 lowercase letters, digits, - or _, starting with a letter or digit"
	case r.SandboxID == "" || r.RunID == "":
		return "sandbox_id and run_id must name the succeeded browser run to save"
	}
	seen := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(r.Inputs)) {
		if first, ok := seen[r.Inputs[name]]; ok {
			return "inputs " + first + " and " + name + " have the same value, so the recipe cannot tell them apart"
		}
		seen[r.Inputs[name]] = name
	}
	return ValidateSandboxBrowserRecipeInputs(r.Inputs)
}

// ErrBrowserRecipeUnavailable refuses recipes while they are switched off on
// this installation (§6).
func ErrBrowserRecipeUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeBrowserRecipeUnavailable, "Browser recipes are not available",
		"browser recipes are not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}

// ErrBrowserRecipeNotFound is a name the account has no recipe for.
func ErrBrowserRecipeNotFound(name string) *Problem {
	return NewProblem(http.StatusNotFound, CodeBrowserRecipeNotFound, "Recipe not found",
		"no browser recipe named "+strconv.Quote(name)+"; GET /v1/browser-recipes lists them").WithDocs(SandboxBrowserDocsURL)
}

// ErrBrowserRecipeExists refuses to save over a recipe unasked.
func ErrBrowserRecipeExists(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeBrowserRecipeExists, "Recipe name taken",
		"a browser recipe named "+name+" exists; send replace: true to save over it, or use another name").WithDocs(SandboxBrowserDocsURL)
}

// ErrBrowserRecipeRun refuses to save a run that no recipe can repeat.
func ErrBrowserRecipeRun(why string) *Problem {
	return NewProblem(http.StatusUnprocessableEntity, CodeBrowserRecipeRun, "Run cannot be saved as a recipe", why).
		WithDocs(SandboxBrowserDocsURL)
}
