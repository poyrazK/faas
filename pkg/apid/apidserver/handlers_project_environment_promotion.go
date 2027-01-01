package apidserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/durable"
	"github.com/onebox-faas/faas/pkg/apid/environmentrollback"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	promotionapi "github.com/onebox-faas/faas/pkg/apid/promotion"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectEnvironmentPromotionTokenWire is deliberately independent from the
// source-upload plan token. It is an opaque identity, not a bearer credential:
// execute and approval paths must recompute the current preview before using
// it.
type projectEnvironmentPromotionTokenWire = promotionapi.TokenWire

type projectEnvironmentPromotionPlan struct {
	WriterBinding                    *promotionapi.WriterBinding
	TargetEnvironment                state.ProjectEnvironment
	SchemaManifest                   *api.ProjectPromotionPostgresSchemaManifest
	PromotionHashWithoutBackupPolicy string
	ReleaseSecrets                   map[string]map[string]string
	Workers                          bool
	Migrate                          bool
	HealthPolicy                     *api.ProjectPromotionHealthPolicy
	ProjectID                        string
	Preview                          api.ProjectEnvironmentPromotionPreviewResponse
	Apps                             map[string]state.App
	Sources                          map[string]state.Deployment
	Targets                          map[string]state.Deployment
	FromReleaseSet                   *state.ProjectReleaseSet
	ToReleaseSet                     *state.ProjectReleaseSet
	Qualification                    *state.ProjectEnvironmentQualification
	QualificationRequired            bool
	ReleaseGraphMode                 bool
	ReleaseTTLSeconds                int
	FallbackTargetMembers            []state.ProjectReleaseMember
	SyncConfig                       bool
	SourceConfig                     state.ProjectEnvironmentConfig
	TargetConfig                     state.ProjectEnvironmentConfig
	SourceFeatureFlagsHash           string
	TargetFeatureFlagsHash           string
	ReleaseConfiguration             *state.ProjectEnvironmentPromotionReleaseConfiguration
}

func (s *server) previewProjectEnvironmentPromotion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	projectSlug := r.PathValue("slug")
	fromEnvironment := strings.TrimSpace(r.URL.Query().Get("from"))
	toEnvironment := strings.TrimSpace(r.PathValue("environment"))
	syncConfig, err := parseProjectEnvironmentPromotionSyncConfig(r.URL.Query().Get("sync_config"))
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid config sync option", "sync_config must be true or false"))
		return
	}
	verify, err := parseProjectEnvironmentPromotionSyncConfig(r.URL.Query().Get("verify"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("verify must be true or false"))
		return
	}
	migrate, err := parseProjectEnvironmentPromotionSyncConfig(r.URL.Query().Get("migrate"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("migrate must be true or false"))
		return
	}
	workers, err := parseProjectEnvironmentPromotionSyncConfig(r.URL.Query().Get("workers"))
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("workers must be true or false"))
		return
	}
	var backupMaxAge time.Duration
	if query := r.URL.Query(); query.Has("backup_max_age") {
		backupMaxAge, err = api.ParseManagedPostgresRestoreDrillMaxAge(query.Get("backup_max_age"))
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("backup_max_age must be a positive duration such as 24h or 7d"))
			return
		}
	}
	schemaBaselines, err := readPromotionPostgresSchemaBaselines(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("postgres_schema_baselines must be one valid version 1 manifest"))
		return
	}
	writerEvidence, writerSelection, err := readPromotionPostgresWriterInputs(r)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	var writerQualificationID string
	if values, present := r.URL.Query()["postgres_writer_qualification"]; present {
		if len(values) != 1 || !api.ValidPromotionWriterQualificationID(values[0]) || writerEvidence == nil {
			api.WriteProblem(w, api.ErrValidation("postgres_writer_qualification must be one qualification UUID used with postgres_writer_evidence"))
			return
		}
		writerQualificationID = values[0]
	}
	plan, problem := s.buildProjectEnvironmentPromotionPlan(r.Context(), acct, projectSlug, fromEnvironment, toEnvironment, syncConfig, verify, migrate, workers)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	s.attachPromotionPostgresRecovery(r, acct, &plan, backupMaxAge)
	if schemaBaselines != nil {
		w.Header().Set("Cache-Control", "no-store")
		s.attachPromotionPostgresSchema(r, acct, &plan, *schemaBaselines)
	}
	if writerEvidence != nil {
		w.Header().Set("Cache-Control", "no-store")
		if writerQualificationID != "" {
			s.attachPromotionPostgresWriterPreflight(r, acct, &plan, *writerEvidence, writerQualificationID)
		} else {
			s.attachPromotionPostgresWriter(r, acct, &plan, *writerEvidence)
		}
	}
	if writerSelection != nil {
		w.Header().Set("Cache-Control", "no-store")
		s.attachSelectedPromotionPostgresWriter(r, acct, &plan, *writerSelection)
	}
	writeJSON(w, http.StatusOK, plan.Preview)
}

func parseProjectEnvironmentPromotionSyncConfig(raw string) (bool, error) {
	if strings.TrimSpace(raw) == "" {
		return false, nil
	}
	return strconv.ParseBool(strings.TrimSpace(raw))
}

func (s *server) buildProjectEnvironmentPromotionPlan(ctx context.Context, acct state.Account, projectSlug, fromEnvironment, toEnvironment string, syncConfig bool, verify ...bool) (projectEnvironmentPromotionPlan, *api.Problem) {
	return s.buildProjectEnvironmentPromotionSecretPlan(ctx, acct, projectSlug, fromEnvironment, toEnvironment, syncConfig, nil, verify...)
}

