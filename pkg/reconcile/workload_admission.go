package reconcile

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

const EmptyWorkloadPlanReason = "scan produced zero workloads; reconcile refused"

var ErrInvalidWorkloadPlan = errors.New("reconcile: invalid workload plan")

func validatePlatformTenantPolicy(plan api.Plan, workloads []reposcan.Workload) error {
	if reasons := ProjectImageLifecycleAdmissionReasons(plan, workloads); len(reasons) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidWorkloadPlan, strings.Join(reasons, "; "))
	}
	if plan.ConsumerKeysPerApp() > 0 {
		return nil
	}
	for _, workload := range workloads {
		if workload.PlatformTenantRequired != nil && *workload.PlatformTenantRequired {
			return &api.APIError{Problem: *api.ErrPlanPlatformTenantRequiredNotAllowed(plan)}
		}
	}
	return nil
}

// WorkloadPlanAdmissionReasons are the plan gates a project deploy applies to
// workloads before it writes them: declared resources, image processes,
// lifecycle settings and platform-tenant-required apps. PR previews apply
// them to the workloads a pull request builds; a head the plan refuses at
// merge must not run as a preview (ADR-20261031180000).
func WorkloadPlanAdmissionReasons(plan api.Plan, workloads []reposcan.Workload) []string {
	reasons := ProjectImageLifecycleAdmissionReasons(plan, workloads)
	if plan.ConsumerKeysPerApp() > 0 {
		return reasons
	}
	for _, workload := range workloads {
		if workload.PlatformTenantRequired != nil && *workload.PlatformTenantRequired {
			reasons = append(reasons, fmt.Sprintf("workload %q: the %s plan does not include platform-tenant-required apps", workload.Name, plan))
		}
	}
	return reasons
}

// ProjectImageLifecycleAdmissionReasons keeps background image workloads, and
// built workers, on their worker/job lifecycle and applies the same plan gate
// as standalone apps.
func ProjectImageLifecycleAdmissionReasons(plan api.Plan, workloads []reposcan.Workload) []string {
	var reasons []string
	for _, workload := range workloads {
		reasons = append(reasons, composeResourcesAdmissionReasons(plan, workload)...)
		if workload.AppProtocol != "" && !plan.AppProtocolAllowed(workload.AppProtocol) {
			reasons = append(reasons, fmt.Sprintf("workload %q: the %s plan does not include x-gregale-app-protocol %s", workload.Name, plan, workload.AppProtocol))
		}
		if workload.Streaming != nil && *workload.Streaming && !plan.StreamingResponseAllowed() {
			reasons = append(reasons, fmt.Sprintf("workload %q: the %s plan does not include x-gregale-streaming", workload.Name, plan))
		}
		// Built services carry Compose process overrides too (ADR-20261022160000).
		if err := workload.ImageProcess.ValidatePlan(plan); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q: image process: %s", workload.Name, err))
		}
		mode := scanExecutionMode(workload)
		if workload.Image == "" && mode == "" {
			continue
		}
		manifest := api.AppManifest{ExecutionMode: mode}
		if err := manifest.ValidateLifecyclePlan(plan); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q: %s", workload.Name, err))
		}
	}
	return reasons
}

// WorkloadAdmissionReasons applies the create-time app identity constraints
// before a project plan is declared applicable. A same-key app is an intended
// project member update; reusing an account-wide slug with another key would
// fail the later create and can otherwise leave a partially applied project.
func WorkloadAdmissionReasons(workloads []reposcan.Workload, accountApps []state.App, projectID string) []string {
	return WorkloadAdmissionReasonsWithManaged(workloads, nil, accountApps, projectID)
}

