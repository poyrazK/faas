package api

// Sandbox template versions (ADR-20270102090000 §1): every build of a
// template is a version. A session or job names one as template
// "name:tag" or "name:<build id>"; a plain "name" is the newest finished
// build, or the build the tag default names when there is one.

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const (
	// SandboxTemplateDefaultTag is the version a plain template name starts.
	// Unset, that is the newest finished build.
	SandboxTemplateDefaultTag = "default"
	// CodeSandboxTemplateVersionNotFound: the template has no such tag or build.
	CodeSandboxTemplateVersionNotFound = "sandbox_template_version_not_found"
)

var (
	sandboxTemplateTag     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	sandboxTemplateBuildID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
)

// SandboxTemplateTag is a tag and the build it names.
type SandboxTemplateTag struct {
	Tag       string    `json:"tag"`
	BuildID   string    `json:"build_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SandboxTemplateTagRequest is PUT /v1/sandbox-templates/{name}/tags/{tag}:
// the build the tag names from now on, the newest finished one when empty.
type SandboxTemplateTagRequest struct {
	BuildID string `json:"build_id,omitempty"`
}

// SandboxTemplateVersion is one build of a template.
type SandboxTemplateVersion struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// Available says sessions can start from the build. The newest builds and
	// every tagged one are kept; older ones are deleted.
	Available bool     `json:"available"`
	Tags      []string `json:"tags"`
	StartCmd  string   `json:"start_cmd,omitempty"`
	ReadyCmd  string   `json:"ready_cmd,omitempty"`
}

// SandboxTemplateVersionList is GET /v1/sandbox-templates/{name}/builds,
// newest first.
type SandboxTemplateVersionList struct {
	Items []SandboxTemplateVersion `json:"items"`
}

// SplitSandboxTemplateRef splits a template reference into its name and its
// version: a tag, a build id, or "" for a plain name.
func SplitSandboxTemplateRef(ref string) (name, version string) {
	name, version, _ = strings.Cut(ref, ":")
	return name, version
}

// ValidSandboxTemplateRef reports a template name, alone or with a version.
func ValidSandboxTemplateRef(ref string) bool {
	name, version, versioned := strings.Cut(ref, ":")
	return ValidSandboxTemplateName(name) && (!versioned || ValidSandboxTemplateTag(version) || IsSandboxTemplateBuildID(version))
}

// ValidSandboxTemplateTag reports a tag: 1-128 letters, digits, ".", "_" and
// "-", not starting with "." or "-". A build's id is no tag.
func ValidSandboxTemplateTag(tag string) bool {
	return sandboxTemplateTag.MatchString(tag) && !IsSandboxTemplateBuildID(strings.ToLower(tag))
}

// IsSandboxTemplateBuildID reports whether version is a build's id.
func IsSandboxTemplateBuildID(version string) bool {
	return sandboxTemplateBuildID.MatchString(version)
}

// ErrSandboxTemplateVersionNotFound is a tag or build the template does not
// have.
func ErrSandboxTemplateVersionNotFound(name, version string) *Problem {
	return NewProblem(http.StatusNotFound, CodeSandboxTemplateVersionNotFound, "Sandbox template version not found",
		fmt.Sprintf("sandbox template %q has no tag or build %q; list them with GET /v1/sandbox-templates/%s/builds", name, version, name))
}

// ErrSandboxTemplateBuildTagged is hiding a build that a tag names.
func ErrSandboxTemplateBuildTagged(id string) *Problem {
	return NewProblem(http.StatusConflict, CodeConflict, "A tag names this sandbox template build",
		fmt.Sprintf("sessions start from build %s by its tag, so it cannot be hidden.", id)).
		WithHint("Move or delete the template's tags that name the build first.").
		WithFix("Run: gregale sandbox template tag delete <name> <tag>")
}