func (s *server) buildProjectEnvironmentPromotionSecretPlan(ctx context.Context, acct state.Account, projectSlug, fromEnvironment, toEnvironment string, syncConfig bool, secrets map[string]map[string]string, verify ...bool) (projectEnvironmentPromotionPlan, *api.Problem) {
	plan := projectEnvironmentPromotionPlan{
		Apps:           make(map[string]state.App),
		Sources:        make(map[string]state.Deployment),
		Targets:        make(map[string]state.Deployment),
		SyncConfig:     syncConfig,
		ReleaseSecrets: secrets,
		Migrate:        len(verify) > 1 && verify[1],
		Workers:        len(verify) > 2 && verify[2],
	}
	if len(secrets) > 0 {
		if problem := s.promotionSecretOptions(toEnvironment, syncConfig, verify); problem != nil {
			return plan, problem
		}
	}
	if fromEnvironment == "" {
		return plan, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Source environment required", "from is required")
	}
	if !api.ValidProjectEnvironmentSlug(fromEnvironment) || !api.ValidProjectEnvironmentSlug(toEnvironment) {
		return plan, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid environment", "source and target must be lowercase project environment slugs")
	}
	if fromEnvironment == toEnvironment {
		return plan, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Environments must differ", "source and target must be different project environments")
	}

	project, to, toConfig, problem := s.loadProjectEnvironmentConfig(ctx, acct, projectSlug, toEnvironment)
	if problem != nil {
		return plan, problem
	}
	plan.ProjectID, plan.TargetEnvironment = project.ID, to
	_, from, fromConfig, problem := s.loadProjectEnvironmentConfig(ctx, acct, projectSlug, fromEnvironment)
	if problem != nil {
		return plan, problem
	}
	plan.SourceConfig, plan.TargetConfig = fromConfig, toConfig
	if problem := s.loadPromotionFeatureFlagIdentities(ctx, &plan, from, to); problem != nil {
		return plan, problem
	}
	configChanges, err := projectEnvironmentConfigDiff(fromConfig.Values, toConfig.Values)
	if err != nil {
		return plan, api.ErrInternal("could not compare environment configurations")
	}
	configDiff := api.ProjectEnvironmentConfigDiffResponse{
		ProjectSlug: project.Slug, FromEnvironment: from.Slug, ToEnvironment: to.Slug,
		FromVersion: fromConfig.Version, ToVersion: toConfig.Version,
		FromHash: configHashOrEmpty(fromConfig), ToHash: configHashOrEmpty(toConfig),
		Changes: configChanges,
	}

	apps, err := s.store.AppsForProject(ctx, acct.ID, project.ID)
	if err != nil {
		return plan, api.ErrCapacity("could not list project workloads")
	}
	apps, err = promotionapi.Membership(ctx, s.store, acct.ID, project.ID, fromEnvironment, toEnvironment, apps)
	if err != nil {
		return plan, api.ErrCapacity("could not inspect promotion environment membership")
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Slug < apps[j].Slug })

	changes := make([]api.ProjectEnvironmentPromotionChange, 0, len(apps))
	blockingReasons := make([]string, 0)
	if len(apps) == 0 {
		blockingReasons = append(blockingReasons, "source environment has no workloads to promote")
	}
	if reason := s.promotionWorkerOptions(plan, len(verify) > 0 && verify[0], toEnvironment); reason != "" {
		blockingReasons = append(blockingReasons, reason)
	}
	if plan.Migrate && (!syncConfig || len(verify) == 0 || !verify[0]) {
		blockingReasons = append(blockingReasons, "migration promotion requires --sync-config --verify")
	}
	if plan.Migrate && !s.promotionMigrationsEnabled {
		blockingReasons = append(blockingReasons, "migration promotion is disabled pending native qualification")
	}
	fromReleaseSet, problem := s.activeProjectEnvironmentReleaseSet(ctx, acct.ID, project.ID, fromEnvironment)
	if problem != nil {
		return plan, problem
	}
	toReleaseSet, problem := s.activeProjectEnvironmentReleaseSet(ctx, acct.ID, project.ID, toEnvironment)
	if problem != nil {
		return plan, problem
	}
	if fromReleaseSet.ID != "" {
		plan.FromReleaseSet = &fromReleaseSet
	}
	if toReleaseSet.ID != "" {
		plan.ToReleaseSet = &toReleaseSet
	}
	if syncConfig && toReleaseSet.ID == "" {
		blockingReasons = append(blockingReasons, fmt.Sprintf("configuration sync (--sync-config) needs an active release set in %s, so that configuration and services switch together; promote without --sync-config, or publish a release set there first", toEnvironment))
	}
	plan.ReleaseGraphMode, err = promotionapi.UsesReleaseGraph(ctx, s.store, acct.ID, toEnvironment, plan.FromReleaseSet, plan.ToReleaseSet)
	if err != nil {
		return plan, api.ErrCapacity("could not inspect target environment deployments")
	}
	if plan.ReleaseGraphMode {
		switch {
		case plan.FromReleaseSet != nil && plan.ToReleaseSet != nil:
			plan.ReleaseTTLSeconds = min(plan.FromReleaseSet.TTLSeconds, plan.ToReleaseSet.TTLSeconds)
		case plan.FromReleaseSet != nil:
			plan.ReleaseTTLSeconds = plan.FromReleaseSet.TTLSeconds
		case plan.ToReleaseSet != nil:
			plan.ReleaseTTLSeconds = plan.ToReleaseSet.TTLSeconds
		}
		if plan.ReleaseTTLSeconds <= 0 || plan.ReleaseTTLSeconds > api.RevisionPinMaxTTLSeconds {
			blockingReasons = append(blockingReasons, "release graph TTL is outside the supported revision-pin window")
		}
	}
	if reason, problem := s.previewPromotionReleaseConfiguration(ctx, acct.ID, &plan, fromEnvironment, toEnvironment); problem != nil {
		return plan, problem
	} else if reason != "" {
		blockingReasons = append(blockingReasons, reason)
	}
	if plan.ReleaseConfiguration != nil && plan.ReleaseConfiguration.DestinationConfigHash != "" && (len(verify) == 0 || !verify[0]) {
		blockingReasons = append(blockingReasons, "service graph promotion requires --verify")
	}
	for _, app := range apps {
		plan.Apps[app.Slug] = app
		if plan.ReleaseGraphMode && app.Manifest.RevisionPinTTLSeconds < plan.ReleaseTTLSeconds {
			blockingReasons = append(blockingReasons, fmt.Sprintf(
				"workload %q revision pin TTL is shorter than the promoted release graph TTL; set at least %ds with `gregale app %s --revision-pin-ttl`", app.Slug, plan.ReleaseTTLSeconds, app.Slug))
		}
		source, sourceErr := projectEnvironmentPromotionSelectedDeployment(ctx, s.store, app, fromEnvironment, plan.FromReleaseSet)
		if sourceErr != nil && !errors.Is(sourceErr, state.ErrNotFound) {
			return plan, api.ErrCapacity("could not inspect source environment deployments")
		}
		target, targetErr := projectEnvironmentPromotionSelectedDeployment(ctx, s.store, app, toEnvironment, plan.ToReleaseSet)
		if targetErr != nil && !errors.Is(targetErr, state.ErrNotFound) {
			return plan, api.ErrCapacity("could not inspect target environment deployments")
		}
		if targetErr == nil {
			plan.Targets[app.Slug] = target
		}
		if sourceErr == nil {
			plan.Sources[app.Slug] = source
		}
		if plan.ReleaseGraphMode && plan.FromReleaseSet == nil {
			fallback, reason, routeErr := projectEnvironmentPromotionFallbackRoute(ctx, s.store, app, fromEnvironment)
			if routeErr != nil {
				return plan, api.ErrCapacity("could not inspect source environment routes")
			}
			if reason != "" {
				blockingReasons = append(blockingReasons, reason)
			} else if fallback.ID == "" {
				blockingReasons = append(blockingReasons, fmt.Sprintf(
					"workload %q has no 100%% weighted source route in %s; publish a source release set first",
					app.Slug, fromEnvironment))
			}
		}
		if plan.ReleaseGraphMode && plan.ToReleaseSet == nil {
			fallback, reason, routeErr := projectEnvironmentPromotionFallbackRoute(ctx, s.store, app, toEnvironment)
			if routeErr != nil {
				return plan, api.ErrCapacity("could not inspect target environment routes")
			}
			if reason != "" {
				blockingReasons = append(blockingReasons, reason)
			} else if fallback.ID != "" {
				plan.FallbackTargetMembers = append(plan.FallbackTargetMembers,
					state.ProjectReleaseMember{AppID: app.ID, DeploymentID: fallback.ID})
			}
		}
		if !plan.ReleaseGraphMode {
			reason, err := promotionapi.DirectTargetBlock(ctx, s.store, app, toEnvironment)
			if err != nil {
				return plan, api.ErrCapacity("could not inspect target environment routes")
			}
			if reason != "" {
				blockingReasons = append(blockingReasons, reason)
			}
		}
		if targetErr == nil {
			reason, err := promotionapi.UnfinishedPromotionBlock(ctx, s.store, acct.ID, project.Slug, toEnvironment, target)
			if err != nil {
				return plan, api.ErrCapacity("could not inspect an earlier environment promotion")
			}
			if reason != "" && !slices.Contains(blockingReasons, reason) {
				blockingReasons = append(blockingReasons, reason)
			}
		}
		change := projectEnvironmentPromotionChange(app, source, sourceErr == nil, target, targetErr == nil)
		if syncConfig && sourceErr == nil {
			change, err = s.promotionWorkloadConfigChange(ctx, app, source, toEnvironment, change, plan.ReleaseConfiguration != nil, promotionResolvedConfigHash(plan) != "")
			if err != nil {
				return plan, api.ErrCapacity("could not capture promotion workload settings")
			}
		}
		if change.Kind == "source_missing" {
			blockingReasons = append(blockingReasons,
				fmt.Sprintf("workload %q has no live deployment in %s", app.Slug, fromEnvironment))
		}
		changes = append(changes, promotionapi.ApplySnapshotChange(plan.ReleaseConfiguration, change))
	}

	if to.Protected && plan.FromReleaseSet != nil {
		plan.QualificationRequired = true
		qualificationStore, ok := s.store.(state.ProjectEnvironmentQualificationStore)
		if !ok {
			return plan, api.ErrCapacity("environment qualification storage is unavailable")
		}
		qualification, qualificationErr := qualificationStore.LatestProjectEnvironmentQualification(
			ctx, acct.ID, project.ID, fromEnvironment, plan.FromReleaseSet.ID)
		switch {
		case errors.Is(qualificationErr, state.ErrNotFound):
			blockingReasons = append(blockingReasons,
				"source release set has no qualification; record passing health and smoke checks before promoting to a protected environment")
		case qualificationErr != nil:
			return plan, api.ErrCapacity("could not inspect source environment qualification")
		default:
			plan.Qualification = &qualification
			if qualification.Status != "passed" {
				blockingReasons = append(blockingReasons, "latest source release qualification did not pass")
			}
			if !timeNow().UTC().Before(qualification.ExpiresAt) {
				blockingReasons = append(blockingReasons, "source release qualification expired; rerun health and smoke checks")
			}
			if qualification.ConfigurationVersion != fromConfig.Version || qualification.ConfigurationHash != configHashOrEmpty(fromConfig) {
				blockingReasons = append(blockingReasons, "source environment configuration changed after qualification; rerun health and smoke checks")
			}
			currentSecretRevisionHashes, err := projectEnvironmentSecretRevisionHashes(ctx, s.store, acct.ID, fromEnvironment, plan.FromReleaseSet, plan.Apps)
			if err != nil {
				return plan, api.ErrCapacity("could not inspect source environment secret revisions")
			}
			if !sameProjectEnvironmentSecretRevisionHashes(qualification.SecretRevisionHashes, currentSecretRevisionHashes) {
				blockingReasons = append(blockingReasons, "source environment secret revisions changed after qualification; rerun health and smoke checks")
			}
			workloadStore, ok := s.store.(state.ProjectEnvironmentWorkloadQualificationStore)
			if !ok {
				return plan, api.ErrCapacity("workload configuration fingerprint storage is unavailable")
			}
			workloadHashes, scoped, err := workloadStore.ProjectEnvironmentWorkloadConfigHashes(ctx, acct.ID, project.ID, fromEnvironment, plan.FromReleaseSet.ID)
			if errors.Is(err, state.ErrConflict) || (err == nil && (scoped || len(qualification.WorkloadConfigHashes) != 0) &&
				!sameProjectEnvironmentSecretRevisionHashes(qualification.WorkloadConfigHashes, workloadHashes)) {
				blockingReasons = append(blockingReasons, "source workload settings changed after qualification, or feature flags have a new revision; rerun health and smoke checks")
			} else if err != nil {
				return plan, api.ErrCapacity("could not inspect source workload settings")
			}
		}
	}
	if len(verify) > 0 && verify[0] {
		if problem := s.preparePromotionHealthPlan(ctx, acct.ID, &plan); problem != nil {
			blockingReasons = append(blockingReasons, problem.Detail)
		}
	}
	qualificationID := projectEnvironmentPromotionQualificationID(plan.Qualification)

	promotionHash, err := projectEnvironmentPromotionHash(project.Slug, from.Slug, to.Slug, configDiff, syncConfig,
		fromReleaseSet.ID, toReleaseSet.ID, qualificationID, changes, plan.SourceFeatureFlagsHash, plan.TargetFeatureFlagsHash)
	if err != nil {
		return plan, api.ErrInternal("could not create promotion identity")
	}
	promotionHash, err = promotionapi.HealthHash(promotionHash, plan.HealthPolicy)
	if err != nil {
		return plan, api.ErrInternal("could not bind promotion health policy")
	}
	plan.PromotionHashWithoutBackupPolicy = promotionHash
	promotionHash = promotionapi.BackupPolicyHash(promotionHash, to.ID, to.PromotionBackupPolicyRevision)
	promotionToken, err := projectEnvironmentPromotionToken(acct.ID, project.ID, project.Slug,
		from.Slug, to.Slug, configDiff.FromHash, configDiff.ToHash,
		fromReleaseSet.ID, toReleaseSet.ID, qualificationID, syncConfig, promotionHash, len(verify) > 0 && verify[0], plan.Migrate, plan.Workers)
	if err != nil {
		return plan, api.ErrInternal("could not create promotion token")
	}
	if to.PromotionBackupPolicyRevision != 0 {
		promotionToken, err = promotionapi.TokenWithBackupPolicy(promotionToken, to.PromotionBackupPolicyRevision)
		if err != nil {
			return plan, api.ErrInternal("could not bind the promotion backup policy")
		}
	}
	if len(secrets) > 0 {
		promotionToken, err = promotionapi.TokenWithSecrets(promotionToken, secrets)
		if err != nil {
			return plan, api.ErrInternal("could not bind promotion secret references")
		}
	}
	plan.Preview = api.ProjectEnvironmentPromotionPreviewResponse{
		Secrets:               promotionSecretDescriptor(plan),
		Health:                plan.HealthPolicy,
		PromotionBackupPolicy: projectEnvironmentBackupPolicy(to),
		DestinationConfigHash: promotionResolvedConfigHash(plan),
		ProjectSlug:           project.Slug, FromEnvironment: from.Slug, ToEnvironment: to.Slug,
		SyncConfig:             syncConfig,
		ToEnvironmentProtected: to.Protected, ApprovalRequired: to.Protected,
		CanPromote: len(blockingReasons) == 0, BlockingReasons: blockingReasons,
		ConfigDiff: configDiff, Changes: changes,
		FromReleaseSet:   projectEnvironmentPromotionReleaseSetResponse(plan.FromReleaseSet),
		ToReleaseSet:     projectEnvironmentPromotionReleaseSetResponse(plan.ToReleaseSet),
		ReleaseGraphMode: plan.ReleaseGraphMode, ReleaseTTLSeconds: plan.ReleaseTTLSeconds,
		QualificationRequired: plan.QualificationRequired,
		Qualification:         projectEnvironmentQualificationResponsePtr(plan.Qualification),
		PromotionHash:         promotionHash, PromotionToken: promotionToken,
	}
	if plan.HealthPolicy == nil {
		plan.Preview.SkippedReleaseCommands = promotionapi.SkippedReleaseCommands(plan.Preview.Changes, plan.Sources)
	}
	return plan, nil
}

func (s *server) activeProjectEnvironmentReleaseSet(ctx context.Context, accountID, projectID, environment string) (state.ProjectReleaseSet, *api.Problem) {
	reader, ok := s.store.(state.ProjectReleaseSetReader)
	if !ok {
		return state.ProjectReleaseSet{}, api.ErrCapacity("project release inventory is unavailable")
	}
	release, err := reader.ActiveProjectReleaseSet(ctx, accountID, projectID, environment)
	if errors.Is(err, state.ErrNotFound) {
		return state.ProjectReleaseSet{}, nil
	}
	if err != nil {
		return state.ProjectReleaseSet{}, api.ErrCapacity("could not inspect project release graph")
	}
	return release, nil
}

func projectEnvironmentPromotionReleaseSetResponse(release *state.ProjectReleaseSet) *api.ProjectReleaseSetResponse {
	if release == nil {
		return nil
	}
	response := projectReleaseSetResponse(*release)
	return &response
}

func projectEnvironmentPromotionSelectedDeployment(ctx context.Context, store state.Store, app state.App, environment string, release *state.ProjectReleaseSet) (state.Deployment, error) {
	return promotionapi.SelectedDeployment(ctx, store, app, environment, release)
}

func projectEnvironmentSecretRevisionHashes(ctx context.Context, store state.Store, accountID, environment string, release *state.ProjectReleaseSet, apps map[string]state.App) (map[string]string, error) {
	if release == nil {
		return nil, state.ErrNotFound
	}
	appsByID := make(map[string]state.App, len(apps))
	for _, app := range apps {
		appsByID[app.ID] = app
	}
	hashes := make(map[string]string, len(release.Members))
	for _, member := range release.Members {
		app, ok := appsByID[member.AppID]
		if !ok || app.AccountID != accountID {
			return nil, state.ErrConflict
		}
		secrets, err := store.ListAppSecretsInScope(ctx, accountID, app.ID, environment)
		if err != nil {
			return nil, err
		}
		revisions := make([]api.ProjectEnvironmentSecretRevision, 0, len(secrets))
		for _, secret := range secrets {
			managedBy, bindingID := projectEnvironmentSecretOwner(secret)
			revisions = append(revisions, api.ProjectEnvironmentSecretRevision{
				Key: secret.Key, Version: secret.SecretVersion, ManagedBy: managedBy,
				BindingID: bindingID, CredentialGeneration: secret.ManagedCredentialGeneration,
			})
		}
		hash, err := api.ProjectEnvironmentSecretRevisionHash(revisions)
		if err != nil {
			return nil, err
		}
		hashes[app.Slug] = hash
	}
	// ADR-1139: qualifications record the environment's shared secrets too.
	if secrets, ok := store.(state.ProjectSharedSecretRevisionReader); ok {
		shared, err := secrets.ProjectEnvironmentSharedSecretRevision(ctx, accountID, release.ProjectID, environment)
		if err != nil {
			return nil, err
		}
		return shared.WithWorkloads(hashes), nil
	}
	return hashes, nil
}

func sameProjectEnvironmentSecretRevisionHashes(left, right map[string]string) bool {
	return maps.Equal(left, right)
}