// WorkloadAdmissionReasonsWithManaged extends the project admission checks
// with the Compose dependency graph. Denylisted stateful images remain external
// managed resources and are not included in the deploy order.
func WorkloadAdmissionReasonsWithManaged(workloads []reposcan.Workload, managed []reposcan.Managed, accountApps []state.App, projectID string, references ...[]reposcan.Workload) []string {
	if len(workloads) == 0 {
		return []string{EmptyWorkloadPlanReason}
	}

	bySlug := make(map[string]state.App, len(accountApps))
	var projectApps []state.App
	for _, app := range accountApps {
		bySlug[app.Slug] = app
		if projectID != "" && app.ProjectID == projectID {
			projectApps = append(projectApps, app)
		}
	}
	// A renamed service keeps its previous name's app (ADR-20261029090000),
	// so that app is this workload's member.
	renamed := RenamedWorkloads(workloads, projectApps)
	member := func(app state.App, workload reposcan.Workload) bool {
		return app.WorkloadName == workload.Name || renamed[app.WorkloadName] == workload.Name
	}
	seen := make(map[string]string, len(workloads))
	var reasons []string
	for _, workload := range PreserveAppSlugs(workloads, accountApps, projectID) {
		slug := AppSlug(workload)
		for _, app := range accountApps {
			if projectID != "" && app.ProjectID == projectID && app.WorkloadName == workload.Name && app.PreviewOfSlug == "" && app.Status != state.AppDeleted && app.Slug != slug {
				reasons = append(reasons, fmt.Sprintf("workload %q already uses app slug %q; existing project members cannot be renamed during import", workload.Name, app.Slug))
			}
		}
		if workload.DetectedBy.Detector == "serverless" {
			reasons = append(reasons, fmt.Sprintf(
				"workload %q is a Serverless function without an execution adapter; create a function app and deploy the handler explicitly",
				workload.Name))
		}
		if workload.Image != "" && !api.ValidProjectImage(workload.Image) {
			reasons = append(reasons, fmt.Sprintf(
				"workload %q has an invalid image reference", workload.Name))
		}
		if err := workload.ImageHealthcheck.Validate(); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has an invalid image healthcheck: %s", workload.Name, err))
		}
		if err := workload.ImageProcess.Validate(); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has an invalid image process: %s", workload.Name, err))
		}
		if err := workload.DockerfileBuild.Validate(); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid build options: %s", workload.Name, err))
		}
		if err := api.ValidateSecretFiles(workload.SecretFiles); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid secret files: %s", workload.Name, err))
		}
		if err := api.ValidateConfigFiles(workload.ConfigFiles); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid configs: %s", workload.Name, err))
		}
		if err := api.ValidateGuestHostname(workload.Hostname); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has an invalid hostname: %s", workload.Name, err))
		}
		if err := api.ValidateHostEntries(workload.ExtraHosts); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid extra_hosts: %s", workload.Name, err))
		}
		if err := api.ValidateUlimits("ulimits", workload.Ulimits); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid ulimits: %s", workload.Name, err))
		}
		if err := api.ValidateContainerOptions(workload.ContainerOptions); err != nil {
			reasons = append(reasons, fmt.Sprintf("workload %q has invalid container options: %s", workload.Name, err))
		}
		if workload.Image != "" && !workload.DockerfileBuild.IsZero() {
			reasons = append(reasons, fmt.Sprintf("workload %q is a prebuilt image; build options apply only to Dockerfile builds", workload.Name))
		}
		if api.IsReservedAppSlug(slug) {
			// Do not strand a project that already owns a reserved collision:
			// it must remain deployable while the operator migrates it. Only a
			// fresh allocation (or a collision outside this exact member) is
			// rejected.
			app, exists := bySlug[slug]
			if !exists || projectID == "" || app.ProjectID != projectID || !member(app, workload) || app.PreviewOfSlug != "" {
				reasons = append(reasons, fmt.Sprintf(
					"workload %q uses app slug %q reserved for a Gregale service",
					workload.Name, slug))
				continue
			}
		}
		if !api.ValidAppSlug(slug) {
			reasons = append(reasons, fmt.Sprintf(
				"workload %q has invalid app slug %q; use 3-40 lowercase letters, digits, or hyphens",
				workload.Name, slug))
			continue
		}
		if firstRoot, duplicate := seen[slug]; duplicate {
			reasons = append(reasons, fmt.Sprintf(
				"workload %q produces a duplicate app slug for roots %q and %q; choose distinct app names",
				workload.Name, firstRoot, workload.RootDir))
			continue
		}
		seen[slug] = workload.RootDir
		if app, exists := bySlug[slug]; exists && !adoptableFunctionApp(app, workload) &&
			(projectID == "" || app.ProjectID != projectID || !member(app, workload) || app.PreviewOfSlug != "") {
			reasons = append(reasons, fmt.Sprintf(
				"workload %q conflicts with existing app slug %q outside this project member",
				workload.Name, app.Slug))
		}
	}
	reasons = append(reasons, reposcan.DependencyValidationReasons(workloads, managed, references...)...)
	if len(references) > 0 {
		scan := reposcan.Result{Workloads: workloads}
		for _, group := range references {
			scan.DependencyReferences = append(scan.DependencyReferences, group...)
		}
		referenceNames := workloadNameSet(scan.DependencyReferences)
		available := availableServiceNames(scan, state.Project{ID: projectID, AccountID: projectAccountID(accountApps, projectID)}, accountApps)
		for _, workload := range workloads {
			for _, name := range slices.Sorted(maps.Keys(workload.DependsOnConditions)) {
				condition := workload.DependsOnConditions[name]
				_, reference := referenceNames[name]
				if _, ok := available[name]; reference && condition == api.ComposeDependencyHealthy && !ok {
					reasons = append(reasons, fmt.Sprintf("workload %q requires healthy dependency %q; select that dependency or migrate it to this project first", workload.Name, name))
				}
			}
		}
	}
	return reasons
}

