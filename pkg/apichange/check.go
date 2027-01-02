package apichange

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what a deploy's check reads and writes.
type Store interface {
	state.APIChangeStore
	AppByID(ctx context.Context, id string) (state.App, error)
	AppBySlug(ctx context.Context, slug string) (state.App, error)
	LiveDeploymentForScope(ctx context.Context, appID, scope string) (state.Deployment, error)
	GetDeploymentOpenAPIDoc(ctx context.Context, deploymentID, accountID string) ([]byte, state.OpenAPIDocMeta, error)
}

// Source is one deploy's source archive.
type Source struct {
	AppID, Scope string
	Path, Root   string
	// Accepted lets the deploy go on with changes its app blocks.
	Accepted bool
}

// Run compares a source's OpenAPI document with the serving release's. A
// deploy survives its errors: what it cannot read makes the check unavailable.
func Run(ctx context.Context, store Store, in Source) (out state.APIChangeRecord, err error) {
	defer func() {
		// The comparison walks a customer's document.
		if p := recover(); p != nil {
			out.Status, out.Changes, err = api.APIChangesUnavailable, nil, fmt.Errorf("API change check: %v", p)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, api.APIChangeTimeoutSecs*time.Second)
	defer cancel()
	out.Status, out.Policy, out.Accepted = api.APIChangesUnavailable, api.APIChangePolicyWarn, in.Accepted
	app, err := store.AppByID(ctx, in.AppID)
	if err != nil {
		return out, fmt.Errorf("API change check: read app: %w", err)
	}
	if app.PreviewOfSlug == "" {
		// No customer calls a preview, so nothing there is refused.
		out.Policy = api.EffectiveAPIChangePolicy(app.Manifest.APIChangeCheck)
	}
	//nolint:forbidigo // in.Path is a server-created spool path.
	archive, err := os.Open(in.Path)
	if err != nil {
		return out, fmt.Errorf("API change check: open source: %w", err)
	}
	defer func() { _ = archive.Close() }()
	document, err := ReadArchive(ctx, archive, in.Root)
	out.DocumentPath = document.Path
	if err != nil {
		return out, fmt.Errorf("API change check: %w", err)
	}
	if document.Path == "" {
		out.Status = api.APIChangesNoDocument
		return out, nil
	}
	target, err := openapidiff.LoadDeploymentContract(document.JSON)
	if err != nil {
		return out, fmt.Errorf("API change check: %w", err)
	}
	// Kept even without a release to compare with: the next deploy needs it.
	out.Document = document.JSON
	baseline, status, err := servingDocument(ctx, store, app, in.Scope, &out)
	if err != nil {
		return out, err
	}
	if baseline == nil {
		out.Status = status
		return out, nil
	}
	compare(baseline, target, &out)
	return out, nil
}

// servingDocument returns the document of the release clients use now, or nil
// and why there is none. A preview is compared with production.
func servingDocument(ctx context.Context, store Store, app state.App, scope string, out *state.APIChangeRecord) (*openapidiff.Spec, string, error) {
	if app.PreviewOfSlug != "" {
		parent, err := store.AppBySlug(ctx, app.PreviewOfSlug)
		if errors.Is(err, state.ErrNotFound) || err == nil && parent.AccountID != app.AccountID {
			return nil, api.APIChangesFirstRelease, nil
		}
		if err != nil {
			return nil, "", fmt.Errorf("API change check: read production app: %w", err)
		}
		app, scope = parent, ""
	}
	if scope == "" {
		scope = api.DefaultEnvScope
	}
	serving, err := store.LiveDeploymentForScope(ctx, app.ID, scope)
	if errors.Is(err, state.ErrNotFound) {
		return nil, api.APIChangesFirstRelease, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("API change check: read serving release: %w", err)
	}
	out.BaselineDeploymentID = serving.ID
	raw, err := store.DeploymentAPIDocument(ctx, serving.ID)
	if errors.Is(err, state.ErrNotFound) {
		// A document uploaded for the release counts too.
		var meta state.OpenAPIDocMeta
		raw, meta, err = store.GetDeploymentOpenAPIDoc(ctx, serving.ID, app.AccountID)
		if err == nil && meta.Truncated {
			err = state.ErrNotFound
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		return nil, api.APIChangesNoBaseline, nil
	}
	if err != nil {
		return nil, "", fmt.Errorf("API change check: read serving release's document: %w", err)
	}
	spec, err := openapidiff.LoadDeploymentContract(raw)
	if err != nil {
		return nil, api.APIChangesNoBaseline, nil //nolint:nilerr // Nothing to compare with.
	}
	return spec, "", nil
}

func compare(baseline, target *openapidiff.Spec, out *state.APIChangeRecord) {
	var diff api.ReleaseDiffAPIContract
	openapidiff.CompareDeploymentContracts(baseline, target, true, &diff)
	out.Total, out.Unclassified = diff.BreakingCount, diff.UnknownCount
	for _, finding := range diff.Unknowns {
		// A looser login breaks no client; `release diff` shows it. Those past
		// the list's limit stay unclassified.
		if finding.AuthenticationWeakened() {
			out.Unclassified--
		}
	}
	out.BasePath = basePath(baseline)
	for _, finding := range diff.Breaking {
		out.Changes = append(out.Changes, api.APIChange{Kind: finding.Kind, Method: finding.Method, Path: finding.Path,
			ResponseStatus: finding.ResponseStatus, Location: finding.Location, Summary: summary(finding)})
		if literals := literalSiblings(baseline, finding.Path); len(literals) > 0 {
			if out.Literals == nil {
				out.Literals = map[string][]string{}
			}
			out.Literals[finding.Path] = literals
		}
	}
	switch {
	case out.Total > 0:
		out.Status = api.APIChangesBreaking
	case out.Unclassified > 0: // what makes a comparison partial is in its unknowns
		out.Status = api.APIChangesIncomplete
	default:
		out.Status = api.APIChangesClear
	}
}

// literalSiblings are the paths that also fit the template but have their own
// operation, such as /users/me beside /users/{id}.
func literalSiblings(spec *openapidiff.Spec, template string) []string {
	parameters := len(api.PathTemplateParams(template))
	if parameters == 0 {
		return nil
	}
	var out []string
	for other := range spec.Paths {
		if other == template || len(api.PathTemplateParams(other)) >= parameters {
			continue
		}
		if _, fits := api.PathTemplateValues(template, other); fits {
			out = append(out, other)
		}
	}
	slices.Sort(out)
	return out[:min(len(out), api.APIChangeMaxListed)]
}

// basePath is the path of the document's first server, which its paths are
// relative to.
func basePath(spec *openapidiff.Spec) string {
	servers, _ := spec.Raw["servers"].([]any)
	if len(servers) == 0 {
		return ""
	}
	server, _ := servers[0].(map[string]any)
	raw, _ := server["url"].(string)
	u, err := url.Parse(raw)
	if err != nil || strings.ContainsAny(u.Path, "{}") {
		return ""
	}
	return strings.TrimRight("/"+strings.Trim(u.Path, "/"), "/")
}

// summary says what changed for a client, in one line.
func summary(f api.ReleaseDiffContractFinding) string {
	place := f.Location
	if f.ResponseStatus != "" {
		place = strings.TrimSpace("the " + f.ResponseStatus + " response " + f.Location)
	}
	var text string
	switch f.Kind {
	case "operation_removed":
		text = "removed"
	case "response_removed":
		text = "no longer answers " + f.ResponseStatus
	case "field_removed":
		text = "no longer returns " + place
	case "type_change":
		text = "changes the type of " + place
	case "parameter_required", "property_required":
		text = "now requires " + place
	case "request_body_required":
		text = "now requires a request body"
	case "authentication_required":
		text = "now requires a login"
	case "security_requirements_restricted":
		text = "accepts fewer kinds of login"
	default:
		text = strings.TrimSpace(strings.ReplaceAll(f.Kind, "_", " ") + " " + place)
	}
	if f.Kind != "operation_removed" && f.Before != nil && f.After != nil && !isBool(f.Before) {
		text += fmt.Sprintf(" (%v → %v)", f.Before, f.After)
	}
	return strings.TrimSpace(f.Method+" "+f.Path) + " " + strings.TrimSpace(text)
}

func isBool(v any) bool { _, ok := v.(bool); return ok }

// Problem refuses a deploy whose app blocks breaking API changes.
func Problem(check state.APIChangeRecord) *api.Problem {
	if check.Policy != api.APIChangePolicyBlock || check.Status != api.APIChangesBreaking || check.Accepted {
		return nil
	}
	return api.ErrAPIChanges(check.Changes, check.Total)
}

// Response is a record as the API reports it, without callers.
func Response(r state.APIChangeRecord) api.APIChanges {
	out := api.APIChanges{DeploymentID: r.DeploymentID, Status: r.Status, Policy: r.Policy, BaselineDeploymentID: r.BaselineDeploymentID,
		Document: r.DocumentPath, Changes: append([]api.APIChange{}, r.Changes...), Total: r.Total, Unclassified: r.Unclassified,
		Accepted: r.Accepted, Note: api.APIChangesNote(r.Status)}
	if !r.CreatedAt.IsZero() {
		out.CheckedAt = &r.CreatedAt
	}
	return out
}