func (s *server) buildProjectEnvironmentPromotionResumePlan(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload) (projectEnvironmentPromotionPlan, *api.Problem) {
	plan := projectEnvironmentPromotionPlan{
		ProjectID: promotion.ProjectID, Apps: make(map[string]state.App),
		Sources: make(map[string]state.Deployment), Targets: make(map[string]state.Deployment),
		ReleaseGraphMode: promotion.ReleaseGraphMode, ReleaseTTLSeconds: promotion.ReleaseTTLSeconds,
		SyncConfig: promotion.SyncConfig,
	}
	project, to, toConfig, problem := s.loadProjectEnvironmentConfig(ctx, acct, promotion.ProjectSlug, promotion.ToEnvironment)
	if problem != nil {
		return plan, problem
	}
	if project.ID != promotion.ProjectID {
		return plan, promotionResumeConflict("project identity changed; start a new promotion")
	}
	plan.TargetEnvironment = to
	if evidence := promotion.SchemaEvidence; evidence != nil {
		if evidence.Manifest.EnvironmentID != to.ID {
			return plan, promotionResumeConflict("the schema manifest identifies a different destination environment")
		}
		plan.SchemaManifest = &evidence.Manifest
	}
	if e := promotion.WriterEvidence; e != nil && e.EnvironmentID != to.ID {
		return plan, promotionResumeConflict("the writer evidence identifies a different destination environment")
	}
	plan.WriterBinding = storedPromotionWriter(promotion.WriterEvidence)
	_, from, fromConfig, problem := s.loadProjectEnvironmentConfig(ctx, acct, promotion.ProjectSlug, promotion.FromEnvironment)
	if problem != nil {
		return plan, problem
	}
	plan.SourceConfig, plan.TargetConfig = fromConfig, toConfig
	if promotion.SyncConfig {
		if store, ok := s.store.(state.ProjectEnvironmentPromotionReleaseConfigurationStore); ok {
			view, err := store.ProjectEnvironmentPromotionReleaseConfiguration(ctx, acct.ID, promotion.ID)
			if err != nil {
				return plan, promotionResumeConflict("the saved release configuration is unavailable; inspect the promotion")
			}
			plan.ReleaseConfiguration = view
		}
	}
	configChanges, err := projectEnvironmentConfigDiff(fromConfig.Values, toConfig.Values)
	if err != nil {
		return plan, api.ErrInternal("could not compare environment configurations")
	}
	configDiff := api.ProjectEnvironmentConfigDiffResponse{
		ProjectSlug: project.Slug, FromEnvironment: from.Slug, ToEnvironment: to.Slug,
		FromVersion: fromConfig.Version, ToVersion: toConfig.Version,
		FromHash: configHashOrEmpty(fromConfig), ToHash: configHashOrEmpty(toConfig), Changes: configChanges,
	}
	reader, ok := s.store.(state.ProjectReleaseSetReader)
	if !ok && promotion.ReleaseGraphMode {
		return plan, api.ErrCapacity("project release inventory is unavailable")
	}
	if promotion.SourceReleaseSetID != "" {
		release, err := reader.ProjectReleaseSetByID(ctx, acct.ID, project.ID, from.Slug, promotion.SourceReleaseSetID)
		if err != nil {
			return plan, promotionResumeConflict("source release graph is no longer available; start a new promotion")
		}
		plan.FromReleaseSet = &release
	}
	if promotion.PreviousTargetReleaseSetID != "" {
		release, err := reader.ProjectReleaseSetByID(ctx, acct.ID, project.ID, to.Slug, promotion.PreviousTargetReleaseSetID)
		if err != nil {
			return plan, promotionResumeConflict("previous target release graph is no longer available; inspect the promotion")
		}
		plan.ToReleaseSet = &release
	}
	apps, err := s.store.AppsForProject(ctx, acct.ID, project.ID)
	if err != nil {
		return plan, api.ErrCapacity("could not list project workloads")
	}
	apps, err = promotionapi.Membership(ctx, s.store, acct.ID, project.ID, from.Slug, to.Slug, apps)
	if err != nil {
		return plan, api.ErrCapacity("could not inspect promotion environment membership")
	}
	sort.Slice(apps, func(i, j int) bool { return apps[i].Slug < apps[j].Slug })
	workloadBySlug := make(map[string]state.ProjectEnvironmentPromotionWorkload, len(workloads))
	for _, workload := range workloads {
		if _, exists := workloadBySlug[workload.WorkloadSlug]; exists {
			return plan, promotionResumeConflict("promotion has duplicate workload checkpoints")
		}
		workloadBySlug[workload.WorkloadSlug] = workload
	}
	if len(workloadBySlug) != len(apps) {
		return plan, promotionResumeConflict("project workloads changed after the promotion started")
	}
	changes := make([]api.ProjectEnvironmentPromotionChange, 0, len(apps))
	for _, app := range apps {
		workload, exists := workloadBySlug[app.Slug]
		if !exists {
			return plan, promotionResumeConflict("project workloads changed after the promotion started")
		}
		plan.Apps[app.Slug] = app
		source, err := s.store.DeploymentByID(ctx, workload.SourceDeploymentID)
		if err != nil || source.AppID != app.ID || source.Scope != from.Slug {
			return plan, promotionResumeConflict("a source deployment is no longer available; inspect the promotion")
		}
		plan.Sources[app.Slug] = source
		var previousTarget state.Deployment
		hasPreviousTarget := workload.PreviousTargetDeploymentID != ""
		if hasPreviousTarget {
			previousTarget, err = s.store.DeploymentByID(ctx, workload.PreviousTargetDeploymentID)
			if err != nil || previousTarget.AppID != app.ID || previousTarget.Scope != to.Slug {
				return plan, promotionResumeConflict("a previous target deployment is no longer available; inspect the promotion")
			}
		}
		if hasPreviousTarget {
			plan.Targets[app.Slug] = previousTarget
		}
		if promotion.ReleaseGraphMode {
			if staged, found, err := projectEnvironmentPromotionDeployment(ctx, s.store, app.ID, to.Slug, promotion.ID); err != nil {
				return plan, api.ErrCapacity("could not inspect environment promotion checkpoint")
			} else if found {
				if !sameProjectEnvironmentPromotionArtifact(source, staged) {
					return plan, promotionResumeConflict("a staged deployment no longer matches the source release")
				}
				plan.Targets[app.Slug] = staged
				if workload.Status == "promoted" && workload.TargetDeploymentID != staged.ID {
					return plan, promotionResumeConflict("a staged workload checkpoint changed; inspect the promotion")
				}
			} else if workload.Status == "promoted" {
				return plan, promotionResumeConflict("a promoted workload deployment is no longer available")
			}
		}
		change := projectEnvironmentPromotionChange(app, source, true, previousTarget, hasPreviousTarget)
		if promotion.SyncConfig {
			change, err = s.promotionWorkloadConfigChange(ctx, app, source, to.Slug, change, plan.ReleaseConfiguration != nil, promotionResolvedConfigHash(plan) != "")
			if err != nil {
				return plan, api.ErrCapacity("could not inspect captured promotion workload settings")
			}
			if store, ok := s.store.(state.ProjectEnvironmentPromotionWorkloadSpecStore); ok {
				capture, captureErr := store.ProjectEnvironmentPromotionWorkloadSpec(ctx, acct.ID, promotion.ID, app.ID)
				if captureErr == nil {
					change.TargetWorkloadConfigHash = capture.PreviousHash
					if change.Kind == "unchanged" && change.PromotedWorkloadConfigHash != capture.PreviousHash {
						change.Kind = "update"
					}
				} else if !errors.Is(captureErr, state.ErrNotFound) {
					return plan, api.ErrCapacity("could not inspect promotion configuration checkpoint")
				}
			}
		}
		changes = append(changes, promotionapi.ApplySnapshotChange(plan.ReleaseConfiguration, change))
		if plan.ReleaseGraphMode && plan.ToReleaseSet == nil && workload.PreviousTargetTrafficPercent == 100 {
			plan.FallbackTargetMembers = append(plan.FallbackTargetMembers,
				state.ProjectReleaseMember{AppID: app.ID, DeploymentID: workload.PreviousTargetDeploymentID})
		}
	}
	if healthStore, ok := s.store.(state.ProjectPromotionHealthStore); ok {
		health, err := healthStore.ProjectEnvironmentPromotionHealth(ctx, acct.ID, promotion.ID)
		if err != nil {
			return plan, api.ErrCapacity("could not load promotion health policy")
		}
		if health != nil {
			plan.HealthPolicy = &health.Policy
			plan.Migrate = health.Policy.Migration != nil
			plan.Workers = len(api.ProjectPromotionWorkers(&health.Policy)) > 0
		}
	}
	identityConfigDiff := configDiff
	if problem := s.resumePromotionFeatureFlagIdentities(ctx, &plan, promotion, from, to); problem != nil {
		return plan, problem
	}
	if promotion.SyncConfig && promotion.TargetConfigVersion != 0 {
		identityConfigDiff.ToHash = promotion.PreviousTargetConfigHash
	}
	promotionHash, err := projectEnvironmentPromotionHash(project.Slug, from.Slug, to.Slug, identityConfigDiff, promotion.SyncConfig,
		promotion.SourceReleaseSetID, promotion.PreviousTargetReleaseSetID, promotion.SourceQualificationID, changes, plan.SourceFeatureFlagsHash, plan.TargetFeatureFlagsHash)
	if err != nil {
		return plan, api.ErrInternal("could not recreate promotion identity")
	}
	promotionHash, err = promotionapi.HealthHash(promotionHash, plan.HealthPolicy)
	if err != nil {
		return plan, api.ErrInternal("could not recreate promotion health identity")
	}
	if evidence := promotion.SchemaEvidence; evidence != nil {
		promotionHash = promotionapi.BackupPolicyHash(promotionHash, to.ID, evidence.BackupPolicyRevision)
		promotionHash = promotionapi.SchemaHash(promotionHash, &evidence.Manifest)
	} else if e := promotion.WriterEvidence; e != nil {
		promotionHash = promotionapi.BackupPolicyHash(promotionHash, to.ID, e.BackupPolicyRevision)
	}
	promotionHash = promotionapi.WriterHash(promotionHash, plan.WriterBinding)
	if promotionHash != promotion.PromotionHash {
		return plan, promotionResumeConflict("the original promotion snapshot no longer matches; inspect the promotion")
	}
	plan.Preview = api.ProjectEnvironmentPromotionPreviewResponse{
		Health:                plan.HealthPolicy,
		DestinationConfigHash: promotionResolvedConfigHash(plan),
		ProjectSlug:           project.Slug, FromEnvironment: from.Slug, ToEnvironment: to.Slug,
		SyncConfig:             promotion.SyncConfig,
		ToEnvironmentProtected: to.Protected, ApprovalRequired: to.Protected, CanPromote: true,
		ConfigDiff: configDiff, Changes: changes,
		FromReleaseSet:   projectEnvironmentPromotionReleaseSetResponse(plan.FromReleaseSet),
		ToReleaseSet:     projectEnvironmentPromotionReleaseSetResponse(plan.ToReleaseSet),
		ReleaseGraphMode: plan.ReleaseGraphMode, ReleaseTTLSeconds: plan.ReleaseTTLSeconds,
		QualificationRequired: promotion.SourceQualificationID != "",
		PromotionHash:         promotionHash,
	}
	return plan, nil
}

func promotionResumeConflict(detail string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
		"Promotion snapshot is stale", detail)
}

func projectEnvironmentPromotionFallbackRoute(ctx context.Context, store state.Store, app state.App, environment string) (state.Deployment, string, error) {
	deployments, err := store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return state.Deployment{}, "", err
	}
	var weighted []state.Deployment
	for _, deployment := range deployments {
		if deployment.Scope == environment && deployment.Status == state.DeployLive && deployment.TrafficPercent > 0 {
			weighted = append(weighted, deployment)
		}
	}
	if len(weighted) == 0 {
		return state.Deployment{}, "", nil
	}
	if len(weighted) != 1 || weighted[0].TrafficPercent != 100 {
		return state.Deployment{}, fmt.Sprintf(
			"workload %q has a split weighted route in %s; graph promotion requires a single 100%% fallback route",
			app.Slug, environment), nil
	}
	return weighted[0], "", nil
}

