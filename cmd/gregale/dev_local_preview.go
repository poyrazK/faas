package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/previewrepro"
)

func resolveDevLocalPreviewDeployment(ctx context.Context, slug, deploymentID, head string) (*previewrepro.DeploymentPlan, error) {
	reviewLink := strings.Contains(slug, "://")
	if (!reviewLink && (!api.ValidPreviewAppSlug(slug) || !api.ValidDeploymentResponseCheckID(deploymentID))) ||
		(head != "" && !api.ValidSourceConfigurationCommit(head)) {
		return nil, errors.New("supply a PR preview workload slug, an exact deployment UUID, and an optional full commit SHA")
	}
	client, err := authedClient()
	if err != nil {
		return nil, err
	}
	if reviewLink {
		slug, deploymentID, err = previewrepro.ParseDeploymentReviewLink(slug, client.BaseURL())
		if err != nil {
			return nil, err
		}
	}
	preview, err := client.GetPreview(ctx, slug)
	if err != nil {
		return nil, err
	}
	if preview.App.Slug != slug {
		return nil, errors.New("the response did not match the requested preview")
	}
	env, err := client.GetPreviewRepairEnvironment(ctx, preview.App)
	if err != nil {
		return nil, err
	}
	if env == nil {
		return nil, errors.New("the PR preview's repository is unavailable")
	}
	d, err := client.GetDeployment(ctx, deploymentID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.ReplaceAll(d.ID, "-", ""), strings.ReplaceAll(deploymentID, "-", "")) ||
		(head != "" && d.CommitSHA != head) {
		return nil, errors.New("the response did not match the exact deployment and commit")
	}
	plan, err := previewrepro.ForDeployment(preview.App, env.RepoFullName, d)
	if err == nil && env.TotalWorkloads > 1 && plan.RecordedBuild == nil {
		return nil, errors.New("multi-workload repair requires a recorded build failure")
	}
	if err == nil && reviewLink {
		plan.UseReviewHost(previewrepro.DashboardHost(client.BaseURL()))
	}
	return plan, err
}

func printDevLocalPreviewError(title string, err error, plan *api.PreviewReproductionPlan) int {
	if plan != nil {
		err = fmt.Errorf("%w. Recorded release source is %s at %s with workload directory %q", err, plan.RepoFullName, plan.CommitSHA, plan.SourceRoot)
	}
	return printErr(title, err)
}

func resolveDevLocalPreview(ctx context.Context, slug, head, path string) (*api.PreviewReproductionPlan, string, string, error) {
	if !api.ValidPreviewAppSlug(slug) || !api.ValidSourceConfigurationCommit(head) {
		return nil, "", "", errors.New("supply a PR preview root slug and its full head SHA with --from-preview and --head")
	}
	client, err := authedClient()
	if err != nil {
		return nil, "", "", err
	}
	status, err := client.GetPreviewEnvironmentStatus(ctx, slug)
	if err != nil {
		return nil, "", "", err
	}
	plan := status.LocalReproduction()
	if plan == nil || plan.PreviewSlug != slug {
		return nil, "", "", errors.New("this preview has no local reproduction plan for an open single-app PR")
	}
	if plan.CommitSHA != head {
		return nil, "", "", fmt.Errorf("the preview head changed to %s; inspect the current preview before reproducing it", plan.CommitSHA)
	}
	root, source, err := matchDevLocalPreviewCheckout(path, *plan)
	return plan, root, source, err
}

func matchDevLocalPreviewCheckout(path string, plan api.PreviewReproductionPlan) (string, string, error) {
	root, source, head, err := devLocalPreviewCheckout(path, plan)
	if err != nil {
		return "", "", err
	}
	if head != plan.CommitSHA {
		return "", "", fmt.Errorf("checkout has head %s; select a checkout at %s", head, plan.CommitSHA)
	}
	return root, source, nil
}

