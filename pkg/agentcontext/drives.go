package agentcontext

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// Agent contexts (ADR-20261027090019): checking a declaration and computing
// a version's digest. Both are pure so apid, agentd and tests agree.

var (
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	shaPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	branchPattern   = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
	deliveryPattern = regexp.MustCompile(`^(pr|branch):[A-Za-z0-9._/*-]{1,100}$`)
)

// dynamicKinds are declared by the ADR but not accepted yet.
var dynamicKinds = map[string]bool{"files": true, "gregale_app": true, "database": true, "s3": true, "connection": true, "mcp": true}

func sourceProblem(i int, format string, args ...any) *Problem {
	return problem("agent_context_invalid_source", "", "sources[%d]: "+format, append([]any{i}, args...)...)
}

// SuiteContextPrefix starts the names of the contexts suite evaluations
// make for their arms (ADR-20261218233807 amendment 8). Customers cannot
// use it, so a suite never takes over or deletes a context they made.
const SuiteContextPrefix = "suite-"

// CheckCustomerContextName refuses a name reserved for suite contexts.
func CheckCustomerContextName(name string) error {
	if strings.HasPrefix(strings.TrimSpace(name), SuiteContextPrefix) {
		return problem("agent_context_invalid_name", "", "context names starting with %q are reserved for suite evaluations", SuiteContextPrefix)
	}
	return nil
}

// NormalizeContext checks a declaration against ADR-20261027090019 §1 and
// the plan's source limit, and returns it with defaults filled in. It reports
// a *Problem for anything a caller must fix.
func NormalizeContext(req api.CreateAgentContextRequest, sourcesMax int) (api.CreateAgentContextRequest, error) {
	req.Name = strings.TrimSpace(req.Name)
	if !ValidName(req.Name) {
		return req, problem("agent_context_invalid_name", "", "context name %q must be a DNS label", req.Name)
	}
	if len(req.Description) > api.AgentContextDescriptionMaxBytes || !utf8.ValidString(req.Description) {
		return req, problem("agent_context_invalid", "", "description must be UTF-8 of at most %d bytes", api.AgentContextDescriptionMaxBytes)
	}
	switch req.Refresh {
	case "":
		req.Refresh = api.AgentContextRefreshPush
	case api.AgentContextRefreshPush, api.AgentContextRefreshManual:
	default:
		return req, problem("agent_context_invalid", "", "refresh must be push or manual")
	}
	sources, err := normalizeSources(req.Sources, sourcesMax)
	if err != nil {
		return req, err
	}
	req.Sources = sources
	perms, err := normalizePermissions(req.Permissions)
	if err != nil {
		return req, err
	}
	req.Permissions = perms
	return req, nil
}