func (s *server) promoteProjectEnvironment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	attemptCtx, problem := promotionapi.EnvironmentAttempt(r.Context(), r.Header)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	attemptCtx, cancel := promotionapi.DetachRequest(attemptCtx)
	defer cancel()
	projectSlug := r.PathValue("slug")
	toEnvironment := strings.TrimSpace(r.PathValue("environment"))
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 255 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Idempotency-Key required", "environment promotions require an Idempotency-Key of 1..255 characters"))
		return
	}
	var req api.PromoteProjectEnvironmentRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	fromEnvironment := strings.TrimSpace(req.FromEnvironment)
	promotionToken := strings.TrimSpace(req.PromotionToken)
	if promotionToken == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Promotion token required", "promotion_token is required"))
		return
	}
	wire, err := decodeProjectEnvironmentPromotionToken(promotionToken)
	if err != nil || wire.AccountID != acct.ID || wire.ProjectSlug != projectSlug || wire.FromEnvironment != fromEnvironment || wire.ToEnvironment != toEnvironment {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
			"Promotion token does not match", "preview the exact source and target environments again"))
		return
	}
	idempotencyKey = promotionapi.EnvironmentIdempotencyKey(projectaccess.IdempotencyKey(r, idempotencyKey))
	existing, existingWorkloads, lookupErr := s.store.ProjectEnvironmentPromotionByIdempotencyKey(attemptCtx, acct.ID, projectSlug, idempotencyKey)
	if lookupErr != nil && !errors.Is(lookupErr, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not load environment promotion"))
		return
	}
	if lookupErr == nil {
		if existing.ProjectID != wire.ProjectID || existing.FromEnvironment != fromEnvironment ||
			existing.ToEnvironment != toEnvironment || existing.PromotionHash != wire.PromotionHash ||
			!matchesStoredPromotionSchema(wire.PostgresSchema, existing.SchemaEvidence) ||
			!matchesStoredPromotionWriter(wire.PostgresWriter, existing.WriterEvidence) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Idempotency-Key already used", "use a new key for a different environment promotion"))
			return
		}
		if problem := promotionapi.EnvironmentExistingAttemptProblem(attemptCtx, s.store, existing); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if problem := promotionapi.RolledBackProblem(existing); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if existing.Status == "succeeded" {
			writeJSON(w, http.StatusOK, projectEnvironmentPromotionResponse(existing, existingWorkloads))
			return
		}
		var plan projectEnvironmentPromotionPlan
		var problem *api.Problem
		if existing.ReleaseGraphMode {
			plan, problem = s.buildProjectEnvironmentPromotionResumePlan(attemptCtx, acct, existing, existingWorkloads)
		} else {
			plan, problem = s.buildDirectPromotionResumePlan(attemptCtx, acct, wire, existing, existingWorkloads)
		}
		if problem == nil {
			problem = validateProjectEnvironmentPromotionResume(wire, existing, existingWorkloads, plan)
		}
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		response, problem := s.dispatchProjectEnvironmentPromotion(attemptCtx, acct, existing, existingWorkloads, plan)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		writeJSON(w, promotionResponseHTTPStatus(response), response)
		return
	}
	// Spec §4.7: past_due blocks deploys, and a promotion creates new
	// live deployments in the target environment. Resuming a promotion
	// admitted while the account was active (above) stays allowed so a
	// half-applied release graph can still converge.
	if !acct.MayDeploy() {
		api.WriteProblem(w, acct.DeployBlockedProblem())
		return
	}
	if problem := validatePromotionSecretAccess(r, wire.ReleaseSecrets); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	plan, problem := s.buildProjectEnvironmentPromotionSecretPlan(attemptCtx, acct, projectSlug, fromEnvironment, toEnvironment, wire.SyncConfig, wire.ReleaseSecrets, wire.Verify, wire.Migrate, wire.Workers)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if wire.BackupPolicyRevision != plan.TargetEnvironment.PromotionBackupPolicyRevision {
		api.WriteProblem(w, promotionBackupPolicyChanged())
		return
	}
	if problem := bindPromotionPostgresSchema(&plan, wire.PostgresSchema); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := bindPromotionPostgresWriter(&plan, wire.PostgresWriter); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if wire.Workers != plan.Workers || wire.Migrate != plan.Migrate || wire.ProjectID != plan.ProjectID || wire.SyncConfig != plan.SyncConfig || wire.FromConfigHash != plan.Preview.ConfigDiff.FromHash ||
		wire.ToConfigHash != plan.Preview.ConfigDiff.ToHash ||
		wire.FromReleaseSetID != projectEnvironmentPromotionReleaseSetID(plan.FromReleaseSet) ||
		wire.ToReleaseSetID != projectEnvironmentPromotionReleaseSetID(plan.ToReleaseSet) ||
		wire.SourceQualificationID != projectEnvironmentPromotionQualificationID(plan.Qualification) ||
		wire.PromotionHash != plan.Preview.PromotionHash {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
			"Promotion preview is stale", "the live releases or environment configuration changed; preview again"))
		return
	}
	if !plan.Preview.CanPromote {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Promotion is blocked", strings.Join(plan.Preview.BlockingReasons, "; ")))
		return
	}
	if problem := projectEnvironmentPromotionExecutionProblem(plan); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.revalidateProjectEnvironmentPromotionPlan(attemptCtx, acct, projectSlug, fromEnvironment, toEnvironment, plan); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := promotionapi.ReleaseCommandProblem(plan.Preview.SkippedReleaseCommands, req.SkipReleaseCommand); problem != nil {
		httpkit.SkipIdempotentReplay(w)
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.promotionFreezeProblem(r, acct, plan, toEnvironment, req.OverrideFreeze); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.promotionApprovalProblem(attemptCtx, plan, toEnvironment); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if plan.Preview.ApprovalRequired {
		approvalToken := strings.TrimSpace(req.ApprovalToken)
		if approvalToken == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalRequired,
				"Protected environment approval required", "approve this exact promotion before executing it"))
			return
		}
		// The approval stands in for each app's own release approval policy,
		// so it is held to it: who approved, against who promotes.
		approval, err := s.store.ProjectEnvironmentApprovalByToken(attemptCtx, acct.ID, projectSlug, toEnvironment,
			hashProjectEnvironmentApprovalMaterial(promotionToken), hashProjectEnvironmentApprovalMaterial(approvalToken))
		switch {
		case errors.Is(err, state.ErrNotFound):
			// Admission below refuses an approval that does not exist.
		case err != nil:
			api.WriteProblem(w, api.ErrCapacity("could not load environment approval"))
			return
		default:
			if problem := s.protectedPromotionApprovalProblem(attemptCtx, plan, toEnvironment, approval.ApprovedByAccountID, actorAccount(r, acct).ID); problem != nil {
				api.WriteProblem(w, problem)
				return
			}
		}

	}
	promotionRecord := state.ProjectEnvironmentPromotion{
		ReleaseSecrets: plan.ReleaseSecrets,
		Migrate:        plan.Migrate, Workers: plan.Workers,
		HealthPolicy: plan.HealthPolicy,
		AccountID:    acct.ID, ProjectID: plan.ProjectID, ProjectSlug: projectSlug,
		FromEnvironment: fromEnvironment, ToEnvironment: toEnvironment,
		PromotionHash: plan.Preview.PromotionHash, IdempotencyKey: idempotencyKey, Status: "running",
		VerificationStatus: "pending", ReleaseGraphMode: plan.ReleaseGraphMode,
		SourceReleaseSetID:         projectEnvironmentPromotionReleaseSetID(plan.FromReleaseSet),
		SourceQualificationID:      projectEnvironmentPromotionQualificationID(plan.Qualification),
		PreviousTargetReleaseSetID: projectEnvironmentPromotionReleaseSetID(plan.ToReleaseSet),
		ReleaseTTLSeconds:          plan.ReleaseTTLSeconds,
		SyncConfig:                 plan.SyncConfig,
	}
	if plan.Preview.ApprovalRequired {
		promotionRecord.Approval = &state.PromotionApprovalIntent{PlanTokenHash: hashProjectEnvironmentApprovalMaterial(promotionToken), ApprovalTokenHash: hashProjectEnvironmentApprovalMaterial(strings.TrimSpace(req.ApprovalToken))}
	}
	if plan.SyncConfig {
		promotionRecord.SourceConfigHash = plan.Preview.ConfigDiff.FromHash
		if plan.ReleaseConfiguration != nil {
			promotionRecord.ReleaseConfigurationHash = plan.ReleaseConfiguration.Hash
			promotionRecord.ResolveServiceBindings = plan.ReleaseConfiguration.DestinationConfigHash != ""
		}
		promotionRecord.PreviousTargetConfigHash = plan.Preview.ConfigDiff.ToHash
		promotionRecord.SourceConfigSnapshot = projectEnvironmentConfigSnapshot(plan.SourceConfig)
		promotionRecord.PreviousTargetConfigSnapshot = projectEnvironmentConfigSnapshot(plan.TargetConfig)
		promotionRecord.SourceFeatureFlagsHash = plan.SourceFeatureFlagsHash
		promotionRecord.PreviousTargetFeatureFlagsHash = plan.TargetFeatureFlagsHash
	}
	if problem := promotionapi.RolloutProblem(s.promotionRollout, acct.ID, plan.ProjectID, plan.HealthPolicy, plan.ReleaseConfiguration); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if plan.SchemaManifest != nil {
		check := s.observePromotionPostgresSchema(r.WithContext(attemptCtx), acct, &plan, *plan.SchemaManifest)
		if !check.Verdict.Matches(*plan.SchemaManifest) {
			// Pre-admission refusals keep the original key and approval usable.
			httpkit.SkipIdempotentReplay(w)
			if !s.canReadPromotionPostgres(r) {
				check.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
			}
			api.WriteProblem(w, promotionSchemaAdmissionProblem(check))
			return
		}
		promotionRecord.SchemaEvidence = &state.ProjectPromotionSchemaEvidence{
			Manifest: *plan.SchemaManifest, Receipt: api.ProjectPromotionPostgresSchemaReceipt{Admission: check},
			BackupPolicyRevision: wire.BackupPolicyRevision,
		}
	}
	if plan.WriterBinding != nil {
		check := s.observeAdmissionWriter(r.WithContext(attemptCtx), acct, &plan)
		if !check.Verdict.Matches(plan.WriterBinding.Evidence) || check.Verdict.WriterRunID != plan.WriterBinding.RunID {
			httpkit.SkipIdempotentReplay(w)
			api.WriteProblem(w, promotionWriterAdmissionProblem(check))
			return
		}
		promotionRecord.WriterEvidence = &state.ProjectPromotionWriterEvidence{
			Receipt:       api.ProjectPromotionPostgresWriterReceipt{Admission: check},
			EnvironmentID: plan.TargetEnvironment.ID, BackupPolicyRevision: wire.BackupPolicyRevision,
		}
	}
	attemptCtx = s.withPromotionBackupAdmission(attemptCtx, r, acct, plan)
	promotion, workloads, err := s.store.CreateProjectEnvironmentPromotion(attemptCtx, promotionRecord,
		projectEnvironmentPromotionWorkloads(plan))
	if err != nil {
		if problem := promotionBackupAdmissionProblem(err); problem != nil {
			// This refusal precedes admission. Re-evaluate on the same key
			// and keep authorization-specific details out of transport replay.
			httpkit.SkipIdempotentReplay(w)
			api.WriteProblem(w, problem)
			return
		}
		if problem := promotionapi.EnvironmentAttemptProblem(err); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if errors.Is(err, state.ErrProjectEnvironmentPromotionRunning) {
			httpkit.SkipIdempotentReplay(w)
			api.WriteProblem(w, promotionapi.AlreadyRunningProblem(toEnvironment))
			return
		}
		if promotionapi.WriteAdmissionError(w, err) {
			return
		}
		if !errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.ErrCapacity("could not create environment promotion"))
			return
		}
		promotion, workloads, err = s.store.ProjectEnvironmentPromotionByIdempotencyKey(attemptCtx, acct.ID, projectSlug, idempotencyKey)
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, promotionResumeConflict("environment configuration or feature flags changed during promotion creation; preview again"))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load environment promotion"))
			return
		}
		if promotion.ProjectID != wire.ProjectID || promotion.FromEnvironment != fromEnvironment ||
			promotion.ToEnvironment != toEnvironment || promotion.PromotionHash != wire.PromotionHash ||
			!matchesStoredPromotionSchema(wire.PostgresSchema, promotion.SchemaEvidence) ||
			!matchesStoredPromotionWriter(wire.PostgresWriter, promotion.WriterEvidence) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Idempotency-Key already used", "use a new key for a different environment promotion"))
			return
		}
		if problem := promotionapi.EnvironmentExistingAttemptProblem(attemptCtx, s.store, promotion); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if promotion.Status == "succeeded" {
			writeJSON(w, http.StatusOK, projectEnvironmentPromotionResponse(promotion, workloads))
			return
		}
		if promotion.ReleaseGraphMode {
			plan, problem = s.buildProjectEnvironmentPromotionResumePlan(attemptCtx, acct, promotion, workloads)
		} else {
			plan, problem = s.buildDirectPromotionResumePlan(attemptCtx, acct, wire, promotion, workloads)
		}
		if problem == nil {
			problem = validateProjectEnvironmentPromotionResume(wire, promotion, workloads, plan)
		}
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	promotionapi.RecordAdmissionApproval(attemptCtx, s.audit, promotion.ConsumedApproval)
	response, problem := s.dispatchProjectEnvironmentPromotion(attemptCtx, acct, promotion, workloads, plan)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, promotionResponseHTTPStatus(response), response)
}