func devLocalPreviewCheckout(path string, plan api.PreviewReproductionPlan) (string, string, string, error) {
	root, err := gitRootFromCwd(path)
	if errors.Is(err, ErrNotInGitRepo) {
		return "", "", "", fmt.Errorf("open a checkout of %s or select it with --path", plan.RepoFullName)
	}
	if err != nil {
		return "", "", "", err
	}
	if _, err := devLocalPreviewOrigin(root, plan.RepoFullName); err != nil {
		return "", "", "", err
	}
	head, err := resolveHEAD(root)
	if err != nil {
		return "", "", "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", "", err
	}
	source := filepath.Join(root, filepath.FromSlash(plan.SourceRoot))
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil || resolved != source {
		return "", "", "", fmt.Errorf("preview source root %q must be a directory inside the checkout", plan.SourceRoot)
	}
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return "", "", "", fmt.Errorf("preview source root %q must be a directory inside the checkout", plan.SourceRoot)
	}
	return root, source, head, nil
}

func devLocalPreviewOrigin(root, repository string) (string, error) {
	origin, err := gitRemoteOrigin(root)
	if err != nil {
		return "", fmt.Errorf("use a checkout whose Git origin is %s", repository)
	}
	owner, repo, err := parseGitRemoteURL(origin)
	if err != nil || !strings.EqualFold(owner+"/"+repo, repository) {
		return "", fmt.Errorf("checkout origin does not match %s", repository)
	}
	return origin, nil
}

func requireCleanDevLocalPreviewCheckout(root, envPath string) error {
	// Untracked test configuration is allowed. Tracked edits to any file,
	// including this one, change the starting checkout.
	allowed := ""
	if envPath != "" {
		if resolved, err := filepath.EvalSymlinks(envPath); err == nil {
			if relative, err := filepath.Rel(root, resolved); err == nil {
				allowed = filepath.ToSlash(relative)
			}
		}
	}
	status, err := runGitCmd(root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return err
	}
	for entry := range strings.SplitSeq(status, "\x00") {
		if entry != "" && !(allowed != "" && entry == "?? "+allowed) {
			return errors.New("start from a clean checkout at the recorded commit; edits can be made once local dev is running")
		}
	}
	return nil
}

func checkDevLocalPreviewInputs(plan api.PreviewReproductionPlan, root, source string, shell, file []string, localPostgres bool) error {
	required := append([]string(nil), plan.RequiredKeys...)
	requirements, err := requiredSecretFileAt(source)
	if err == nil && requirements == "" && root != source {
		requirements, err = requiredSecretFileAt(root)
	}
	if err != nil {
		return err
	}
	if requirements != "" {
		keys, err := readRequiredSecretKeys(requirements)
		if err != nil {
			return err
		}
		required = append(required, keys...)
	}
	manifest, found, err := gregalemanifest.Load(source)
	if err == nil && !found && root != source {
		manifest, _, err = gregalemanifest.Load(root)
	}
	if err != nil {
		return err
	}
	if manifest != nil {
		for _, database := range manifest.Databases {
			if (database.App == "" || database.App == plan.ParentApp) &&
				(database.EffectiveScope() == api.DefaultEnvScope || database.EffectiveScope() == "production") {
				required = append(required, database.EffectiveEnvironmentKey())
			}
		}
	}
	var bindings map[string]string
	if localPostgres {
		bindings = map[string]string{"DATABASE_URL": "provided by local Postgres"}
	}
	have := make(map[string]bool)
	for _, assignment := range devLocalEnv(shell, bindings, file) {
		if key, value, ok := strings.Cut(assignment, "="); ok {
			have[key] = value != ""
		}
	}
	var missing []string
	for _, key := range sortedUniqueStrings(required) {
		if !have[key] {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		message := "missing local configuration " + strings.Join(missing, ", ") + ". Supply test values in the shell or with --env-file."
		if slices.Contains(missing, "DATABASE_URL") {
			message += " Use --offline --postgres to provide DATABASE_URL."
		}
		return errors.New(message)
	}
	return nil
}
