package apidserver

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) lookupReleaseRebuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	var logs api.PreviewBuildLogCursor
	if query.Has("build_id") || query.Has("after_seq") {
		logs = api.PreviewBuildLogCursor{BuildID: query.Get("build_id"), AfterSeq: query.Get("after_seq")}
		if !logs.Valid() {
			api.WriteProblem(w, api.ErrValidation("provide an exact build ID and a nonnegative after_seq"))
			return
		}
	}
	narrow := query["app_id"]
	for i, id := range narrow {
		parsed, err := uuid.Parse(id)
		if err != nil || !api.ValidDeploymentResponseCheckID(id) {
			api.WriteProblem(w, api.ErrValidation("provide valid app IDs"))
			return
		}
		narrow[i] = parsed.String()
	}
	if query.Has("repo") || query.Has("commit_sha") || query.Has("app") || query.Has("deployment_id") {
		q := api.PreviewReleaseSelector{Repository: query.Get("repo"), CommitSHA: query.Get("commit_sha"),
			App: query.Get("app"), DeploymentID: query.Get("deployment_id")}
		if query.Has("url") || query.Has("rebuild_id") || !q.Valid() || logs.BuildID != "" && q.DeploymentID == "" {
			api.WriteProblem(w, api.ErrValidation("provide a GitHub repository and full commit SHA, with optional app and deployment ID"))
			return
		}
		out, err := s.lookupPreviewRelease(r, acct, q, narrow, logs)
		if err != nil {
			logCustomerFailure(s.log, "look up a preview commit", err)
			api.WriteProblem(w, api.ErrCapacity("could not look up previews for this commit"))
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	selector, slug, canonical, err := parseReleaseRebuildLink(query.Get("url"), query.Get("rebuild_id"), s.platformHost())
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if selector.DeploymentID != "" && selector.RebuildID == "" {
		preview, err := s.readReleasePreview(r, acct, slug, selector.DeploymentID, narrow, nil, selector.PreviewHead, true, logs)
		if err != nil {
			logCustomerFailure(s.log, "open a preview deployment", err)
			api.WriteProblem(w, api.ErrCapacity("could not look up the exact preview deployment"))
			return
		}
		if preview != nil {
			writeJSON(w, http.StatusOK, api.ReleaseRebuildLookup{
				SourceURL: canonical, Choices: []api.ReleaseRebuildChoice{}, Preview: preview,
			})
			return
		}
	}
	if logs.BuildID != "" || selector.PreviewHead != "" {
		s.notFound(w, "no accessible preview matched this deployment")
		return
	}
	apps, err := s.releaseRebuildApps(r, acct, slug, narrow)
	if err == nil {
		var out api.ReleaseRebuildLookup
		out, err = s.findReleaseRebuilds(r, selector, apps)
		if err == nil {
			out.SourceURL = canonical
			writeJSON(w, http.StatusOK, out)
			return
		}
	}
	logCustomerFailure(s.log, "resolve a saved deployment rebuild", err)
	api.WriteProblem(w, api.ErrCapacity("could not look up saved rebuilds for this link"))
}

func (s *server) findReleaseRebuilds(r *http.Request, selector state.ReleaseRebuildSelector, apps map[string]state.App) (api.ReleaseRebuildLookup, error) {
	ctx := r.Context()
	out := api.ReleaseRebuildLookup{Choices: []api.ReleaseRebuildChoice{}}
	if len(apps) == 0 {
		return out, nil
	}
	for id := range apps {
		selector.VisibleAppIDs = append(selector.VisibleAppIDs, id)
	}
	var selectedRelease string
	if selector.DeploymentID != "" {
		target, err := s.store.DeploymentByID(ctx, selector.DeploymentID)
		if errors.Is(err, state.ErrNotFound) || err == nil && (apps[target.AppID].ID == "" || target.Scope != api.DefaultEnvScope) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if source := target.RebuildSource(); source != nil && api.ValidDeploymentResponseCheckID(source.OriginalDeploymentID) {
			selector.DeploymentID, selectedRelease, selector.ExactTarget = source.OriginalDeploymentID, target.ID, true
		}
	}
	search, canSearch := s.store.(state.ReleaseRebuildLookupStore)
	receipts, canRead := s.store.(state.DeploymentRebuildStore)
	if !canSearch || !canRead {
		return out, errors.New("store does not support rebuild lookup")
	}
	refs, err := search.FindReleaseRebuilds(ctx, selector, api.ReleaseRebuildChoiceLimit+1)
	if err != nil {
		return out, err
	}
	for _, ref := range refs {
		app, visible := apps[ref.AppID]
		if !visible {
			continue
		}
		if selector.ExactTarget {
			releaseID, _ := apidsource.OperationIDs(rebuildOperationID(ref.RebuildID), app.ID)
			if releaseID != selectedRelease {
				continue
			}
		}
		if len(out.Choices) == api.ReleaseRebuildChoiceLimit {
			out.More = true
			break
		}
		choice, err := s.readReleaseRebuildChoice(r, receipts, app, ref)
		if err != nil {
			return out, err
		}
		out.Choices = append(out.Choices, choice)
	}
	return out, nil
}

func (s *server) readReleaseRebuildChoice(r *http.Request, receipts state.DeploymentRebuildStore, app state.App, ref state.ReleaseRebuildReference) (api.ReleaseRebuildChoice, error) {
	var out api.ReleaseRebuildChoice
	plan, err := receipts.GetDeploymentRebuild(r.Context(), ref.OriginalID, ref.RebuildID)
	if err != nil {
		return out, err
	}
	if plan.Source.AppID != app.ID || plan.App != app.Slug || plan.ID != ref.RebuildID || plan.OriginalDeploymentID != ref.OriginalID {
		return out, state.ErrConflict
	}
	plan, err = s.observeDeploymentRebuild(r.Context(), app, plan)
	if err != nil {
		return out, err
	}
	return api.ReleaseRebuildChoice{App: plan.App, AppID: app.ID, OriginalDeploymentID: plan.OriginalDeploymentID,
		RebuildID: plan.ID, DeploymentID: plan.DeploymentID, BuildID: plan.BuildID, BuildStatus: plan.BuildStatus,
		CommitSHA: plan.CommitSHA, CacheMode: plan.CacheMode, Status: plan.Status}, nil
}

func (s *server) releaseRebuildApps(r *http.Request, acct state.Account, slug string, narrow []string) (map[string]state.App, error) {
	apps, err := s.releaseRebuildInventory(r, acct)
	if err != nil {
		return nil, err
	}
	apps = slices.DeleteFunc(apps, func(app state.App) bool {
		return app.PreviewOfSlug != "" || slug != "" && slug != app.Slug ||
			(len(narrow) != 0 && !slices.Contains(narrow, app.ID))
	})
	apps, err = appaccess.VisibleApps(r, s.store, actorAccount(r, acct), apps)
	if err != nil {
		return nil, err
	}
	out := make(map[string]state.App, len(apps))
	for _, app := range apps {
		out[app.ID] = app
	}
	return out, nil
}

// Company connections use their organization's inventory. Account keys keep
// the creator-owned inventory used by the existing deployment endpoints.
func (s *server) releaseRebuildInventory(r *http.Request, acct state.Account) ([]state.App, error) {
	ctx := r.Context()
	_, key, _ := authmw.AccountFromContext(r)
	if key != nil && key.OrgID != "" {
		org, err := s.store.OrgByID(ctx, key.OrgID)
		if err != nil {
			return nil, err
		}
		if !org.Personal {
			lister, ok := s.store.(state.OrgAppLister)
			if !ok {
				return nil, errors.New("store does not support organization app inventory")
			}
			return lister.ListAppsByOrg(ctx, org.ID)
		}
	}
	apps, err := s.store.ListApps(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(apps, func(app state.App) bool { return app.AccountID != acct.ID }), nil
}

func parseReleaseRebuildLink(raw, selected, host string) (state.ReleaseRebuildSelector, string, string, error) {
	q := state.ReleaseRebuildSelector{RebuildID: selected}
	bad := errors.New("provide a GitHub pull request URL or a release link from this Gregale dashboard")
	if selected != "" {
		id, err := uuid.Parse(selected)
		if err != nil || !api.ValidDeploymentResponseCheckID(selected) {
			return q, "", "", errors.New("provide a valid rebuild receipt ID")
		}
		q.RebuildID = id.String()
	}
	if repo, pr, err := api.ParseGitHubPullRequestURL(raw); err == nil {
		if pr > 2147483647 {
			return q, "", "", bad
		}
		q.Repository, q.PullRequest = repo, pr
		return q, "", "https://github.com/" + repo + "/pull/" + strconv.Itoa(pr), nil
	}
	if len(raw) > 4096 {
		return q, "", "", bad
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !isDashboardLinkHost(u.Host, host) ||
		u.User != nil || u.RawPath != "" || u.RawFragment != "" || u.ForceQuery {
		return q, "", "", bad
	}
	parts := strings.Split(strings.Trim(strings.TrimSpace(u.Path), "/"), "/")
	var deployment, slug string
	switch {
	case len(parts) == 3 && parts[0] == "dashboard" && parts[1] == "releases":
		deployment = parts[2]
	case len(parts) == 5 && parts[0] == "dashboard" && parts[1] == "apps" && parts[3] == "deployments" &&
		(api.ValidAppSlug(parts[2]) || api.ValidPreviewAppSlug(parts[2])):
		slug, deployment = parts[2], parts[4]
	default:
		return q, "", "", bad
	}
	q.PreviewHead = api.PreviewVerificationReviewHead(u.RawQuery)
	if q.PreviewHead != "" && (!api.ValidPreviewAppSlug(slug) || u.Fragment != "preview-response" || q.RebuildID != "") {
		return q, "", "", bad
	}
	params, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.RawQuery != "" && q.PreviewHead == "" && (slug == "" || len(params) != 1 || len(params["rebuild"]) != 1) {
		return q, "", "", bad
	}
	if id := params.Get("rebuild"); id != "" || u.RawQuery != "" && q.PreviewHead == "" {
		parsed, err := uuid.Parse(id)
		if err != nil || !api.ValidDeploymentResponseCheckID(id) || q.RebuildID != "" && q.RebuildID != parsed.String() {
			return q, "", "", bad
		}
		q.RebuildID = parsed.String()
	}
	if u.Fragment != "" && (u.Fragment != "preview-response" || !api.ValidPreviewAppSlug(slug) || q.RebuildID != "") {
		return q, "", "", bad
	}
	id, err := uuid.Parse(deployment)
	if err != nil || !api.ValidDeploymentResponseCheckID(deployment) {
		return q, "", "", bad
	}
	q.DeploymentID = id.String()
	parts[len(parts)-1] = q.DeploymentID
	canonical := url.URL{Scheme: "https", Host: strings.ToLower(u.Host), Path: "/" + strings.Join(parts, "/"), RawQuery: params.Encode(), Fragment: u.Fragment}
	return q, slug, canonical.String(), nil
}