func (s *server) getProjectEnvironmentPromotionStatus(w http.ResponseWriter, r *http.Request, acct state.Account) {
	promotion, workloads, err := s.store.ProjectEnvironmentPromotionByID(r.Context(), acct.ID, r.PathValue("slug"), r.PathValue("environment"), r.PathValue("promotion"))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment promotion not found", "no promotion exists with that id"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not load environment promotion"))
		return
	}
	response := projectEnvironmentPromotionStatusResponse(promotion, workloads)
	response.PostgresQueryCapture = s.readPostgresPromotionCapture(r, acct, promotion.ID)
	canReadPostgres := s.canReadPromotionPostgres(r)
	if evidence := promotion.SchemaEvidence; evidence != nil {
		receipt := evidence.Receipt
		if !canReadPostgres {
			receipt.Admission.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
			if receipt.Dispatch != nil {
				dispatch := *receipt.Dispatch
				dispatch.Verdict.Databases = []api.ProjectPromotionPostgresSchemaRow{}
				receipt.Dispatch = &dispatch
			}
		}
		response.SchemaReceipt = &receipt
	}
	if canReadPostgres && promotion.WriterEvidence != nil {
		response.WriterReceipt = &promotion.WriterEvidence.Receipt
	}
	if healthStore, ok := s.store.(state.ProjectPromotionHealthStore); ok {
		health, err := healthStore.ProjectEnvironmentPromotionHealth(r.Context(), acct.ID, promotion.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load promotion health"))
			return
		}
		response.Health = health
	}
	w.Header().Set("Cache-Control", "no-store")
	if reader, ok := s.store.(state.ProjectEnvironmentPromotionBackupReceiptReader); ok && canReadPostgres {
		receipt, err := reader.ProjectEnvironmentPromotionBackupReceipt(r.Context(), acct.ID, promotion.ProjectID, promotion.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("could not load promotion backup evidence"))
			return
		}
		if receipt != nil {
			grant, _ := projectaccess.From(r.Context())
			for i := range receipt.Databases {
				row := &receipt.Databases[i]
				row.Action = row.ReadOnlyAction(grant.Org.Slug)
			}
			response.BackupReceipt = receipt
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *server) rollbackProjectEnvironmentPromotion(w http.ResponseWriter, r *http.Request, acct state.Account) {
	attemptCtx, problem := environmentrollback.Attempt(r.Context(), r.Header)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	attemptCtx, cancel := promotionapi.DetachRequest(attemptCtx)
	defer cancel()
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 255 {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Idempotency-Key required", "promotion rollbacks require an Idempotency-Key of 1..255 characters"))
		return
	}
	idempotencyKey = environmentrollback.BoundedIdempotencyKey(projectaccess.IdempotencyKey(r, idempotencyKey))
	promotion, workloads, err := s.store.ProjectEnvironmentPromotionByID(attemptCtx, acct.ID, r.PathValue("slug"), r.PathValue("environment"), r.PathValue("promotion"))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment promotion not found", "no promotion exists with that id"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not load environment promotion"))
		return
	}
	if promotion.Status == "running" {
		interrupted, err := s.promotionInterrupted(attemptCtx, acct, promotion)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not inspect environment promotion"))
			return
		}
		if !interrupted {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Promotion is still running", "wait for the promotion to finish before requesting a rollback"))
			return
		}
		// Its request ended without a result, so nothing will finish it.
		now := time.Now().UTC()
		promotion, err = s.store.UpdateProjectEnvironmentPromotion(attemptCtx, acct.ID, promotion.ID, "failed", "the promotion was interrupted before it finished", &now)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not update environment promotion"))
			return
		}
	}
	started, err := s.store.StartProjectEnvironmentPromotionRollback(attemptCtx, acct.ID, promotion.ID, idempotencyKey)
	if err != nil {
		if problem := environmentrollback.Problem(err); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Rollback idempotency key already used", "retry with the original rollback key or choose a new promotion"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not start environment promotion rollback"))
		return
	}
	if started.RollbackStatus == "rolled_back" {
		writeJSON(w, http.StatusOK, projectEnvironmentPromotionStatusResponse(started, workloads))
		return
	}

	if err := s.applyProjectEnvironmentPromotionRollback(attemptCtx, acct, promotion, workloads); err != nil {
		_, _, loadErr := s.store.ProjectEnvironmentPromotionByID(attemptCtx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
		if loadErr != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load environment rollback result"))
			return
		}
		var contractErr *openapidiff.GateError
		if errors.As(err, &contractErr) {
			api.WriteProblem(w, contractGateProblem(contractErr.Diff))
			return
		}
		if errors.Is(err, state.ErrRollbackCrossesRelease) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeRollbackCrossesRelease, "Rollback crosses release commands", "Review migration history and use an explicit app rollback with acknowledgement before retrying this project rollback."))
			return
		}
		if errors.Is(err, state.ErrRollbackTargetDatabaseRestored) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeRollbackTargetDatabaseRestored, "Rollback target's migration was undone", "Choose a deployment whose release command was not undone by a database restore."))
			return
		}
		if errors.Is(err, state.ErrConflict) {
			s.log.WarnContext(attemptCtx, "project environment rollback stopped because target changed", "promotion_id", promotion.ID, "err", err)
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Rollback stopped because the target changed",
				"A target deployment changed after promotion. Review the current deployment state before retrying.").
				WithHint("Refresh the promotion status and confirm the intended target before trying again."))
		} else {
			api.WriteProblem(w, customerCapacityProblem(s.log, "roll back environment promotion",
				"Environment rollback temporarily unavailable",
				"Gregale could not complete the environment rollback.",
				"Check the promotion status before retrying; contact support if it remains incomplete.", err))
		}
		return
	}
	completed, finalWorkloads, err := s.store.ProjectEnvironmentPromotionByID(attemptCtx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load environment rollback result"))
		return
	}
	s.audit.Emit(attemptCtx, "project.environment.promotion_rolled_back", &acct.ID, map[string]any{
		"promotion_id": promotion.ID, "project_slug": promotion.ProjectSlug,
		"from_environment": promotion.FromEnvironment, "to_environment": promotion.ToEnvironment,
		"workload_count": len(finalWorkloads), "rollback_idempotency_key": idempotencyKey,
	})
	writeJSON(w, http.StatusOK, projectEnvironmentPromotionStatusResponse(completed, finalWorkloads))
}

func (s *server) applyProjectEnvironmentPromotionRollback(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload) error {
	if promotion.ReleaseGraphMode {
		return s.applyProjectEnvironmentPromotionGraphRollback(ctx, acct, promotion, workloads)
	}
	apps, err := s.store.AppsForProject(ctx, acct.ID, promotion.ProjectID)
	if err != nil {
		return fmt.Errorf("could not list project workloads for rollback: %w", err)
	}
	appsBySlug := make(map[string]state.App, len(apps))
	for _, app := range apps {
		appsBySlug[app.Slug] = app
	}
	for _, workload := range workloads {
		if workload.RollbackStatus == "restored" || workload.RollbackStatus == "cleared" ||
			workload.RollbackStatus == "unchanged" || workload.RollbackStatus == "skipped" {
			continue
		}
		app, ok := appsBySlug[workload.WorkloadSlug]
		if !ok {
			return s.recordProjectEnvironmentPromotionRollbackFailure(ctx, acct, promotion, workload,
				errors.New("workload no longer belongs to the project"))
		}
		rollbackStatus, restoredID, rollbackErr := rollbackProjectEnvironmentPromotionWorkload(
			s.durable.PromotionContext(ctx), s.store, promotion, workload, app.ID)
		if rollbackErr != nil {
			return s.recordProjectEnvironmentPromotionRollbackFailure(ctx, acct, promotion, workload, rollbackErr)
		}
		if _, err := s.store.UpdateProjectEnvironmentPromotionRollbackWorkload(ctx, acct.ID, promotion.ID,
			workload.ID, rollbackStatus, restoredID, ""); err != nil {
			return fmt.Errorf("could not update environment rollback checkpoint: %w", err)
		}
	}

	now := time.Now().UTC()
	if _, err := s.store.UpdateProjectEnvironmentPromotionRollback(ctx, acct.ID, promotion.ID, "rolled_back", "", &now); err != nil {
		return fmt.Errorf("could not complete environment promotion rollback: %w", err)
	}
	return nil
}

func (s *server) applyProjectEnvironmentPromotionGraphRollback(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload) error {
	reader, ok := s.store.(state.ProjectReleaseSetReader)
	if !ok {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("release graph inventory is unavailable"))
	}
	publisher, ok := s.store.(state.ProjectReleaseSetPromotionStore)
	if !ok {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("atomic release graph rollback is unavailable"))
	}
	apps, err := s.store.AppsForProject(ctx, acct.ID, promotion.ProjectID)
	if err != nil {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, fmt.Errorf("could not list project workloads: %w", err))
	}
	appsBySlug := make(map[string]state.App, len(apps))
	for _, app := range apps {
		appsBySlug[app.Slug] = app
	}
	promotedMembers := make([]state.ProjectReleaseMember, 0, len(workloads))
	previousMembers := make([]state.ProjectReleaseMember, 0, len(workloads))
	fallbackMembers := make([]state.ProjectReleaseMember, 0, len(workloads))
	for _, workload := range workloads {
		app, exists := appsBySlug[workload.WorkloadSlug]
		if !exists {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
				fmt.Errorf("%w: workload no longer belongs to the project", state.ErrConflict))
		}
		if workload.TargetDeploymentID == "" {
			// A failed promotion may not have staged every member. In that
			// case it has not published a complete graph, so there is no route
			// graph to undo.
			continue
		}
		promotedMembers = append(promotedMembers, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: workload.TargetDeploymentID})
		if workload.PreviousTargetDeploymentID != "" {
			previousMembers = append(previousMembers, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: workload.PreviousTargetDeploymentID})
			if workload.PreviousTargetTrafficPercent == 100 {
				fallbackMembers = append(fallbackMembers, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: workload.PreviousTargetDeploymentID})
			}
		}
	}
	var previousGraph *state.ProjectReleaseSet
	if promotion.PreviousTargetReleaseSetID != "" {
		graph, err := reader.ProjectReleaseSetByID(ctx, acct.ID, promotion.ProjectID, promotion.ToEnvironment, promotion.PreviousTargetReleaseSetID)
		if err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
				fmt.Errorf("%w: previous target release graph is unavailable", state.ErrConflict))
		}
		previousGraph = &graph
		previousMembers = append([]state.ProjectReleaseMember(nil), graph.Members...)
	}
	active, problem := s.activeProjectEnvironmentReleaseSet(ctx, acct.ID, promotion.ProjectID, promotion.ToEnvironment)
	if problem != nil {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("could not inspect active target release graph"))
	}
	if previousGraph != nil && active.ID != "" && projectReleaseSetMatchesMembers(active, previousMembers) &&
		(!promotion.SyncConfig || active.ID != promotion.TargetReleaseSetID) {
		if promotion.SyncConfig {
			configPublisher, ok := s.store.(state.ProjectEnvironmentPromotionReleaseSetStore)
			if !ok {
				return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("atomic promotion config rollback is unavailable"))
			}
			if _, err := configPublisher.RollbackProjectEnvironmentPromotionReleaseSet(ctx, acct.ID, promotion.ID, previousGraph.TTLSeconds, previousGraph.Members); err != nil {
				return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
					fmt.Errorf("%w: restored graph has no matching configuration receipt", state.ErrConflict))
			}
		}
		// Recover if the rollback graph was activated immediately before the
		// process stopped and its promotion checkpoint was not saved.
		promotion, err = s.store.UpdateProjectEnvironmentPromotionReleaseSets(ctx, acct.ID, promotion.ID, "", active.ID)
		if err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("could not record restored release graph"))
		}
		return s.completeProjectEnvironmentPromotionGraphRollback(ctx, acct, promotion, workloads)
	}
	if previousGraph == nil && active.ID == "" && projectPromotionFallbackMatches(ctx, s.store, appsBySlug, promotion.ToEnvironment, workloads) {
		return s.completeProjectEnvironmentPromotionGraphRollback(ctx, acct, promotion, workloads)
	}
	if promotion.TargetReleaseSetID == "" {
		if active.ID == "" || !projectReleaseSetMatchesMembers(active, promotedMembers) {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
				fmt.Errorf("%w: promoted release graph cannot be identified", state.ErrConflict))
		}
		promotion, err = s.store.UpdateProjectEnvironmentPromotionReleaseSets(ctx, acct.ID, promotion.ID, active.ID, "")
		if err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("could not record promoted release graph"))
		}
	}
	if active.ID != promotion.TargetReleaseSetID || !projectReleaseSetMatchesMembers(active, promotedMembers) {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
			fmt.Errorf("%w: active target release graph changed after promotion", state.ErrConflict))
	}
	restoring := fallbackMembers
	if previousGraph != nil {
		restoring = previousGraph.Members
	}
	if err := promotionapi.CheckRollbackContracts(ctx, s.store, promotion.ToEnvironment, active.Members, restoring); err != nil {
		return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, err)
	}
	if previousGraph != nil {
		if err := s.durable.CheckProjectValidatorMembers(ctx, previousGraph.Members); err != nil {
			return err
		}
		var restored state.ProjectReleaseSet
		if promotion.SyncConfig {
			configPublisher, ok := s.store.(state.ProjectEnvironmentPromotionReleaseSetStore)
			if !ok {
				return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("atomic promotion config rollback is unavailable"))
			}
			restored, err = configPublisher.RollbackProjectEnvironmentPromotionReleaseSet(ctx, acct.ID, promotion.ID,
				previousGraph.TTLSeconds, previousGraph.Members)
		} else {
			restored, err = publisher.PublishProjectReleaseSetIfActive(ctx, acct.ID, promotion.ProjectID,
				promotion.ToEnvironment, promotion.TargetReleaseSetID, nil, previousGraph.TTLSeconds, previousGraph.Members)
		}
		if errors.Is(err, state.ErrPromotionWorkerNotReady) {
			return err
		}
		if err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
				fmt.Errorf("could not atomically restore previous release graph: %w", err))
		}
		promotion, err = s.store.UpdateProjectEnvironmentPromotionReleaseSets(ctx, acct.ID, promotion.ID, "", restored.ID)
		if err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("could not record restored release graph"))
		}
	} else {
		if err := publisher.DeactivateProjectReleaseSetIfActive(ctx, acct.ID, promotion.ProjectID,
			promotion.ToEnvironment, promotion.TargetReleaseSetID, fallbackMembers); err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion,
				fmt.Errorf("could not remove the promoted graph: %w", err))
		}
	}
	return s.completeProjectEnvironmentPromotionGraphRollback(ctx, acct, promotion, workloads)
}

