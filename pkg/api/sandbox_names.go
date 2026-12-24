package api

// adr: 20261224200000 §1 — sandbox names and get-or-create.

import (
	"fmt"
	"net/http"
	"net/url"
)

// CodeSandboxNameTaken: an open sandbox of the account has the name.
const CodeSandboxNameTaken = "sandbox_name_taken"

// ValidSandboxName reports whether name can name a sandbox: 1-63 lowercase
// letters, digits and inner hyphens.
func ValidSandboxName(name string) bool { return ValidSandboxTemplateName(name) }

// ErrSandboxNameTaken is a create under a name an open sandbox holds.
func ErrSandboxNameTaken(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxNameTaken, "Sandbox name taken",
		fmt.Sprintf("the account has an open sandbox named %q; send get_or_create: true to use it, close it, or pick another name", name))
}

// sandboxNamePath is the lookup of an open sandbox by name.
func sandboxNamePath(name string) string { return "/v1/sandboxes?name=" + url.QueryEscape(name) }
