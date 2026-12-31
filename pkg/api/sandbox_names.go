package api

// adr: 20261224200000 §1 — sandbox names and get-or-create.

import (
	"fmt"
	"net/http"
)

// CodeSandboxNameTaken: an open sandbox of the account has the name.
const CodeSandboxNameTaken = "sandbox_name_taken"

// ValidSandboxName reports whether name can name a sandbox: 1-63 lowercase
// letters, digits and inner hyphens.
func ValidSandboxName(name string) bool { return ValidSandboxTemplateName(name) }

// SandboxNumberedName names session i (from 0) of the count one request
// starts under name: name itself for one session, else name-1, name-2 and
// so on. No name gives none.
func SandboxNumberedName(name string, i, count int) string {
	if name == "" || count == 1 {
		return name
	}
	return fmt.Sprintf("%s-%d", name, i+1)
}

// ValidateSandboxNames checks the name of a request that starts count
// sessions; the numbered names must be valid names too.
func ValidateSandboxNames(name string, count int) *Problem {
	switch {
	case name == "":
		return nil
	case !ValidSandboxName(name):
		return ErrValidation("name must be 1-63 lowercase letters, digits and inner hyphens")
	case count > 1 && !ValidSandboxName(SandboxNumberedName(name, count-1, count)):
		return ErrValidation(fmt.Sprintf("name is too long to number %d sessions: %s must be at most 63 characters", count,
			SandboxNumberedName(name, count-1, count)))
	}
	return nil
}

// ErrSandboxNameInUse is a fork, a batch or a start from a checkpoint under
// a name an open sandbox holds; none of its sessions started.
func ErrSandboxNameInUse(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxNameTaken, "Sandbox name taken",
		fmt.Sprintf("the account has an open sandbox named %q, so no session was started; close it, or pick another name", name))
}

// ErrSandboxNameTaken is a create under a name an open sandbox holds.
func ErrSandboxNameTaken(name string) *Problem {
	return NewProblem(http.StatusConflict, CodeSandboxNameTaken, "Sandbox name taken",
		fmt.Sprintf("the account has an open sandbox named %q; send get_or_create: true to use it, close it, or pick another name", name))
}