func projectPromotionFallbackMatches(ctx context.Context, store state.Store, appsBySlug map[string]state.App, environment string, workloads []state.ProjectEnvironmentPromotionWorkload) bool {
	return promotionapi.FallbackMatches(ctx, store, appsBySlug, environment, workloads)
}

func (s *server) completeProjectEnvironmentPromotionGraphRollback(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload) error {
	for _, workload := range workloads {
		status, restoredID := "cleared", ""
		if workload.PreviousTargetDeploymentID != "" {
			status, restoredID = "restored", workload.PreviousTargetDeploymentID
		}
		if workload.Status == "unchanged" {
			status = "unchanged"
		}
		if _, err := s.store.UpdateProjectEnvironmentPromotionRollbackWorkload(ctx, acct.ID, promotion.ID,
			workload.ID, status, restoredID, ""); err != nil {
			return s.recordProjectEnvironmentPromotionGraphRollbackFailure(ctx, acct, promotion, errors.New("could not record release graph rollback checkpoint"))
		}
	}
	now := time.Now().UTC()
	if _, err := s.store.UpdateProjectEnvironmentPromotionRollback(ctx, acct.ID, promotion.ID, "rolled_back", "", &now); err != nil {
		return fmt.Errorf("could not complete environment release graph rollback: %w", err)
	}
	return nil
}

func (s *server) recordProjectEnvironmentPromotionGraphRollbackFailure(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, cause error) error {
	message := projectEnvironmentRollbackFailureMessage(cause)
	if _, err := s.store.UpdateProjectEnvironmentPromotionRollback(ctx, acct.ID, promotion.ID, "rollback_failed", message, nil); err != nil {
		return fmt.Errorf("could not record release graph rollback failure: %w", err)
	}
	return cause
}

func (s *server) recordProjectEnvironmentPromotionRollbackFailure(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workload state.ProjectEnvironmentPromotionWorkload, cause error) error {
	message := projectEnvironmentRollbackFailureMessage(cause)
	s.log.ErrorContext(ctx, "project environment workload rollback failed",
		"promotion_id", promotion.ID, "workload", workload.WorkloadSlug, "err", cause)
	if _, err := s.store.UpdateProjectEnvironmentPromotionRollbackWorkload(ctx, acct.ID, promotion.ID, workload.ID, "failed", "", message); err != nil {
		return fmt.Errorf("could not record environment rollback failure: %w", err)
	}
	now := time.Now().UTC()
	if _, err := s.store.UpdateProjectEnvironmentPromotionRollback(ctx, acct.ID, promotion.ID, "rollback_failed", message, &now); err != nil {
		return fmt.Errorf("could not complete environment rollback failure: %w", err)
	}
	return cause
}

func projectEnvironmentRollbackFailureMessage(err error) string {
	var contractErr *openapidiff.GateError
	if errors.As(err, &contractErr) {
		return "Restoring this deployment would break its published API contract. Deploy a compatible release before retrying."
	}
	if errors.Is(err, state.ErrRollbackCrossesRelease) {
		return "A release command ran after this deployment last served. Review migrations and use an explicit app rollback with acknowledgement."
	}
	if errors.Is(err, state.ErrRollbackTargetDatabaseRestored) {
		return "This deployment's release command was undone by a database restore. Choose a compatible deployment."
	}
	if errors.Is(err, state.ErrConflict) {
		return "A target deployment changed after promotion; review its current state before retrying rollback."
	}
	if err != nil && strings.Contains(err.Error(), "no longer belongs to the project") {
		return "A workload is no longer in this project; refresh the promotion before retrying rollback."
	}
	return "Gregale could not restore this workload during rollback. Check the promotion status or contact support."
}

func rollbackProjectEnvironmentPromotionWorkload(ctx context.Context, store state.Store, promotion state.ProjectEnvironmentPromotion, workload state.ProjectEnvironmentPromotionWorkload, appID string) (string, string, error) {
	return promotionapi.RollbackWorkload(ctx, store, promotion, workload, appID)
}

func projectEnvironmentPromotionWorkloads(plan projectEnvironmentPromotionPlan) []state.ProjectEnvironmentPromotionWorkload {
	return promotionapi.Workloads(plan.Preview.Changes, plan.Targets, plan.ReleaseConfiguration != nil)
}

func validateProjectEnvironmentPromotionResume(wire projectEnvironmentPromotionTokenWire, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload, plan projectEnvironmentPromotionPlan) *api.Problem {
	configMatches := wire.ToConfigHash == plan.Preview.ConfigDiff.ToHash
	if promotion.SyncConfig && promotion.TargetConfigVersion != 0 {
		configMatches = wire.ToConfigHash == promotion.PreviousTargetConfigHash &&
			plan.Preview.ConfigDiff.ToHash == promotionDestinationConfigHash(promotion, plan) &&
			plan.TargetConfig.Version == promotion.TargetConfigVersion
	}
	promotionHash := plan.Preview.PromotionHash
	if !plan.ReleaseGraphMode {
		if plan.PromotionHashWithoutBackupPolicy != "" {
			promotionHash = promotionapi.BackupPolicyHash(plan.PromotionHashWithoutBackupPolicy, plan.TargetEnvironment.ID, wire.BackupPolicyRevision)
		}
		if evidence := promotion.SchemaEvidence; evidence != nil {
			if plan.TargetEnvironment.ID != evidence.Manifest.EnvironmentID {
				return promotionResumeConflict("the schema manifest identifies a different destination environment")
			}
			promotionHash = promotionapi.SchemaHash(promotionHash, &evidence.Manifest)
		}
		if e := promotion.WriterEvidence; e != nil && e.EnvironmentID != plan.TargetEnvironment.ID {
			return promotionResumeConflict("the writer evidence identifies a different destination environment")
		}
		promotionHash = promotionapi.WriterHash(promotionHash, storedPromotionWriter(promotion.WriterEvidence))
	}
	if wire.ProjectID != plan.ProjectID || wire.SyncConfig != promotion.SyncConfig || wire.SyncConfig != plan.SyncConfig ||
		wire.FromConfigHash != plan.Preview.ConfigDiff.FromHash || !configMatches ||
		wire.FromReleaseSetID != projectEnvironmentPromotionReleaseSetID(plan.FromReleaseSet) ||
		wire.ToReleaseSetID != projectEnvironmentPromotionReleaseSetID(plan.ToReleaseSet) ||
		wire.SourceQualificationID != promotion.SourceQualificationID ||
		wire.PromotionHash != promotionHash {
		return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
			"Promotion configuration is stale", "the environment configuration changed; start a new promotion")
	}
	changes := make(map[string]api.ProjectEnvironmentPromotionChange, len(plan.Preview.Changes))
	for _, change := range plan.Preview.Changes {
		changes[change.WorkloadSlug] = change
	}
	for _, workload := range workloads {
		change, ok := changes[workload.WorkloadSlug]
		if !ok || change.SourceDeploymentID != workload.SourceDeploymentID {
			return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
				"Promotion source is stale", "a source workload changed; start a new promotion")
		}
		if workload.Status == "promoted" {
			if plan.ReleaseGraphMode {
				target := plan.Targets[workload.WorkloadSlug]
				if target.ID != workload.TargetDeploymentID || target.Reason != projectEnvironmentPromotionDeploymentReason(promotion.ID) {
					return promotionResumeConflict("a promoted workload deployment changed; inspect the promotion")
				}
			} else if plan.Targets[workload.WorkloadSlug].ID != workload.TargetDeploymentID {
				return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
					"Promotion target changed", "the target workload changed after promotion; inspect the promotion before retrying")
			}
			continue
		}
		if target := plan.Targets[workload.WorkloadSlug]; target.ID != "" && target.Reason == projectEnvironmentPromotionDeploymentReason(promotion.ID) {
			continue
		}
		if change.TargetDeploymentID != workload.PreviousTargetDeploymentID {
			return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
				"Promotion target is stale", "the target workload changed; start a new promotion")
		}
	}
	return nil
}

func (s *server) executeProjectEnvironmentPromotion(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workloads []state.ProjectEnvironmentPromotionWorkload, plan projectEnvironmentPromotionPlan) (api.ProjectEnvironmentPromotionResponse, *api.Problem) {
	ctx = s.durable.PromotionContext(ctx)
	if promotion.Status == "succeeded" {
		return projectEnvironmentPromotionResponse(promotion, workloads), nil
	}
	if _, err := s.store.UpdateProjectEnvironmentPromotion(ctx, acct.ID, promotion.ID, "running", "", nil); err != nil {
		return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not update environment promotion")
	}
	changes := make(map[string]api.ProjectEnvironmentPromotionChange, len(plan.Preview.Changes))
	for _, change := range plan.Preview.Changes {
		changes[change.WorkloadSlug] = change
	}
	for _, workload := range workloads {
		if workload.Status == "promoted" || workload.Status == "unchanged" {
			continue
		}
		change, ok := changes[workload.WorkloadSlug]
		if !ok {
			return s.failProjectEnvironmentPromotion(ctx, acct, promotion, workload, "workload is no longer in the promotion plan")
		}
		if existing, found, err := projectEnvironmentPromotionDeployment(ctx, s.store, plan.Apps[workload.WorkloadSlug].ID, promotion.ToEnvironment, promotion.ID); err != nil {
			return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not inspect environment promotion checkpoint")
		} else if found {
			if err := s.durable.CheckProjectValidatorMembers(ctx, []state.ProjectReleaseMember{{AppID: existing.AppID, DeploymentID: existing.ID}}); err != nil {
				return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("validator binding unavailable for resumed promotion")
			}
			if _, updateErr := s.store.UpdateProjectEnvironmentPromotionWorkload(ctx, acct.ID, promotion.ID, workload.ID, "promoted", existing.ID, ""); updateErr != nil {
				return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not update environment promotion checkpoint")
			}
			continue
		}
		var promoted state.Deployment
		var promoteErr error
		if plan.ReleaseGraphMode {
			if plan.SyncConfig {
				input := state.ProjectEnvironmentPromotionWorkloadSpecInput{PromotionID: promotion.ID,
					SourceDeploymentID: workload.SourceDeploymentID, SourceHash: change.SourceWorkloadConfigHash,
					PreviousTargetHash: change.TargetWorkloadConfigHash}
				promoted, promoteErr = promoteProjectEnvironmentDeploymentWithTraffic(ctx, s.store, plan.Sources[workload.WorkloadSlug], promotion.ToEnvironment, promotion.ID, true, input)
			} else {
				promoted, promoteErr = promoteProjectEnvironmentDeploymentDark(ctx, s.store, plan.Sources[workload.WorkloadSlug], promotion.ToEnvironment, promotion.ID)
			}
		} else {
			// A direct promotion lands in the scope its environment's values
			// and serving deployment use, so production keeps the lane it is
			// served from (state.EnvironmentDeploymentScope). Release graphs
			// keep "production": graph resolution requires it and their
			// deployments carry their own environment snapshots.
			scope, scopeErr := state.EnvironmentDeploymentScope(ctx, s.store, acct.ID, plan.Sources[workload.WorkloadSlug].AppID, promotion.ToEnvironment)
			if scopeErr != nil {
				promoteErr = scopeErr
			} else {
				promoted, promoteErr = promoteProjectEnvironmentDeployment(ctx, s.store, plan.Sources[workload.WorkloadSlug], scope, promotion.ID)
			}
		}
		if promoteErr != nil {
			if plan.HealthPolicy != nil {
				return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("promotion candidates are not ready; health reconciliation will retry")
			}
			return s.failProjectEnvironmentPromotion(ctx, acct, promotion, workload, "could not promote workload "+change.WorkloadSlug)
		}
		if _, err := s.store.UpdateProjectEnvironmentPromotionWorkload(ctx, acct.ID, promotion.ID, workload.ID, "promoted", promoted.ID, ""); err != nil {
			return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not update environment promotion checkpoint")
		}
	}
	if plan.HealthPolicy != nil {
		current, items, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
		if err != nil {
			return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not load prepared promotion")
		}
		return projectEnvironmentPromotionResponse(current, items), nil
	}
	if plan.ReleaseGraphMode {
		updated, problem := s.activateProjectEnvironmentPromotionGraph(ctx, acct, promotion, plan)
		if problem != nil {
			return api.ProjectEnvironmentPromotionResponse{}, problem
		}
		promotion = updated
	}

	verificationStarted := time.Now().UTC()
	if _, err := s.store.UpdateProjectEnvironmentPromotionVerification(ctx, acct.ID, promotion.ID,
		"verifying", "", &verificationStarted, nil); err != nil {
		return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not start environment promotion verification")
	}
	if err := s.verifyProjectEnvironmentPromotion(ctx, acct, promotion, plan); err != nil {
		verificationCompleted := time.Now().UTC()
		message := projectEnvironmentVerificationMessage(err)
		s.log.ErrorContext(ctx, "project environment promotion verification failed",
			"promotion_id", promotion.ID, "err", err)
		_, _ = s.store.UpdateProjectEnvironmentPromotionVerification(ctx, acct.ID, promotion.ID,
			"failed", message, nil, &verificationCompleted)
		_, _ = s.store.UpdateProjectEnvironmentPromotion(ctx, acct.ID, promotion.ID, "failed", message, &verificationCompleted)
		if rollbackErr := s.autoRollbackProjectEnvironmentPromotion(ctx, acct, promotion); rollbackErr != nil {
			s.log.ErrorContext(ctx, "automatic environment promotion rollback failed",
				"promotion_id", promotion.ID, "err", rollbackErr)
			return api.ProjectEnvironmentPromotionResponse{}, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Promotion verification failed",
				message+" Automatic rollback could not be confirmed; check the promotion status before retrying.").
				WithHint("Review the promotion status and current target deployments. Contact support if rollback is incomplete.")
		}
		return api.ProjectEnvironmentPromotionResponse{}, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Promotion verification failed", message+"; promotion was automatically rolled back")
	}
	now := time.Now().UTC()
	updated, err := s.store.UpdateProjectEnvironmentPromotion(ctx, acct.ID, promotion.ID, "succeeded", "", &now)
	if err != nil {
		return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not complete environment promotion")
	}
	_, finalWorkloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
	if err != nil {
		return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity("could not load environment promotion result")
	}
	s.audit.Emit(ctx, "project.environment.promoted", &acct.ID, map[string]any{
		"promotion_id": promotion.ID, "project_slug": promotion.ProjectSlug,
		"from_environment": promotion.FromEnvironment, "to_environment": promotion.ToEnvironment,
		"promotion_hash": promotion.PromotionHash, "workload_count": len(finalWorkloads),
	})
	return projectEnvironmentPromotionResponse(updated, finalWorkloads), nil
}