func projectAccountID(apps []state.App, projectID string) string {
	for _, app := range apps {
		if projectID != "" && app.ProjectID == projectID {
			return app.AccountID
		}
	}
	return ""
}

func validateWorkloadAdmissionWithManaged(workloads []reposcan.Workload, managed []reposcan.Managed, accountApps []state.App, projectID string, references ...[]reposcan.Workload) error {
	reasons := WorkloadAdmissionReasonsWithManaged(workloads, managed, accountApps, projectID, references...)
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrInvalidWorkloadPlan, strings.Join(reasons, "; "))
}

// BlockedAppNameReasons refuses workloads whose app name blocklist (the
// app_name_blocklist runtime setting, api.ParseAppNameBlocklist) matches. The
// list binds only new names: a project member that already has the name, or a
// standalone function app of the account the import adopts, keeps it.
func BlockedAppNameReasons(workloads []reposcan.Workload, accountApps []state.App, projectID string, blocklist []string) []string {
	if len(blocklist) == 0 || len(workloads) == 0 {
		return nil
	}
	bySlug := make(map[string]state.App, len(accountApps))
	var projectApps []state.App
	for _, app := range accountApps {
		bySlug[app.Slug] = app
		if projectID != "" && app.ProjectID == projectID {
			projectApps = append(projectApps, app)
		}
	}
	renamed := RenamedWorkloads(workloads, projectApps)
	var reasons []string
	for _, workload := range PreserveAppSlugs(workloads, accountApps, projectID) {
		slug := AppSlug(workload)
		// An invalid slug already has its own reason.
		if !api.ValidAppSlug(slug) {
			continue
		}
		if _, blocked := api.MatchAppNameBlocklist(slug, blocklist); !blocked {
			continue
		}
		if app, exists := bySlug[slug]; exists {
			member := app.WorkloadName == workload.Name || renamed[app.WorkloadName] == workload.Name
			if adoptableFunctionApp(app, workload) ||
				(projectID != "" && app.ProjectID == projectID && member && app.PreviewOfSlug == "") {
				continue
			}
		}
		reasons = append(reasons, fmt.Sprintf(
			"workload %q uses app name %q, which is not available; set another name for it",
			workload.Name, slug))
	}
	return reasons
}

// adoptableFunctionApp reports whether app is a function app of the
// account outside any project that a function workload takes over: the app
// `gregale deploy` made under the same slug (ADR-20261108160000 §1).
func adoptableFunctionApp(app state.App, workload reposcan.Workload) bool {
	return workload.Function != nil && app.Type == state.AppTypeFunction && app.ProjectID == "" &&
		app.Status != state.AppDeleted && app.PreviewOfSlug == ""
}