func normalizeSources(in []api.AgentContextSource, max int) ([]api.AgentContextSource, error) {
	if len(in) == 0 {
		return nil, problem("agent_context_invalid_source", "", "a context needs at least one source")
	}
	if len(in) > max {
		return nil, problem("agent_context_too_many_sources", "", "a context may declare at most %d sources on this plan, got %d", max, len(in))
	}
	out := make([]api.AgentContextSource, len(in))
	names := map[string]string{}
	var gits []string
	for i, s := range in {
		s.Name, s.Kind = strings.TrimSpace(s.Name), strings.TrimSpace(s.Kind)
		if !ValidName(s.Name) {
			return nil, sourceProblem(i, "name %q must be a DNS label", s.Name)
		}
		if _, dup := names[s.Name]; dup {
			return nil, sourceProblem(i, "name %q is declared twice", s.Name)
		}
		names[s.Name] = s.Kind
		var err error
		switch {
		case s.Kind == api.AgentContextSourceGit:
			s, err = normalizeGit(i, s)
			gits = append(gits, s.Name)
		case s.Kind == api.AgentContextSourceDeps:
			s, err = normalizeDeps(i, s)
		case s.Kind == api.AgentContextSourcePackage:
			s, err = normalizePackage(i, s)
		case dynamicKinds[s.Kind]:
			return nil, problem("agent_context_source_unsupported", "", "sources[%d]: kind %s is not available yet; contexts accept git, deps and package sources", i, s.Kind)
		default:
			return nil, sourceProblem(i, "kind must be git, deps or package")
		}
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	for i, s := range out {
		if s.Kind != api.AgentContextSourceDeps {
			continue
		}
		if s.In == "" {
			if len(gits) != 1 {
				return nil, sourceProblem(i, "in must name the git source the command runs over")
			}
			out[i].In = gits[0]
		} else if names[s.In] != api.AgentContextSourceGit {
			return nil, sourceProblem(i, "in %q is not a git source of this context", s.In)
		}
	}
	return out, nil
}

func normalizeGit(i int, s api.AgentContextSource) (api.AgentContextSource, error) {
	s.Repository, s.Ref = strings.TrimSpace(s.Repository), strings.TrimSpace(s.Ref)
	if !repoPattern.MatchString(s.Repository) {
		return s, sourceProblem(i, "repository must be a GitHub repository as owner/name")
	}
	if s.Ref == "" {
		return s, sourceProblem(i, "ref must be a branch or a full commit SHA")
	}
	if !shaPattern.MatchString(s.Ref) && (!branchPattern.MatchString(s.Ref) || strings.Contains(s.Ref, "..") ||
		strings.HasPrefix(s.Ref, "/") || strings.HasSuffix(s.Ref, "/")) {
		return s, sourceProblem(i, "ref %q must be a branch name or a full 40-character commit SHA", s.Ref)
	}
	if s.InstallationID < 0 {
		return s, sourceProblem(i, "installation_id must be a GitHub installation ID, or omitted")
	}
	if s.Path != "" {
		p, ok := cleanRelative(s.Path)
		if !ok {
			return s, sourceProblem(i, "path %q must be a relative path inside the repository", s.Path)
		}
		s.Path = p
	}
	if s.Command != "" || s.In != "" || len(s.Lockfiles) > 0 || s.Package != "" {
		return s, sourceProblem(i, "a git source takes repository, ref, path and installation_id only")
	}
	return s, nil
}

func normalizeDeps(i int, s api.AgentContextSource) (api.AgentContextSource, error) {
	s.Command, s.In = strings.TrimSpace(s.Command), strings.TrimSpace(s.In)
	if s.Command == "" || len(s.Command) > api.AgentContextCommandMaxBytes || !utf8.ValidString(s.Command) || strings.ContainsRune(s.Command, 0) {
		return s, sourceProblem(i, "command must be a shell command of at most %d bytes", api.AgentContextCommandMaxBytes)
	}
	if len(s.Lockfiles) == 0 || len(s.Lockfiles) > api.AgentContextLockfilesMax {
		return s, sourceProblem(i, "lockfiles must name 1 to %d files that key the dependency image", api.AgentContextLockfilesMax)
	}
	locks := make([]string, 0, len(s.Lockfiles))
	seen := map[string]bool{}
	for _, l := range s.Lockfiles {
		p, ok := cleanRelative(l)
		if !ok {
			return s, sourceProblem(i, "lockfile %q must be a relative path inside the repository", l)
		}
		if !seen[p] {
			seen[p] = true
			locks = append(locks, p)
		}
	}
	sort.Strings(locks)
	s.Lockfiles = locks
	if s.Repository != "" || s.Ref != "" || s.Path != "" || s.InstallationID != 0 || s.Package != "" {
		return s, sourceProblem(i, "a deps source takes command, in and lockfiles only")
	}
	return s, nil
}

func normalizePackage(i int, s api.AgentContextSource) (api.AgentContextSource, error) {
	ref, err := ParseRef(s.Package)
	if err != nil {
		return s, sourceProblem(i, "package must be name@N or name@live")
	}
	s.Package = ref.String()
	if s.Repository != "" || s.Ref != "" || s.Path != "" || s.InstallationID != 0 || s.Command != "" || s.In != "" || len(s.Lockfiles) > 0 {
		return s, sourceProblem(i, "a package source takes package only")
	}
	return s, nil
}

func normalizePermissions(p api.AgentContextPermissions) (api.AgentContextPermissions, error) {
	if len(p.Deliveries) > api.AgentContextDeliveriesMax {
		return p, problem("agent_context_invalid_permissions", "", "at most %d deliveries", api.AgentContextDeliveriesMax)
	}
	seen := map[string]bool{}
	out := []string{}
	for _, d := range p.Deliveries {
		d = strings.TrimSpace(d)
		if !deliveryPattern.MatchString(d) {
			return p, problem("agent_context_invalid_permissions", "", "delivery %q must be pr:<branch pattern> or branch:<branch pattern>", d)
		}
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		out = nil
	}
	return api.AgentContextPermissions{Deliveries: out}, nil
}

func cleanRelative(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", false
	}
	c := path.Clean(p)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") || len(c) > 512 {
		return "", false
	}
	return c, true
}

// IsCommit reports whether ref is a full commit SHA rather than a branch.
func IsCommit(ref string) bool { return shaPattern.MatchString(ref) }

// VersionDigest is a context version's identity (ADR-20261027090019 §2): the
// pinned revisions in declaration order, which carry the deps recipe, and the
// agent base image. Lockfile digests are not inputs: the commit a deps
// command runs over fixes them, so equal revisions mean equal lockfiles. The
// branch a commit was reached by and the installation that fetched it are
// not content, so they are left out.
func VersionDigest(revisions []api.AgentContextRevision, baseImage string) string {
	pinned := make([]api.AgentContextRevision, len(revisions))
	for i, r := range revisions {
		r.Ref, r.InstallationID = "", 0
		pinned[i] = r
	}
	revisions = pinned
	body, _ := json.Marshal(struct {
		V         int                        `json:"v"`
		Base      string                     `json:"base"`
		Revisions []api.AgentContextRevision `json:"revisions"`
	}{1, baseImage, revisions})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// ArchiveKey is where agentd stores a pinned commit's archive for builderd:
// per account, keyed by repository and commit.
func ArchiveKey(accountID, repository, commit string) string {
	sum := sha256.Sum256([]byte(repository + "@" + commit))
	return "agent-contexts/" + accountID + "/archives/" + hex.EncodeToString(sum[:]) + ".tar.gz"
}

// ImageStorageKey is where builderd publishes an image of kind (src or
// deps) under its content key.
func ImageStorageKey(accountID, kind, key string) string {
	return agentrunproto.ContextImageKey(accountID, kind, key)
}