func (s *server) activateProjectEnvironmentPromotionGraph(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, plan projectEnvironmentPromotionPlan) (state.ProjectEnvironmentPromotion, *api.Problem) {
	if !promotion.ReleaseGraphMode || plan.ReleaseTTLSeconds <= 0 {
		return promotion, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Release graph promotion is invalid", "the promotion did not capture a valid release graph TTL")
	}
	publisher, ok := s.store.(state.ProjectReleaseSetPromotionStore)
	if !ok {
		return promotion, api.ErrCapacity("atomic project release activation is unavailable")
	}
	_, workloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
	if err != nil {
		return promotion, api.ErrCapacity("could not load release graph promotion checkpoints")
	}
	members := make([]state.ProjectReleaseMember, 0, len(workloads))
	for _, workload := range workloads {
		app, found := plan.Apps[workload.WorkloadSlug]
		if !found || workload.TargetDeploymentID == "" || (workload.Status != "promoted" && workload.Status != "unchanged") {
			return promotion, api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Release graph promotion is incomplete", "every workload must have a staged target before graph activation")
		}
		members = append(members, state.ProjectReleaseMember{AppID: app.ID, DeploymentID: workload.TargetDeploymentID})
	}
	if len(members) != len(plan.Apps) {
		return promotion, api.NewProblem(http.StatusConflict, api.CodeValidation,
			"Release graph promotion is incomplete", "the staged target does not include every project workload")
	}
	if err := s.durable.CheckProjectValidatorMembers(ctx, members); err != nil {
		return promotion, api.ErrCapacity("validator artifact preflight blocked graph publication")
	}
	active, problem := s.activeProjectEnvironmentReleaseSet(ctx, acct.ID, promotion.ProjectID, promotion.ToEnvironment)
	if problem != nil {
		return promotion, problem
	}
	expectedID := promotion.PreviousTargetReleaseSetID
	var target state.ProjectReleaseSet
	switch {
	case promotion.TargetReleaseSetID != "" && active.ID == promotion.TargetReleaseSetID:
		if !projectReleaseSetMatchesMembers(active, members) {
			return promotion, s.failProjectEnvironmentPromotionGraph(ctx, acct, promotion, "the active target graph no longer matches this promotion")
		}
		target = active
		if promotion.SyncConfig {
			configPublisher, ok := s.store.(state.ProjectEnvironmentPromotionReleaseSetStore)
			if !ok {
				return promotion, api.ErrCapacity("atomic project release and config activation is unavailable")
			}
			target, err = configPublisher.PublishProjectEnvironmentPromotionReleaseSet(ctx, acct.ID, promotion.ID, plan.ReleaseTTLSeconds, members)
			if err != nil {
				return promotion, s.failProjectEnvironmentPromotionGraph(ctx, acct, promotion, "the target configuration changed after cutover; inspect the target before retrying")
			}
		}
	case promotion.TargetReleaseSetID == "" && active.ID != "" && active.ID != expectedID && projectReleaseSetMatchesMembers(active, members):
		if promotion.SyncConfig {
			return promotion, s.failProjectEnvironmentPromotionGraph(ctx, acct, promotion, "the target graph has no atomic configuration receipt; inspect the target before retrying")
		}
		// Recover the commit/checkpoint gap if the graph was published but
		// the durable promotion row was not yet updated.
		target = active
	case promotion.TargetReleaseSetID == "" && active.ID == expectedID:
		if promotion.SyncConfig || promotion.SourceQualificationID != "" || plan.HealthPolicy != nil {
			configPublisher, ok := s.store.(state.ProjectEnvironmentPromotionReleaseSetStore)
			if !ok {
				return promotion, api.ErrCapacity("atomic project release and config activation is unavailable")
			}
			target, err = configPublisher.PublishProjectEnvironmentPromotionReleaseSet(ctx, acct.ID, promotion.ID,
				plan.ReleaseTTLSeconds, members)
		} else {
			target, err = publisher.PublishProjectReleaseSetIfActive(ctx, acct.ID, promotion.ProjectID,
				promotion.ToEnvironment, expectedID, plan.FallbackTargetMembers, plan.ReleaseTTLSeconds, members)
		}
		if problem := releaseevents.ProjectReleaseProblem(err); problem != nil {
			return promotion, problem
		}
		if errors.Is(err, state.ErrConflict) {
			return promotion, s.failProjectEnvironmentPromotionGraph(ctx, acct, promotion, "the release or environment configuration changed after preview; preview and promote again")
		}
		if err != nil {
			return promotion, api.ErrCapacity("could not atomically activate the promoted release graph")
		}
	default:
		return promotion, s.failProjectEnvironmentPromotionGraph(ctx, acct, promotion, "the active target release graph changed after preview; inspect the target before retrying")
	}
	updated, err := s.store.UpdateProjectEnvironmentPromotionReleaseSets(ctx, acct.ID, promotion.ID, target.ID, "")
	if err != nil {
		return promotion, api.ErrCapacity("release graph activated but its promotion checkpoint could not be saved")
	}
	return updated, nil
}

func (s *server) failProjectEnvironmentPromotionGraph(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, message string) *api.Problem {
	return promotionapi.FailGraph(ctx, s.store, acct.ID, promotion, message)
}

func projectReleaseSetMatchesMembers(release state.ProjectReleaseSet, members []state.ProjectReleaseMember) bool {
	return promotionapi.ReleaseSetMatchesMembers(release, members)
}

func projectEnvironmentVerificationMessage(err error) string {
	message := err.Error()
	if strings.HasPrefix(message, "could not ") {
		return "Gregale could not verify one or more deployment records."
	}
	return message
}

func (s *server) verifyProjectEnvironmentPromotion(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, _ projectEnvironmentPromotionPlan) error {
	if err := promotionapi.VerifyRecords(ctx, s.store, acct, promotion); err != nil {
		return err
	}
	completed := time.Now().UTC()
	_, err := s.store.UpdateProjectEnvironmentPromotionVerification(ctx, acct.ID, promotion.ID, "verified", "", nil, &completed)
	return err
}

func sameProjectEnvironmentPromotionArtifact(source, target state.Deployment) bool {
	return promotionapi.SameArtifact(source, target)
}

func (s *server) autoRollbackProjectEnvironmentPromotion(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion) error {
	key := "auto-verification/" + promotion.ID
	started, err := s.store.StartProjectEnvironmentPromotionRollback(ctx, acct.ID, promotion.ID, key)
	if err != nil {
		return fmt.Errorf("could not start automatic rollback: %w", err)
	}
	if started.RollbackStatus == "rolled_back" {
		return nil
	}
	current, workloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
	if err != nil {
		return fmt.Errorf("could not load automatic rollback state: %w", err)
	}
	if err := s.applyProjectEnvironmentPromotionRollback(ctx, acct, current, workloads); err != nil {
		return err
	}
	_, finalWorkloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, acct.ID, promotion.ProjectSlug, promotion.ToEnvironment, promotion.ID)
	if err != nil {
		return fmt.Errorf("could not load automatic rollback result: %w", err)
	}
	s.audit.Emit(ctx, "project.environment.promotion_auto_rolled_back", &acct.ID, map[string]any{
		"promotion_id": promotion.ID, "project_slug": promotion.ProjectSlug,
		"from_environment": promotion.FromEnvironment, "to_environment": promotion.ToEnvironment,
		"workload_count": len(finalWorkloads), "reason": "verification_failed",
	})
	return nil
}

func (s *server) failProjectEnvironmentPromotion(ctx context.Context, acct state.Account, promotion state.ProjectEnvironmentPromotion, workload state.ProjectEnvironmentPromotionWorkload, message string) (api.ProjectEnvironmentPromotionResponse, *api.Problem) {
	_, _ = s.store.UpdateProjectEnvironmentPromotionWorkload(ctx, acct.ID, promotion.ID, workload.ID, "failed", workload.TargetDeploymentID, message)
	_, _ = s.store.UpdateProjectEnvironmentPromotion(ctx, acct.ID, promotion.ID, "failed", message, nil)
	return api.ProjectEnvironmentPromotionResponse{}, api.ErrCapacity(message)
}

func projectEnvironmentPromotionResponse(p state.ProjectEnvironmentPromotion, w []state.ProjectEnvironmentPromotionWorkload) api.ProjectEnvironmentPromotionResponse {
	return promotionapi.Response(p, w)
}
func projectEnvironmentPromotionStatusResponse(p state.ProjectEnvironmentPromotion, w []state.ProjectEnvironmentPromotionWorkload) api.ProjectEnvironmentPromotionStatusResponse {
	return promotionapi.StatusResponse(p, w)
}

func formatOptionalTime(value *time.Time) string { return promotionapi.OptionalTime(value) }

func projectEnvironmentPromotionExecutionProblem(plan projectEnvironmentPromotionPlan) *api.Problem {
	for _, change := range plan.Preview.Changes {
		if change.Kind == "unchanged" {
			continue
		}
		source, ok := plan.Sources[change.WorkloadSlug]
		if !ok {
			return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
				"Promotion preview is stale", "a source workload disappeared; preview again")
		}
		if source.RootfsPath == "" && source.RootfsKey == "" {
			return api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Promotion artifact unavailable", fmt.Sprintf("workload %q has no immutable rootfs artifact", change.WorkloadSlug))
		}
		if promotionapi.RolloutActive(source) {
			return api.NewProblem(http.StatusConflict, api.CodeValidation,
				"Promotion is blocked", fmt.Sprintf("workload %q has an active rollout", change.WorkloadSlug))
		}
	}
	return nil
}

func (s *server) revalidateProjectEnvironmentPromotionPlan(ctx context.Context, acct state.Account, projectSlug, fromEnvironment, toEnvironment string, plan projectEnvironmentPromotionPlan) *api.Problem {
	current, problem := s.buildProjectEnvironmentPromotionSecretPlan(ctx, acct, projectSlug, fromEnvironment, toEnvironment, plan.SyncConfig, plan.ReleaseSecrets, plan.HealthPolicy != nil, plan.Migrate, plan.Workers)
	if problem != nil {
		return problem
	}
	if current.TargetEnvironment.PromotionBackupPolicyRevision != plan.TargetEnvironment.PromotionBackupPolicyRevision {
		return promotionBackupPolicyChanged()
	}
	if problem := bindPromotionPostgresSchema(&current, plan.SchemaManifest); problem != nil {
		return problem
	}
	if problem := bindPromotionPostgresWriter(&current, plan.WriterBinding); problem != nil {
		return problem
	}
	if current.Preview.PromotionHash != plan.Preview.PromotionHash {
		return api.NewProblem(http.StatusConflict, api.CodeProjectEnvironmentApprovalInvalid,
			"Promotion preview is stale", "the live releases or environment configuration changed; preview again")
	}
	return nil
}

func projectEnvironmentPromotionDeploymentReason(promotionID string) string {
	return "environment promotion/" + promotionID
}

func projectEnvironmentPromotionDeployment(ctx context.Context, store state.Store, appID, targetEnvironment, promotionID string) (state.Deployment, bool, error) {
	deployments, err := store.ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return state.Deployment{}, false, err
	}
	reason := projectEnvironmentPromotionDeploymentReason(promotionID)
	for _, deployment := range deployments {
		if state.EnvironmentOwnsScope(targetEnvironment, deployment.Scope) && deployment.Reason == reason && deployment.Status == state.DeployLive {
			return deployment, true, nil
		}
	}
	return state.Deployment{}, false, nil
}

func promoteProjectEnvironmentDeployment(ctx context.Context, store state.Store, source state.Deployment, targetEnvironment, promotionID string) (state.Deployment, error) {
	return promoteProjectEnvironmentDeploymentWithTraffic(ctx, store, source, targetEnvironment, promotionID, false)
}

func promoteProjectEnvironmentDeploymentDark(ctx context.Context, store state.Store, source state.Deployment, targetEnvironment, promotionID string) (state.Deployment, error) {
	return promoteProjectEnvironmentDeploymentWithTraffic(ctx, store, source, targetEnvironment, promotionID, true)
}

// promotionDefaultRollbackOn5xx gives a promotion into production the default
// first-wake 5xx rollback and post-release watch its app would get from a
// deploy (ADR-1446 amendment 2): the staging release it copies never had
// them. Lookup failures leave the promotion as it was.
func promotionDefaultRollbackOn5xx(ctx context.Context, store state.Store, appID, targetEnvironment string) bool {
	app, err := store.AppByID(ctx, appID)
	if err != nil {
		return false
	}
	acct, err := store.AccountByID(ctx, app.AccountID)
	if err != nil {
		return false
	}
	return release.DefaultRollbackOn5xx(ctx, store, slog.Default(), app, acct.Plan, targetEnvironment)
}

func promoteProjectEnvironmentDeploymentWithTraffic(ctx context.Context, store state.Store, source state.Deployment, targetEnvironment, promotionID string, dark bool, configuration ...state.ProjectEnvironmentPromotionWorkloadSpecInput) (state.Deployment, error) {
	return copyProjectEnvironmentDeployment(ctx, store, source, targetEnvironment, projectEnvironmentPromotionDeploymentReason(promotionID), dark, configuration...)
}

// copyProjectEnvironmentDeployment makes a live deployment of source's built
// artifact in another environment, without a build.
func copyProjectEnvironmentDeployment(ctx context.Context, store state.Store, source state.Deployment, targetEnvironment, reason string, dark bool, configuration ...state.ProjectEnvironmentPromotionWorkloadSpecInput) (state.Deployment, error) {
	if err := durable.TransferPromotionValidator(ctx, source, ""); err != nil {
		return state.Deployment{}, err
	}
	rootfsPath, rootfsKey, rootfsBytes := source.RootfsPath, source.RootfsKey, source.RootfsBytes
	candidate := source
	candidate.ID = ""
	candidate.BuildID = ""
	candidate.Scope = targetEnvironment
	candidate.SourcePath = ""
	candidate.SourceRoot = ""
	candidate.SourceBytes = 0
	candidate.LogPath = ""
	candidate.RootfsPath = ""
	candidate.RootfsKey = ""
	candidate.RootfsBytes = 0
	candidate.Status = state.DeployPending
	candidate.Error = ""
	candidate.ErrorCode = ""
	candidate.ErrorHint = ""
	candidate.ErrorWhy = ""
	candidate.ErrorFix = ""
	candidate.ErrorRelevantLogs = nil
	candidate.CreatedAt = time.Time{}
	candidate.TrafficPercent = 100
	candidate.TrafficPercentExplicit = false
	if dark {
		candidate.TrafficPercent = 0
		candidate.TrafficPercentExplicit = true
	} else if !candidate.RollbackOn5xx {
		candidate.RollbackOn5xx = promotionDefaultRollbackOn5xx(ctx, store, source.AppID, targetEnvironment)
	}
	candidate.RolloutState = "pending"
	candidate.RolloutStartedAt = nil
	candidate.RolloutCompletedAt = nil
	candidate.RolloutAbortedAt = nil
	candidate.RolloutAbortedReason = ""
	candidate.CanaryStep = 0
	candidate.CanaryTotalSteps = 0
	candidate.CanaryStepStartedAt = nil
	candidate.CanaryStages = nil
	candidate.StageState = nil
	candidate.DeployedVia = "api"
	if grant, ok := projectaccess.From(ctx); ok {
		candidate.DeployedByUserID = grant.Actor.ID
		candidate.DeployedFromIP = ""
	}
	candidate.Reason = reason

	var created state.Deployment
	var err error
	if len(configuration) > 0 {
		preparer, ok := store.(state.ProjectEnvironmentPromotionWorkloadSpecStore)
		if !ok {
			return state.Deployment{}, errors.New("atomic promotion workload settings preparation is unavailable")
		}
		created, err = preparer.CreateDeploymentForEnvironmentPromotion(ctx, candidate, configuration[0])
	} else {
		created, err = store.CreateDeployment(ctx, candidate)
	}
	if err != nil {
		return state.Deployment{}, err
	}
	if err := store.SetDeploymentRootfs(ctx, created.ID, rootfsPath, rootfsKey, rootfsBytes); err != nil {
		return state.Deployment{}, err
	}
	if err := copyPromotedArtifactStamps(ctx, store, source, created.ID); err != nil {
		return state.Deployment{}, err
	}
	layers, err := store.ListDeploymentSidecarLayers(ctx, source.ID)
	if err != nil {
		return state.Deployment{}, err
	}
	for _, layer := range layers {
		layer.DeploymentID = created.ID
		layer.CreatedAt = time.Time{}
		layer.UpdatedAt = time.Time{}
		if _, err := store.SetDeploymentSidecarLayer(ctx, layer); err != nil {
			return state.Deployment{}, err
		}
	}
	if err := durable.TransferPromotionValidator(ctx, source, created.ID); err != nil {
		return state.Deployment{}, err
	}

	if dark {
		stager, ok := store.(state.ProjectPromotionDeploymentStore)
		if !ok {
			return state.Deployment{}, fmt.Errorf("state: dark project promotion deployment staging is unavailable")
		}
		if err := stager.MarkDeploymentLiveDark(ctx, created.ID); err != nil {
			return state.Deployment{}, err
		}
	} else if err := store.MarkDeploymentLive(ctx, created.ID); err != nil {
		return state.Deployment{}, err
	}
	return store.DeploymentByID(ctx, created.ID)
}

func (s *server) promotionWorkloadConfigChange(ctx context.Context, app state.App, source state.Deployment, targetEnvironment string, change api.ProjectEnvironmentPromotionChange, snapshotMode ...bool) (api.ProjectEnvironmentPromotionChange, error) {
	sourceSettings, err := s.promotionWorkloadSettings(ctx, app, source.Scope, source.ID)
	if err != nil {
		return change, err
	}
	targetSettings, err := s.promotionWorkloadSettings(ctx, app, targetEnvironment, "")
	if err != nil {
		return change, err
	}
	promotedSettings, err := state.WorkloadSettingsForPromotion(sourceSettings, targetSettings)
	if len(snapshotMode) != 0 && snapshotMode[0] {
		promotedSettings, err = state.SnapshotWorkloadSettingsForPromotion(sourceSettings, targetSettings, len(snapshotMode) > 1 && snapshotMode[1])
	}
	if err != nil {
		return change, err
	}
	change.SourceWorkloadConfigHash, err = state.WorkloadSettingsHash(sourceSettings)
	if err != nil {
		return change, err
	}
	change.TargetWorkloadConfigHash, err = state.WorkloadSettingsHash(targetSettings)
	if err != nil {
		return change, err
	}
	change.PromotedWorkloadConfigHash, err = state.WorkloadSettingsHash(promotedSettings)
	if err == nil && change.Kind == "unchanged" && change.PromotedWorkloadConfigHash != change.TargetWorkloadConfigHash {
		change.Kind = "update"
	}
	return change, err
}

func (s *server) promotionWorkloadSettings(ctx context.Context, app state.App, environment, deploymentID string) (state.ProjectEnvironmentWorkloadSettings, error) {
	var spec state.ProjectEnvironmentWorkloadSpec
	var err error
	if deploymentID == "" {
		if reader, ok := s.store.(state.ProjectEnvironmentWorkloadSpecReader); ok {
			spec, err = reader.ProjectEnvironmentWorkloadSpec(ctx, app.AccountID, app.ProjectID, environment, app.ID)
		}
	} else if reader, ok := s.store.(state.DeploymentWorkloadSpecReader); ok {
		spec, err = reader.ProjectEnvironmentWorkloadSpecForDeployment(ctx, app.AccountID, app.ProjectID, deploymentID)
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return state.ProjectEnvironmentWorkloadSettings{}, err
	}
	if spec.ID != "" {
		return spec.Settings, nil
	}
	return state.MaterializeEnvironmentWorkloadSettings(ctx, s.store, app, environment)
}

func projectEnvironmentPromotionChange(app state.App, source state.Deployment, hasSource bool, target state.Deployment, hasTarget bool) api.ProjectEnvironmentPromotionChange {
	return promotionapi.Change(app, source, hasSource, target, hasTarget)
}

func projectEnvironmentConfigSnapshot(config state.ProjectEnvironmentConfig) json.RawMessage {
	return promotionapi.ConfigSnapshot(config)
}

func projectEnvironmentPromotionHash(projectSlug, from, to string, configDiff api.ProjectEnvironmentConfigDiffResponse, syncConfig bool, sourceRelease, targetRelease, qualification string, changes []api.ProjectEnvironmentPromotionChange, flagHashes ...string) (string, error) {
	return promotionapi.Hash(projectSlug, from, to, configDiff, syncConfig, sourceRelease, targetRelease, qualification, changes, flagHashes...)
}

func projectEnvironmentPromotionToken(accountID, projectID, projectSlug, fromEnvironment, toEnvironment, fromConfigHash, toConfigHash, fromReleaseSetID, toReleaseSetID, sourceQualificationID string, syncConfig bool, promotionHash string, verify ...bool) (string, error) {
	wire := projectEnvironmentPromotionTokenWire{
		Verify:  len(verify) > 0 && verify[0],
		Migrate: len(verify) > 1 && verify[1],
		Workers: len(verify) > 2 && verify[2],
		Version: 1, AccountID: accountID, ProjectID: projectID, ProjectSlug: projectSlug,
		FromEnvironment: fromEnvironment, ToEnvironment: toEnvironment,
		FromConfigHash: fromConfigHash, ToConfigHash: toConfigHash,
		FromReleaseSetID: fromReleaseSetID, ToReleaseSetID: toReleaseSetID,
		SourceQualificationID: sourceQualificationID,
		SyncConfig:            syncConfig,
		PromotionHash:         promotionHash, IssuedAt: timeNow().UTC().Unix(),
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func projectEnvironmentPromotionQualificationID(qualification *state.ProjectEnvironmentQualification) string {
	if qualification == nil {
		return ""
	}
	return qualification.ID
}

func projectEnvironmentQualificationResponsePtr(qualification *state.ProjectEnvironmentQualification) *api.ProjectEnvironmentQualificationResponse {
	if qualification == nil {
		return nil
	}
	response := projectEnvironmentQualificationResponse(*qualification)
	return &response
}

func projectEnvironmentPromotionReleaseSetID(release *state.ProjectReleaseSet) string {
	if release == nil {
		return ""
	}
	return release.ID
}

func decodeProjectEnvironmentPromotionToken(encoded string) (projectEnvironmentPromotionTokenWire, error) {
	return promotionapi.DecodeToken(encoded)
}

// copyPromotedArtifactStamps carries what imaged recorded about the source's
// built artifact onto the promoted copy, which shares that artifact but never
// passes through imaged. Without runtime_base a source-built container app
// boots on the plain base, where its runtime is missing (Hunt 33 H33-35:
// `node server.js` exited 127 after every promote into production).
func copyPromotedArtifactStamps(ctx context.Context, store state.Store, source state.Deployment, createdID string) error {
	if source.RuntimeBase != "" {
		stamper, ok := store.(state.DeploymentRuntimeBaseStore)
		if !ok {
			return errors.New("state: deployment runtime base stamping is unavailable")
		}
		if err := stamper.SetDeploymentRuntimeBase(ctx, createdID, source.RuntimeBase); err != nil {
			return fmt.Errorf("copy runtime base to promoted deployment: %w", err)
		}
	}
	if source.BeforeCheckpointHookKnown {
		if err := store.SetDeploymentBeforeCheckpointHook(ctx, createdID, source.BeforeCheckpointHook); err != nil {
			return fmt.Errorf("copy before_checkpoint hook to promoted deployment: %w", err)
		}
	}
	if source.SecretReloadSignalKnown {
		if err := store.SetDeploymentSecretReloadSignal(ctx, createdID, source.SecretReloadSignal); err != nil {
			return fmt.Errorf("copy secret reload signal to promoted deployment: %w", err)
		}
	}
	return copyDeploymentAgentCard(ctx, store, source.ID, createdID)
}
